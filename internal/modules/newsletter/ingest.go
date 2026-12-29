package newsletter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"html"
	"log"
	netmail "net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/mail"
	"atoman/internal/service"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxMessageBytes = 2 << 20
	batchSize       = 50
	summaryRunes    = 280
)

// Mailbox 是专用收件账号的最小读写接口，便于在测试里替换。
type Mailbox interface {
	UnseenIDs(ctx context.Context, limit int) ([]string, error)
	Read(ctx context.Context, id string) (mail.NewsletterEmail, error)
	MarkSeen(ctx context.Context, id string) error
}

// Report 汇总一次收信的结果，不含邮件内容。
type Report struct {
	Imported     int `json:"imported"`
	Duplicate    int `json:"duplicate"`
	Unmatched    int `json:"unmatched"`
	Unsubscribed int `json:"unsubscribed"`
	TooLarge     int `json:"too_large"`
	Rejected     int `json:"rejected"`
	Failed       int `json:"failed"`
}

type Processor struct {
	db      *gorm.DB
	service *Service
	box     Mailbox
	now     func() time.Time
}

func NewProcessor(db *gorm.DB, svc *Service, box Mailbox) *Processor {
	return &Processor{db: db, service: svc, box: box, now: time.Now}
}

type outcome int

const (
	outcomeImported outcome = iota
	outcomeDuplicate
	outcomeUnmatched
	outcomeUnsubscribed
	outcomeTooLarge
	outcomeRejected
)

// RunOnce 处理一批未读邮件。数据库等可重试错误不会标记已读，下次再处理。
func (p *Processor) RunOnce(ctx context.Context) (Report, error) {
	var report Report
	ids, err := p.box.UnseenIDs(ctx, batchSize)
	if err != nil {
		return report, err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		result, err := p.processOne(ctx, id)
		if err != nil {
			report.Failed++
			log.Printf("newsletter: message %s failed: %v", id, err)
			continue
		}
		switch result {
		case outcomeImported:
			report.Imported++
		case outcomeDuplicate:
			report.Duplicate++
		case outcomeUnmatched:
			report.Unmatched++
		case outcomeUnsubscribed:
			report.Unsubscribed++
		case outcomeTooLarge:
			report.TooLarge++
		case outcomeRejected:
			report.Rejected++
		}
		if err := p.box.MarkSeen(ctx, id); err != nil {
			report.Failed++
			log.Printf("newsletter: mark seen %s failed: %v", id, err)
		}
	}
	return report, nil
}

func (p *Processor) processOne(ctx context.Context, id string) (outcome, error) {
	email, err := p.box.Read(ctx, id)
	if err != nil {
		return 0, err
	}
	userID, matched, err := p.recipientUser(email)
	if err != nil {
		return 0, err
	}
	if !matched {
		return outcomeUnmatched, nil
	}
	if email.Truncated || len(email.HTML)+len(email.PlainText) > maxMessageBytes {
		return outcomeTooLarge, nil
	}
	senderAddress, senderName := senderOf(email)
	if senderAddress == "" {
		return outcomeRejected, nil
	}
	content := email.HTML
	if strings.TrimSpace(content) == "" {
		content = plainTextToHTML(email.PlainText)
	}
	candidate, err := service.SanitizeFeedContent("", content)
	if err != nil {
		return outcomeRejected, nil
	}

	var result outcome
	err = p.db.Transaction(func(tx *gorm.DB) error {
		source, err := findOrCreateSource(tx, userID, senderAddress, senderName)
		if err != nil {
			return err
		}
		state, err := ensureSubscription(tx, userID, source)
		if err != nil {
			return err
		}
		if state == subscriptionRemoved {
			result = outcomeUnsubscribed
			return nil
		}
		if err := rememberUnsubscribeURL(tx, source.ID, email.ListUnsubscribe, p.now()); err != nil {
			return err
		}
		item := p.buildItem(source, email, senderName, candidate)
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&item)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 0 {
			result = outcomeDuplicate
			return nil
		}
		result = outcomeImported
		return nil
	})
	if err != nil {
		return 0, err
	}
	return result, nil
}

// recipientUser 在收件人里找属于本域名且仍然有效的地址。
func (p *Processor) recipientUser(email mail.NewsletterEmail) (uuid.UUID, bool, error) {
	domain := "@" + p.service.Domain()
	for _, group := range [][]mail.MailAddress{email.To, email.Cc} {
		for _, recipient := range group {
			address := strings.ToLower(strings.TrimSpace(recipient.Email))
			if !strings.HasSuffix(address, domain) {
				continue
			}
			inbox, err := p.service.inboxByAddress(address)
			if err != nil {
				return uuid.Nil, false, err
			}
			if inbox != nil {
				return inbox.UserID, true, nil
			}
		}
	}
	return uuid.Nil, false, nil
}

func senderOf(email mail.NewsletterEmail) (address, name string) {
	if len(email.From) == 0 {
		return "", ""
	}
	address = strings.ToLower(strings.TrimSpace(email.From[0].Email))
	if parsed, err := netmail.ParseAddress(address); err == nil && parsed != nil {
		address = strings.ToLower(parsed.Address)
	}
	if !strings.Contains(address, "@") {
		return "", ""
	}
	name = strings.TrimSpace(email.From[0].Name)
	if name == "" {
		name = address[strings.LastIndex(address, "@")+1:]
	}
	return address, name
}

func sourceHash(userID uuid.UUID, senderDomain string) string {
	sum := sha256.Sum256([]byte("newsletter:" + userID.String() + ":" + senderDomain))
	return hex.EncodeToString(sum[:])
}

// findOrCreateSource 每个用户每个发件人域名一个来源。
func findOrCreateSource(tx *gorm.DB, userID uuid.UUID, senderAddress, senderName string) (model.FeedSource, error) {
	domain := senderAddress[strings.LastIndex(senderAddress, "@")+1:]
	hash := sourceHash(userID, domain)
	var source model.FeedSource
	err := tx.Where("hash = ?", hash).First(&source).Error
	if err == nil {
		return source, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return source, err
	}
	source = model.FeedSource{
		SourceType: model.SourceTypeNewsletter,
		Provider:   "newsletter",
		Hash:       hash,
		Title:      senderName,
		SiteURL:    "https://" + domain,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&source).Error; err != nil {
		return source, err
	}
	// 并发创建时 DoNothing 不会回填 ID，重新读取。
	if err := tx.Where("hash = ?", hash).First(&source).Error; err != nil {
		return source, err
	}
	return source, nil
}

// unsubscribeURLOf 从 List-Unsubscribe 里取第一个 https 链接；mailto 和其他协议不用。
func unsubscribeURLOf(links []string) string {
	for _, raw := range links {
		raw = strings.TrimSpace(raw)
		if len(raw) > 2048 {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
			continue
		}
		return parsed.String()
	}
	return ""
}

// rememberUnsubscribeURL 保存来源最近一封邮件的退订链接；新邮件没有链接时保留旧值。
func rememberUnsubscribeURL(tx *gorm.DB, sourceID uuid.UUID, links []string, now time.Time) error {
	link := unsubscribeURLOf(links)
	if link == "" {
		return nil
	}
	sender := model.NewsletterSender{FeedSourceID: sourceID, UnsubscribeURL: link, UpdatedAt: now.UTC()}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "feed_source_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"unsubscribe_url", "updated_at"}),
	}).Create(&sender).Error
}

type subscriptionState int

const (
	subscriptionActive subscriptionState = iota
	subscriptionRemoved
)

// ensureSubscription 首次收到邮件时自动订阅。用户取消订阅后不再自动恢复。
func ensureSubscription(tx *gorm.DB, userID uuid.UUID, source model.FeedSource) (subscriptionState, error) {
	var existing model.Subscription
	err := tx.Unscoped().Where("user_id = ? AND feed_source_id = ?", userID, source.ID).First(&existing).Error
	if err == nil {
		if existing.DeletedAt.Valid {
			return subscriptionRemoved, nil
		}
		return subscriptionActive, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return subscriptionActive, err
	}
	subscription := model.Subscription{UserID: userID, FeedSourceID: source.ID, Title: source.Title}
	if err := tx.Create(&subscription).Error; err != nil {
		return subscriptionActive, err
	}
	return subscriptionActive, nil
}

func (p *Processor) buildItem(source model.FeedSource, email mail.NewsletterEmail, author string, candidate service.ReaderCandidate) model.FeedItem {
	guid := strings.TrimSpace(email.MessageID)
	if guid == "" {
		guid = "jmap:" + email.ID
	}
	published := p.now().UTC()
	if parsed, err := time.Parse(time.RFC3339, email.ReceivedAt); err == nil {
		published = parsed.UTC()
	}
	title := strings.TrimSpace(email.Subject)
	if title == "" {
		title = "（无标题）"
	}
	item := model.FeedItem{
		FeedSourceID:       source.ID,
		GUID:               guid,
		Title:              title,
		Author:             author,
		PublishedAt:        published,
		FetchedAt:          p.now().UTC(),
		Summary:            summaryOf(candidate.HTML),
		FeedContentHTML:    candidate.HTML,
		ReaderHTML:         service.CompactReaderHTML(candidate.HTML, candidate.HTML, ""),
		ReaderSource:       service.ReaderSourceFeed,
		ReaderQualityScore: candidate.QualityScore,
		ReaderQualityFlags: service.ReaderQualityFlagsJSON(candidate.QualityFlags),
		ReaderVersion:      service.ReaderVersionCurrent,
		ReaderContentHash:  candidate.ContentHash,
	}
	return item
}

func plainTextToHTML(text string) string {
	var out strings.Builder
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		out.WriteString("<p>")
		out.WriteString(strings.ReplaceAll(html.EscapeString(paragraph), "\n", "<br>"))
		out.WriteString("</p>")
	}
	return out.String()
}

// summaryOf 取正文开头的纯文字作为列表摘要。
func summaryOf(contentHTML string) string {
	var text strings.Builder
	inTag := false
	for _, r := range contentHTML {
		switch {
		case r == '<':
			inTag = true
			text.WriteRune(' ')
		case r == '>':
			inTag = false
		case !inTag:
			text.WriteRune(r)
		}
	}
	collapsed := strings.Join(strings.Fields(html.UnescapeString(text.String())), " ")
	if utf8.RuneCountInString(collapsed) <= summaryRunes {
		return collapsed
	}
	return string([]rune(collapsed)[:summaryRunes]) + "…"
}
