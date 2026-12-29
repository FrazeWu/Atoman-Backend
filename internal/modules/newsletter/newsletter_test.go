package newsletter

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"atoman/internal/model"
	"atoman/internal/modules/mail"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type fakeBox struct {
	emails map[string]mail.NewsletterEmail
	order  []string
	seen   map[string]bool
}

func newFakeBox() *fakeBox {
	return &fakeBox{emails: map[string]mail.NewsletterEmail{}, seen: map[string]bool{}}
}

func (f *fakeBox) add(email mail.NewsletterEmail) {
	f.emails[email.ID] = email
	f.order = append(f.order, email.ID)
}

func (f *fakeBox) UnseenIDs(context.Context, int) ([]string, error) {
	var ids []string
	for _, id := range f.order {
		if !f.seen[id] {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (f *fakeBox) Read(_ context.Context, id string) (mail.NewsletterEmail, error) {
	return f.emails[id], nil
}

func (f *fakeBox) MarkSeen(_ context.Context, id string) error {
	f.seen[id] = true
	return nil
}

func newTestDB(t *testing.T) (*gorm.DB, *Service, model.User) {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.FeedSource{}, &model.SubscriptionGroup{}, &model.Subscription{}, &model.FeedItem{}, &model.NewsletterInbox{}, &model.NewsletterSender{})
	// 生产库由迁移建立这个唯一索引，条目去重依赖它。
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_guid ON feed_items (feed_source_id, guid)`).Error; err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "reader", Email: "reader@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Reader", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	return db, NewService(db, "nl.example.test"), user
}

func message(id, to string) mail.NewsletterEmail {
	return mail.NewsletterEmail{
		ID: id, MessageID: "<" + id + "@sender.example>", Subject: "第 " + id + " 期",
		ReceivedAt: "2026-12-28T08:00:00Z",
		From:       []mail.MailAddress{{Name: "周刊", Email: "News@Sender.Example"}},
		To:         []mail.MailAddress{{Email: to}},
		HTML:       "<div><h2>本期导读</h2><p>" + strings.Repeat("这是一段足够长的正文内容。", 10) + "</p></div>",
	}
}

func TestInboxIsStableAndResetDisablesOldAddress(t *testing.T) {
	db, svc, user := newTestDB(t)
	first, err := svc.EnsureInbox(user.UUID)
	if err != nil || first == nil {
		t.Fatalf("ensure: %v", err)
	}
	if !strings.HasSuffix(first.Address, "@nl.example.test") || len(first.Address) != len("0123456789@nl.example.test") {
		t.Fatalf("unexpected address %q", first.Address)
	}
	again, err := svc.EnsureInbox(user.UUID)
	if err != nil || again.ID != first.ID {
		t.Fatalf("ensure should be idempotent, got %v %v", again, err)
	}
	next, err := svc.ResetInbox(user.UUID)
	if err != nil || next.Address == first.Address {
		t.Fatalf("reset should produce a new address: %v %v", next, err)
	}
	if old, _ := svc.inboxByAddress(first.Address); old != nil {
		t.Fatal("old address must stop receiving")
	}
	var active int64
	db.Model(&model.NewsletterInbox{}).Where("user_id = ? AND status = ?", user.UUID, model.NewsletterInboxActive).Count(&active)
	if active != 1 {
		t.Fatalf("expected exactly one active address, got %d", active)
	}
}

func TestProcessorImportsDedupesAndRespectsUnsubscribe(t *testing.T) {
	db, svc, user := newTestDB(t)
	inbox, _ := svc.EnsureInbox(user.UUID)
	box := newFakeBox()
	box.add(message("1", strings.ToUpper(inbox.Address)))
	box.add(message("2", inbox.Address))
	box.add(message("3", "someone-else@nl.example.test"))
	plain := message("4", inbox.Address)
	plain.HTML, plain.PlainText = "", "第一段\n\n第二段 <b>不是标签</b>"
	box.add(plain)
	big := message("5", inbox.Address)
	big.Truncated = true
	box.add(big)
	noSender := message("6", inbox.Address)
	noSender.From = nil
	box.add(noSender)

	processor := NewProcessor(db, svc, box)
	report, err := processor.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Report{Imported: 3, Unmatched: 1, TooLarge: 1, Rejected: 1}
	if report != want {
		t.Fatalf("report = %+v, want %+v", report, want)
	}
	if len(box.seen) != 6 {
		t.Fatalf("every handled message should be marked seen, got %d", len(box.seen))
	}

	var sources []model.FeedSource
	db.Find(&sources)
	if len(sources) != 1 || sources[0].SourceType != model.SourceTypeNewsletter || !sources[0].Kind().IsPrivate() || sources[0].Hidden {
		t.Fatalf("expected one visible private newsletter source, got %+v", sources)
	}
	if sources[0].Title != "周刊" || sources[0].SiteURL != "https://sender.example" {
		t.Fatalf("unexpected source %+v", sources[0])
	}
	var subscriptions int64
	db.Model(&model.Subscription{}).Where("user_id = ?", user.UUID).Count(&subscriptions)
	if subscriptions != 1 {
		t.Fatalf("expected one automatic subscription, got %d", subscriptions)
	}
	var items []model.FeedItem
	db.Order("guid").Find(&items)
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	var plainItem model.FeedItem
	db.Where("title = ?", "第 4 期").First(&plainItem)
	if !strings.Contains(plainItem.FeedContentHTML, "<p>第一段</p>") || strings.Contains(plainItem.FeedContentHTML, "<b>") {
		t.Fatalf("plain text must be escaped into paragraphs: %q", plainItem.FeedContentHTML)
	}

	// 同一封邮件再次出现（例如标记已读失败后重试）不会产生重复条目。
	box.seen = map[string]bool{}
	again, err := processor.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.Duplicate != 3 || again.Imported != 0 {
		t.Fatalf("expected duplicates only, got %+v", again)
	}

	// 用户取消订阅后，新邮件不再自动订阅。
	if err := db.Where("user_id = ?", user.UUID).Delete(&model.Subscription{}).Error; err != nil {
		t.Fatal(err)
	}
	box.add(message("7", inbox.Address))
	removed, err := processor.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if removed.Unsubscribed != 1 {
		t.Fatalf("expected unsubscribed mail to be dropped, got %+v", removed)
	}
	var live int64
	db.Model(&model.Subscription{}).Where("user_id = ?", user.UUID).Count(&live)
	if live != 0 {
		t.Fatalf("cancelled subscription must not come back, got %d", live)
	}
	var total int64
	db.Model(&model.FeedItem{}).Count(&total)
	if total != 3 {
		t.Fatalf("existing items must be kept, got %d", total)
	}
}

func TestProcessorIgnoresResetAddress(t *testing.T) {
	db, svc, user := newTestDB(t)
	old, _ := svc.EnsureInbox(user.UUID)
	if _, err := svc.ResetInbox(user.UUID); err != nil {
		t.Fatal(err)
	}
	box := newFakeBox()
	box.add(message("1", old.Address))
	report, err := NewProcessor(db, svc, box).RunOnce(context.Background())
	if err != nil || report.Unmatched != 1 || report.Imported != 0 {
		t.Fatalf("mail to a retired address must be dropped: %+v %v", report, err)
	}
	var n int64
	db.Model(&model.FeedItem{}).Count(&n)
	if n != 0 {
		t.Fatal("retired address must not create items")
	}
}

func TestSenderSourcesAreSeparatePerUser(t *testing.T) {
	db, svc, user := newTestDB(t)
	other := model.User{Username: "other", Email: "other@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Other", IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	a, _ := svc.EnsureInbox(user.UUID)
	b, _ := svc.EnsureInbox(other.UUID)
	box := newFakeBox()
	box.add(message("1", a.Address))
	box.add(message("2", b.Address))
	if _, err := NewProcessor(db, svc, box).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	var sources int64
	db.Model(&model.FeedSource{}).Count(&sources)
	if sources != 2 {
		t.Fatalf("each user needs a private source per sender, got %d", sources)
	}
	for _, u := range []uuid.UUID{user.UUID, other.UUID} {
		var n int64
		db.Model(&model.Subscription{}).Where("user_id = ?", u).Count(&n)
		if n != 1 {
			t.Fatal(fmt.Sprintf("user %s should have exactly one subscription", u))
		}
	}
}

func TestSummaryOfTrimsMarkupAndLength(t *testing.T) {
	got := summaryOf("<p>你好 &amp; 世界</p><p>" + strings.Repeat("长", 400) + "</p>")
	if !strings.HasPrefix(got, "你好 & 世界 ") || !strings.HasSuffix(got, "…") || strings.Contains(got, "<") {
		t.Fatalf("unexpected summary %q", got)
	}
}

func TestProcessorKeepsHTTPSUnsubscribeLinkAndListsSenders(t *testing.T) {
	db, svc, user := newTestDB(t)
	inbox, _ := svc.EnsureInbox(user.UUID)
	box := newFakeBox()
	first := message("u1", inbox.Address)
	first.ListUnsubscribe = []string{"mailto:leave@sender.example", "https://sender.example/unsub?u=1"}
	box.add(first)
	// 后一封没有退订头：保留之前的链接。不安全的链接一律忽略。
	second := message("u2", inbox.Address)
	second.ListUnsubscribe = []string{"http://sender.example/plain", "javascript:alert(1)", "https://user:pw@sender.example/x"}
	box.add(second)
	if _, err := NewProcessor(db, svc, box).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	senders, err := subscribedSenders(db, user.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if len(senders) != 1 || senders[0].Title != "周刊" || senders[0].UnsubscribeURL != "https://sender.example/unsub?u=1" {
		t.Fatalf("senders = %+v", senders)
	}

	// 退订（软删除订阅）后不再列出。
	if err := db.Where("user_id = ?", user.UUID).Delete(&model.Subscription{}).Error; err != nil {
		t.Fatal(err)
	}
	if senders, _ := subscribedSenders(db, user.UUID); len(senders) != 0 {
		t.Fatalf("unsubscribed sender still listed: %+v", senders)
	}
}
