package newsletter

import (
	"context"
	"errors"
	"os"
	"strings"

	"atoman/internal/modules/mail"
)

// JMAPMailbox 读取专用收件账号的收件箱。
type JMAPMailbox struct {
	client    *mail.StalwartJMAPClient
	cred      mail.StalwartCredential
	accountID string
	mailboxID string
}

// NewJMAPMailboxFromEnv 使用以下环境变量连接专用账号：
// ATOMAN_MAIL_STALWART_URL、NEWSLETTER_STALWART_ACCOUNT_ID、NEWSLETTER_STALWART_API_KEY。
func NewJMAPMailboxFromEnv(ctx context.Context) (*JMAPMailbox, error) {
	accountID := strings.TrimSpace(os.Getenv("NEWSLETTER_STALWART_ACCOUNT_ID"))
	apiKey := strings.TrimSpace(os.Getenv("NEWSLETTER_STALWART_API_KEY"))
	if accountID == "" || apiKey == "" {
		return nil, errors.New("newsletter mailbox is not configured")
	}
	client, err := mail.NewStalwartJMAPClient(os.Getenv("ATOMAN_MAIL_STALWART_URL"), nil)
	if err != nil {
		return nil, err
	}
	cred := mail.StalwartBearer(apiKey)
	boxes, err := client.Mailboxes(ctx, cred, accountID)
	if err != nil {
		return nil, err
	}
	for _, box := range boxes {
		if box.Role != nil && *box.Role == "inbox" {
			return &JMAPMailbox{client: client, cred: cred, accountID: accountID, mailboxID: box.ID}, nil
		}
	}
	return nil, errors.New("newsletter inbox folder not found")
}

func (m *JMAPMailbox) UnseenIDs(ctx context.Context, limit int) ([]string, error) {
	return m.client.ListUnseenIDs(ctx, m.cred, m.accountID, m.mailboxID, limit)
}

func (m *JMAPMailbox) Read(ctx context.Context, id string) (mail.NewsletterEmail, error) {
	return m.client.ReadNewsletterEmail(ctx, m.cred, m.accountID, m.mailboxID, id)
}

func (m *JMAPMailbox) MarkSeen(ctx context.Context, id string) error {
	return m.client.MarkEmailSeen(ctx, m.cred, m.accountID, m.mailboxID, id)
}
