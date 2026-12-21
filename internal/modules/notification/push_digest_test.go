package notification

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/webpush"
	"atoman/internal/testdb"

	"github.com/google/uuid"
)

type fakePushSender struct {
	mu      sync.Mutex
	enabled bool
	pubKey  string
	sent    []webpush.Message
	failErr error
}

func (f *fakePushSender) Enabled() bool     { return f.enabled }
func (f *fakePushSender) PublicKey() string { return f.pubKey }
func (f *fakePushSender) Send(_ context.Context, _ webpush.Subscription, msg webpush.Message) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		return 410, f.failErr
	}
	f.sent = append(f.sent, msg)
	return 201, nil
}

type fakeDigestMailer struct {
	configured bool
	mu         sync.Mutex
	calls      []struct {
		to, subject, html, key string
	}
}

func (m *fakeDigestMailer) IsConfigured() bool { return m.configured }
func (m *fakeDigestMailer) SendEmailWithIdempotency(_ context.Context, to, subject, htmlBody, idempotencyKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, struct{ to, subject, html, key string }{to, subject, htmlBody, idempotencyKey})
	return nil
}

func testBrowserKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ua key: %v", err)
	}
	authBytes := make([]byte, 16)
	_, _ = rand.Read(authBytes)
	return base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(authBytes)
}

func TestPushSubscriptionLifecycleAndExpiryCleanup(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Notification{}, &model.NotificationPreference{}, &model.NotificationMute{}, &model.PushSubscription{})
	user := model.User{Username: "push-user", Email: "push@example.test", Password: "pw", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	sender := &fakePushSender{enabled: true, pubKey: "test-pub"}
	dispatcher := NewPushDispatcher(context.Background(), db, sender)
	defer dispatcher.Stop()

	svc := NewService(db)
	svc.SetPushDispatcher(dispatcher)
	cu := authctx.CurrentUser{ID: user.UUID, Username: user.Username, Role: authctx.RoleUser}

	p256dh, auth := testBrowserKeys(t)
	endpoint := "https://fcm.googleapis.com/fcm/send/device-1"
	if _, err := svc.SavePushSubscription(cu, PushSubscriptionInput{
		Endpoint: endpoint,
		Keys:     PushKeysInput{P256DH: p256dh, Auth: auth},
	}, "TestBrowser/1.0"); err != nil {
		t.Fatalf("save subscription: %v", err)
	}

	cfg, err := svc.PushConfig(cu)
	if err != nil || !cfg.Enabled || cfg.SubscriptionCount != 1 {
		t.Fatalf("unexpected push config: %+v err=%v", cfg, err)
	}

	// Simulate expired subscription (410 Gone) -> auto hard-deleted.
	sender.failErr = webpush.ErrSubscriptionExpired
	res, err := svc.SendTestPush(context.Background(), cu)
	if err != nil || res.Expired != 1 {
		t.Fatalf("expected 1 expired push, got %+v err=%v", res, err)
	}
	cfgAfter, _ := svc.PushConfig(cu)
	if cfgAfter.SubscriptionCount != 0 {
		t.Fatalf("expected expired subscription to be deleted, got count=%d", cfgAfter.SubscriptionCount)
	}
}

func TestPushRespectsPreferencesAndRedactsMailFollowup(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Notification{}, &model.NotificationPreference{}, &model.NotificationMute{}, &model.PushSubscription{})
	user := model.User{Username: "push-pref", Email: "push-pref@example.test", Password: "pw", IsActive: true}
	_ = db.Create(&user).Error
	p256dh, auth := testBrowserKeys(t)
	_ = db.Create(&model.PushSubscription{UserID: user.UUID, Endpoint: "https://fcm.googleapis.com/fcm/send/p1", P256DH: p256dh, Auth: auth}).Error
	_ = db.Create(&model.NotificationPreference{UserID: user.UUID, Category: "like", EventType: "comment_like", Enabled: false}).Error

	sender := &fakePushSender{enabled: true, pubKey: "k"}
	d := NewPushDispatcher(context.Background(), db, sender)
	defer d.Stop()

	d.deliver(context.Background(), user.UUID, &model.Notification{Type: "comment_like", SourceType: "comment", SourceID: uuid.New()})
	if len(sender.sent) != 0 {
		t.Fatalf("disabled preference should suppress push")
	}
	d.deliver(context.Background(), user.UUID, &model.Notification{
		Type:     "mail_followup",
		Meta:     model.NotificationMeta{"subject": "secret subject", "body": "secret body"},
		SourceID: uuid.New(),
	})
	if len(sender.sent) != 1 {
		t.Fatalf("expected generic push for mail_followup, got %d", len(sender.sent))
	}
	if strings.Contains(sender.sent[0].Title+sender.sent[0].Body, "secret") {
		t.Fatalf("push leaked sensitive mail content: %+v", sender.sent[0])
	}
}

func TestDigestWorkerSendsOncePerWindowAndSkipsEmpty(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Notification{}, &model.NotificationPreference{}, &model.NotificationMute{}, &model.NotificationDigestPreference{}, &model.NotificationDigestRun{})
	active := model.User{Username: "digest-active", Email: "digest@example.test", Password: "pw", IsActive: true}
	empty := model.User{Username: "digest-empty", Email: "empty@example.test", Password: "pw", IsActive: true}
	_ = db.Create(&active).Error
	_ = db.Create(&empty).Error
	_ = db.Create(&model.NotificationDigestPreference{UserID: active.UUID, Frequency: model.DigestFrequencyDaily}).Error
	_ = db.Create(&model.NotificationDigestPreference{UserID: empty.UUID, Frequency: model.DigestFrequencyDaily}).Error
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	_ = db.Create(&model.Notification{
		RecipientID: active.UUID,
		Type:        "comment_reply",
		SourceType:  "comment",
		SourceID:    uuid.New(),
		Base:        model.Base{CreatedAt: now.Add(-2 * time.Hour)},
	}).Error

	mailer := &fakeDigestMailer{configured: true}
	articles := func(userID uuid.UUID, period string) (DigestArticlesSummary, error) {
		if userID == active.UUID {
			return DigestArticlesSummary{
				Total: 1,
				Items: []DigestArticleItem{{Title: "<script>alert(1)</script>新文章", Summary: "摘要", TargetPath: "/posts/post/1"}},
			}, nil
		}
		return DigestArticlesSummary{}, nil
	}

	if err := ProcessDigestOnce(context.Background(), db, mailer, articles, "https://www.atoman.org", now); err != nil {
		t.Fatalf("first digest pass: %v", err)
	}
	if err := ProcessDigestOnce(context.Background(), db, mailer, articles, "https://www.atoman.org", now.Add(time.Minute)); err != nil {
		t.Fatalf("second digest pass: %v", err)
	}
	if len(mailer.calls) != 1 {
		t.Fatalf("expected exactly 1 email sent across two passes in same window, got %d", len(mailer.calls))
	}
	if mailer.calls[0].to != "digest@example.test" || !strings.Contains(mailer.calls[0].html, "&lt;script&gt;") {
		t.Fatalf("unexpected digest email: %+v", mailer.calls[0])
	}
	if !strings.Contains(mailer.calls[0].html, "/users/digest-active/settings#notification") {
		t.Fatalf("expected user settings link in digest footer, got %s", mailer.calls[0].html)
	}
	if !strings.HasPrefix(mailer.calls[0].key, "notif-digest-") {
		t.Fatalf("missing idempotency key prefix: %q", mailer.calls[0].key)
	}
}
