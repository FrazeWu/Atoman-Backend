package notification

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/webpush"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	maxPushSubscriptionsPerUser = 10
	maxPushFailureCount         = 10
	pushQueueSize               = 256
	pushWorkerCount             = 4
)

type pushJob struct {
	recipientID  uuid.UUID
	notification model.Notification
}

// PushSender is implemented by *webpush.Sender and test fakes.
type PushSender interface {
	Enabled() bool
	PublicKey() string
	Send(ctx context.Context, sub webpush.Subscription, msg webpush.Message) (int, error)
}

// PushDispatcher delivers Web Push notifications asynchronously via a bounded worker pool.
type PushDispatcher struct {
	db     *gorm.DB
	sender PushSender
	queue  chan pushJob
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	done   chan struct{}
	once   sync.Once
}

// NewPushDispatcher builds a dispatcher; when sender is nil or disabled, it stays a safe no-op.
func NewPushDispatcher(ctx context.Context, db *gorm.DB, sender PushSender) *PushDispatcher {
	if ctx == nil {
		ctx = context.Background()
	}
	wctx, cancel := context.WithCancel(ctx)
	d := &PushDispatcher{
		db:     db,
		sender: sender,
		queue:  make(chan pushJob, pushQueueSize),
		ctx:    wctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if d.Enabled() {
		for i := 0; i < pushWorkerCount; i++ {
			d.wg.Add(1)
			go d.worker()
		}
		go func() {
			<-wctx.Done()
			d.wg.Wait()
			close(d.done)
		}()
	} else {
		close(d.done)
	}
	return d
}

// Enabled reports whether outbound Web Push delivery is active.
func (d *PushDispatcher) Enabled() bool {
	return d != nil && d.sender != nil && d.sender.Enabled()
}

// PublicKey returns the configured VAPID public key or empty string when disabled.
func (d *PushDispatcher) PublicKey() string {
	if !d.Enabled() {
		return ""
	}
	return d.sender.PublicKey()
}

// Done is closed once all worker goroutines have exited after context cancellation or Stop.
func (d *PushDispatcher) Done() <-chan struct{} {
	if d == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return d.done
}

// Stop cancels background workers.
func (d *PushDispatcher) Stop() {
	if d == nil {
		return
	}
	d.once.Do(d.cancel)
}

// Enqueue queues a notification for best-effort Web Push delivery without blocking callers.
func (d *PushDispatcher) Enqueue(recipientID uuid.UUID, n *model.Notification) {
	if !d.Enabled() || recipientID == uuid.Nil || n == nil {
		return
	}
	job := pushJob{recipientID: recipientID, notification: *n}
	select {
	case d.queue <- job:
	default:
		log.Printf("WARN: webpush queue full; dropping push for notification type=%s", n.Type)
	}
}

func (d *PushDispatcher) worker() {
	defer d.wg.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case job := <-d.queue:
			d.deliver(d.ctx, job.recipientID, &job.notification)
		}
	}
}

func (d *PushDispatcher) deliver(ctx context.Context, recipientID uuid.UUID, n *model.Notification) {
	if d.db == nil || !d.Enabled() {
		return
	}
	if !d.isNotificationAllowed(ctx, recipientID, n) {
		return
	}
	var subs []model.PushSubscription
	if err := d.db.WithContext(ctx).Where("user_id = ?", recipientID).Find(&subs).Error; err != nil || len(subs) == 0 {
		return
	}
	msg := buildPushMessage(n)
	for _, sub := range subs {
		d.sendToSubscription(ctx, sub, msg)
	}
}

// SendTest dispatches a test push message synchronously to all subscriptions belonging to userID.
func (d *PushDispatcher) SendTest(ctx context.Context, userID uuid.UUID) (sent, failed, expired int, err error) {
	if !d.Enabled() {
		return 0, 0, 0, webpush.ErrDisabled
	}
	var subs []model.PushSubscription
	if err := d.db.WithContext(ctx).Where("user_id = ?", userID).Find(&subs).Error; err != nil {
		return 0, 0, 0, err
	}
	msg := webpush.Message{
		Title: "Atoman 测试通知",
		Body:  "浏览器推送已正常工作。",
		URL:   "/settings#notification",
		Tag:   "atoman-push-test",
	}
	for _, sub := range subs {
		sendErr := d.sendToSubscription(ctx, sub, msg)
		if sendErr == nil {
			sent++
		} else if errors.Is(sendErr, webpush.ErrSubscriptionExpired) {
			expired++
		} else {
			failed++
		}
	}
	return sent, failed, expired, nil
}

func (d *PushDispatcher) sendToSubscription(ctx context.Context, sub model.PushSubscription, msg webpush.Message) error {
	_, err := d.sender.Send(ctx, webpush.Subscription{
		Endpoint: sub.Endpoint,
		P256DH:   sub.P256DH,
		Auth:     sub.Auth,
	}, msg)
	if err == nil {
		now := time.Now().UTC()
		_ = d.db.WithContext(ctx).Model(&model.PushSubscription{}).
			Where("id = ?", sub.ID).
			Updates(map[string]any{"last_success_at": &now, "failure_count": 0}).Error
		return nil
	}
	if errors.Is(err, webpush.ErrSubscriptionExpired) {
		_ = d.db.WithContext(ctx).Delete(&model.PushSubscription{}, "id = ?", sub.ID).Error
		return err
	}
	nextFailures := sub.FailureCount + 1
	if nextFailures >= maxPushFailureCount {
		_ = d.db.WithContext(ctx).Delete(&model.PushSubscription{}, "id = ?", sub.ID).Error
	} else {
		_ = d.db.WithContext(ctx).Model(&model.PushSubscription{}).
			Where("id = ?", sub.ID).
			Update("failure_count", nextFailures).Error
	}
	return err
}

func (d *PushDispatcher) isNotificationAllowed(ctx context.Context, recipientID uuid.UUID, n *model.Notification) bool {
	var disabledCount int64
	if err := d.db.WithContext(ctx).Model(&model.NotificationPreference{}).
		Where("user_id = ? AND event_type = ? AND enabled = ? AND deleted_at IS NULL", recipientID, n.Type, false).
		Count(&disabledCount).Error; err == nil && disabledCount > 0 {
		return false
	}
	if n.SourceType != "" && n.SourceID != uuid.Nil {
		var mutedCount int64
		if err := d.db.WithContext(ctx).Model(&model.NotificationMute{}).
			Where("user_id = ? AND source_type = ? AND source_id = ? AND deleted_at IS NULL", recipientID, n.SourceType, n.SourceID).
			Count(&mutedCount).Error; err == nil && mutedCount > 0 {
			return false
		}
	}
	return true
}

// buildPushMessage creates a concise push payload and deliberately excludes sensitive body fields (e.g. mail_followup).
func buildPushMessage(n *model.Notification) webpush.Message {
	if n.Type == announcementNotificationType {
		title := strings.TrimSpace(notificationMetaString(n.Meta, "title"))
		if title == "" {
			title = "站点公告"
		}
		path := strings.TrimSpace(notificationMetaString(n.Meta, "path"))
		if !validAnnouncementPath(path) || path == "" {
			path = "/inbox"
		}
		return webpush.Message{
			Title: truncateRunes(title, 80),
			Body:  truncateRunes(strings.TrimSpace(notificationMetaString(n.Meta, "body")), 140),
			URL:   path,
			Tag:   "announcement-" + n.SourceID.String(),
		}
	}

	title := "Atoman 新通知"
	body := "打开通知中心查看最新动态。"
	switch categoryForType(n.Type) {
	case "like":
		title = "收到新的点赞"
		body = "有人点赞了你的内容。"
	case "reply":
		title = "收到新的回复"
		body = "有人回复了你的评论或话题。"
	case "mention":
		title = "有人提到了你"
		body = "打开通知中心查看详情。"
	case "interaction":
		title = "收到新的互动"
		body = "你的内容或关注话题有新动态。"
	case "collaboration":
		title = "协作提醒"
		body = "你有一条新的协作动态。"
	}
	return webpush.Message{
		Title: title,
		Body:  body,
		URL:   "/inbox",
		Tag:   "notif-" + categoryTag(n.Type),
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// categoryTag avoids leaking identifiers inside tag names.
func categoryTag(t string) string {
	return categoryForType(t)
}
