package notification

import (
	"context"
	"fmt"
	"html"
	"log"
	"net/url"
	"strings"
	"time"

	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	digestPollInterval   = 5 * time.Minute
	digestStartupDelay   = 30 * time.Second
	digestBatchLimit     = 20
	digestLeaseDuration  = 2 * time.Minute
	digestMaxAttempts    = 3
	digestRetryBackoff   = 15 * time.Minute
	digestStatusPending  = "pending"
	digestStatusSending  = "sending"
	digestStatusSent     = "sent"
	digestStatusSkipped  = "skipped"
	digestStatusFailed   = "failed"
)

// DigestMailer sends idempotent digest emails.
type DigestMailer interface {
	IsConfigured() bool
	SendEmailWithIdempotency(ctx context.Context, to, subject, htmlBody, idempotencyKey string) error
}

// DigestArticleItem summarizes one subscribed blog article in the digest email.
type DigestArticleItem struct {
	Title      string
	Summary    string
	TargetPath string
}

// DigestArticlesSummary holds subscribed blog posts for a digest window.
type DigestArticlesSummary struct {
	Total int64
	Items []DigestArticleItem
}

// DigestArticleProvider fetches recent subscribed blog articles for a user.
type DigestArticleProvider func(userID uuid.UUID, period string) (DigestArticlesSummary, error)

// StartDigestWorker launches the background scheduler for daily/weekly notification digest emails.
func StartDigestWorker(
	ctx context.Context,
	db *gorm.DB,
	mailer DigestMailer,
	articles DigestArticleProvider,
	frontendURL string,
) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if db == nil || mailer == nil || !mailer.IsConfigured() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(digestStartupDelay):
		}
		ticker := time.NewTicker(digestPollInterval)
		defer ticker.Stop()
		for {
			if err := ProcessDigestOnce(ctx, db, mailer, articles, frontendURL, time.Now().UTC()); err != nil && ctx.Err() == nil {
				log.Printf("WARN: notification digest pass failed: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

// ProcessDigestOnce enqueues missing window runs for opted-in users and processes up to digestBatchLimit runs.
func ProcessDigestOnce(
	ctx context.Context,
	db *gorm.DB,
	mailer DigestMailer,
	articles DigestArticleProvider,
	frontendURL string,
	now time.Time,
) error {
	if db == nil || mailer == nil || !mailer.IsConfigured() {
		return nil
	}
	now = now.UTC()
	if err := enqueueDueDigestRuns(ctx, db, now); err != nil {
		return err
	}
	for i := 0; i < digestBatchLimit; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		worked, err := claimAndSendDigestRun(ctx, db, mailer, articles, frontendURL, now)
		if err != nil {
			return err
		}
		if !worked {
			return nil
		}
	}
	return nil
}

func digestWindowKey(period string, now time.Time) string {
	now = now.UTC()
	if period == model.DigestFrequencyWeekly {
		y, w := now.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", y, w)
	}
	return now.Format("2006-01-02")
}

func digestWindowDuration(period string) (blogPeriod string, d time.Duration) {
	if period == model.DigestFrequencyWeekly {
		return "week", 7 * 24 * time.Hour
	}
	return "day", 24 * time.Hour
}

func enqueueDueDigestRuns(ctx context.Context, db *gorm.DB, now time.Time) error {
	var prefs []model.NotificationDigestPreference
	if err := db.WithContext(ctx).
		Where("frequency IN ?", []string{model.DigestFrequencyDaily, model.DigestFrequencyWeekly}).
		Find(&prefs).Error; err != nil {
		return err
	}
	for _, pref := range prefs {
		windowKey := digestWindowKey(pref.Frequency, now)
		run := model.NotificationDigestRun{
			UserID:        pref.UserID,
			Period:        pref.Frequency,
			WindowKey:     windowKey,
			Status:        digestStatusPending,
			NextAttemptAt: now,
		}
		if err := db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "period"}, {Name: "window_key"}},
			DoNothing: true,
		}).Create(&run).Error; err != nil {
			return err
		}
	}
	return nil
}

func claimAndSendDigestRun(
	ctx context.Context,
	db *gorm.DB,
	mailer DigestMailer,
	articles DigestArticleProvider,
	frontendURL string,
	now time.Time,
) (bool, error) {
	leaseToken := uuid.NewString()
	leaseUntil := now.Add(digestLeaseDuration)
	var run model.NotificationDigestRun

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where(
			"(status = ? AND next_attempt_at <= ?) OR (status = ? AND lease_until <= ?)",
			digestStatusPending, now, digestStatusSending, now,
		).Order("next_attempt_at ASC, created_at ASC").Limit(1)
		if tx.Dialector.Name() == "postgres" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := q.Find(&run).Error; err != nil {
			return err
		}
		if run.ID == uuid.Nil {
			return gorm.ErrRecordNotFound
		}
		firstAttempt := run.FirstAttemptAt
		if firstAttempt == nil {
			t := now
			firstAttempt = &t
		}
		res := tx.Model(&model.NotificationDigestRun{}).
			Where("id = ?", run.ID).
			Updates(map[string]any{
				"status":           digestStatusSending,
				"attempts":         run.Attempts + 1,
				"first_attempt_at": firstAttempt,
				"lease_token":      leaseToken,
				"lease_until":      leaseUntil,
			})
		if res.Error != nil {
			return res.Error
		}
		run.Attempts++
		run.FirstAttemptAt = firstAttempt
		run.LeaseToken = leaseToken
		run.LeaseUntil = &leaseUntil
		return nil
	})
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return false, nil
		}
		return false, err
	}

	var user model.User
	if err := db.WithContext(ctx).Where("uuid = ? AND is_active = ?", run.UserID, true).First(&user).Error; err != nil {
		return true, finishDigestRun(ctx, db, run.ID, leaseToken, map[string]any{
			"status":      digestStatusSkipped,
			"last_error":  "user unavailable",
			"lease_token": "",
			"lease_until": nil,
		})
	}
	email := strings.TrimSpace(user.Email)
	if email == "" || strings.ContainsAny(email, "\r\n") {
		return true, finishDigestRun(ctx, db, run.ID, leaseToken, map[string]any{
			"status":      digestStatusSkipped,
			"last_error":  "missing recipient email",
			"lease_token": "",
			"lease_until": nil,
		})
	}

	blogPeriod, duration := digestWindowDuration(run.Period)
	windowStart := now.Add(-duration)
	repo := NewRepo(db.WithContext(ctx))
	var notifCount int64
	if err := repo.visibleNotifications(user.UUID).
		Where("read_at IS NULL AND created_at >= ?", windowStart).
		Count(&notifCount).Error; err != nil {
		return true, markDigestFailed(ctx, db, &run, leaseToken, now, err)
	}
	var catCounts []struct {
		Type  string
		Count int64
	}
	if err := repo.visibleNotifications(user.UUID).
		Select("type, COUNT(*) AS count").
		Where("read_at IS NULL AND created_at >= ?", windowStart).
		Group("type").
		Scan(&catCounts).Error; err != nil {
		return true, markDigestFailed(ctx, db, &run, leaseToken, now, err)
	}
	byCat := map[string]int64{}
	for _, cc := range catCounts {
		// Deliberately exclude mail_followup details from emails.
		if strings.HasPrefix(cc.Type, "mail_") {
			continue
		}
		byCat[categoryForType(cc.Type)] += cc.Count
	}

	var articleSummary DigestArticlesSummary
	if articles != nil {
		summary, err := articles(user.UUID, blogPeriod)
		if err != nil {
			return true, markDigestFailed(ctx, db, &run, leaseToken, now, err)
		}
		articleSummary = summary
	}

	if notifCount == 0 && articleSummary.Total == 0 {
		return true, finishDigestRun(ctx, db, run.ID, leaseToken, map[string]any{
			"status":             digestStatusSkipped,
			"notification_count": 0,
			"post_count":         0,
			"lease_token":        "",
			"lease_until":        nil,
		})
	}

	subject, body := buildDigestEmail(run.Period, run.WindowKey, user.Username, notifCount, byCat, articleSummary, frontendURL)
	idempotencyKey := "notif-digest-" + run.ID.String()
	if err := mailer.SendEmailWithIdempotency(ctx, email, subject, body, idempotencyKey); err != nil {
		return true, markDigestFailed(ctx, db, &run, leaseToken, now, err)
	}
	sentAt := now
	return true, finishDigestRun(ctx, db, run.ID, leaseToken, map[string]any{
		"status":             digestStatusSent,
		"sent_at":            &sentAt,
		"recipient_email":    email,
		"notification_count": notifCount,
		"post_count":         articleSummary.Total,
		"last_error":         "",
		"lease_token":        "",
		"lease_until":        nil,
	})
}

func finishDigestRun(ctx context.Context, db *gorm.DB, id uuid.UUID, leaseToken string, updates map[string]any) error {
	return db.WithContext(ctx).Model(&model.NotificationDigestRun{}).
		Where("id = ? AND lease_token = ?", id, leaseToken).
		Updates(updates).Error
}

func markDigestFailed(ctx context.Context, db *gorm.DB, run *model.NotificationDigestRun, leaseToken string, now time.Time, cause error) error {
	status := digestStatusPending
	if run.Attempts >= digestMaxAttempts {
		status = digestStatusFailed
	}
	msg := cause.Error()
	if len(msg) > 480 {
		msg = msg[:480]
	}
	return finishDigestRun(ctx, db, run.ID, leaseToken, map[string]any{
		"status":          status,
		"next_attempt_at": now.Add(digestRetryBackoff * time.Duration(run.Attempts)),
		"last_error":      msg,
		"lease_token":     "",
		"lease_until":     nil,
	})
}

func buildDigestEmail(period, windowKey, username string, notifCount int64, byCat map[string]int64, articles DigestArticlesSummary, frontendURL string) (subject, htmlBody string) {
	baseURL := strings.TrimRight(strings.TrimSpace(frontendURL), "/")
	if baseURL == "" {
		baseURL = "https://www.atoman.org"
	}
	periodLabel := "每日摘要"
	if period == model.DigestFrequencyWeekly {
		periodLabel = "每周摘要"
	}
	subject = fmt.Sprintf("Atoman %s（%s）", periodLabel, windowKey)

	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><title>`)
	b.WriteString(html.EscapeString(subject))
	b.WriteString(`</title></head><body style="margin:0;padding:24px;background:#f8fafc;color:#0f172a;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;line-height:1.6;">`)
	b.WriteString(`<div style="max-width:560px;margin:0 auto;background:#ffffff;border:1px solid #e2e8f0;padding:28px;">`)
	b.WriteString(`<h1 style="margin:0 0 12px;font-size:20px;">`)
	b.WriteString(html.EscapeString(subject))
	b.WriteString(`</h1>`)

	if notifCount > 0 {
		b.WriteString(fmt.Sprintf(`<p style="margin:0 0 12px;">期间共有 <strong>%d</strong> 条未读通知。</p>`, notifCount))
		catOrder := []struct {
			key   string
			label string
		}{
			{"reply", "回复"},
			{"mention", "提及"},
			{"like", "点赞"},
			{"interaction", "互动"},
			{"collaboration", "协作"},
			{"system", "系统"},
		}
		b.WriteString(`<ul style="margin:0 0 18px;padding-left:20px;">`)
		for _, c := range catOrder {
			if n := byCat[c.key]; n > 0 {
				b.WriteString(fmt.Sprintf(`<li>%s：%d 条</li>`, html.EscapeString(c.label), n))
			}
		}
		b.WriteString(`</ul>`)
		b.WriteString(fmt.Sprintf(`<p style="margin:0 0 20px;"><a href="%s/inbox" style="color:#2563eb;">前往通知中心</a></p>`, html.EscapeString(baseURL)))
	}

	if articles.Total > 0 {
		b.WriteString(fmt.Sprintf(`<h2 style="margin:16px 0 8px;font-size:16px;">订阅更新（%d 篇）</h2>`, articles.Total))
		b.WriteString(`<ul style="margin:0 0 18px;padding-left:20px;">`)
		for _, item := range articles.Items {
			target := item.TargetPath
			if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
				target = "/"
			}
			b.WriteString(fmt.Sprintf(`<li style="margin-bottom:8px;"><a href="%s%s" style="color:#0f172a;font-weight:600;text-decoration:none;">%s</a>`, html.EscapeString(baseURL), html.EscapeString(target), html.EscapeString(item.Title)))
			if s := strings.TrimSpace(item.Summary); s != "" {
				b.WriteString(fmt.Sprintf(`<div style="color:#475569;font-size:13px;">%s</div>`, html.EscapeString(truncateRunes(s, 120))))
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul>`)
	}

	settingsPath := "/inbox"
	if trimmed := strings.TrimSpace(username); trimmed != "" {
		settingsPath = "/users/" + url.PathEscape(trimmed) + "/settings#notification"
	}
	b.WriteString(fmt.Sprintf(`<hr style="border:none;border-top:1px solid #e2e8f0;margin:24px 0 12px;"><p style="margin:0;color:#64748b;font-size:12px;">如需调整邮件频率或退订，请访问 <a href="%s%s" style="color:#64748b;">通知设置</a>。</p></div></body></html>`, html.EscapeString(baseURL), html.EscapeString(settingsPath)))
	return subject, b.String()
}
