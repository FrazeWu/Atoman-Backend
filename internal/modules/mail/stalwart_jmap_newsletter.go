package mail

import (
	"context"
	"errors"
)

// maxNewsletterBodyBytes 是单封 newsletter 正文的读取上限（2MB）。
const maxNewsletterBodyBytes = 2 << 20

// NewsletterEmail 是 newsletter 收信用的原始邮件。HTML 未清洗，必须由调用方清洗后再使用。
type NewsletterEmail struct {
	ID         string
	MessageID  string
	Subject    string
	ReceivedAt string
	From       []MailAddress
	To         []MailAddress
	Cc         []MailAddress
	HTML       string
	PlainText  string
	Truncated  bool
	// ListUnsubscribe 是 List-Unsubscribe 头里的链接（可能含 mailto:），未校验。
	ListUnsubscribe []string
}

// listUnsubscribeProperty 让 JMAP 把 List-Unsubscribe 头解析成链接数组。
const listUnsubscribeProperty = "header:List-Unsubscribe:asURLs"

type newsletterJMAPEmail struct {
	jmapFullEmail
	ListUnsubscribe []string `json:"header:List-Unsubscribe:asURLs"`
}

// ListUnseenIDs 返回收件箱里尚未标记已读的邮件 ID，按到达时间从旧到新。
func (s *StalwartJMAPClient) ListUnseenIDs(ctx context.Context, cred StalwartCredential, accountID, mailboxID string, limit int) ([]string, error) {
	if !validJMAPScopedID(accountID) || !validJMAPScopedID(mailboxID) || limit < 1 || limit > 100 {
		return nil, errors.New("Invalid mail search scope or limit")
	}
	var query struct {
		IDs []string `json:"ids"`
	}
	args := map[string]any{
		"accountId": accountID,
		"filter":    map[string]any{"inMailbox": mailboxID, "notKeyword": "$seen"},
		"sort":      []map[string]any{{"property": "receivedAt", "isAscending": true}},
		"limit":     limit,
	}
	if err := s.call(ctx, cred, false, "Email/query", args, &query); err != nil {
		return nil, err
	}
	if len(query.IDs) > limit {
		return nil, errors.New("Stalwart returned more email ids than requested")
	}
	return query.IDs, nil
}

// ReadNewsletterEmail 读取一封邮件的完整正文，供 newsletter 收信使用。
// 与 ReadEmailDetail 不同：不截断到 64KB，不做 Webmail 的 HTML 清洗（会丢掉图片）。
func (s *StalwartJMAPClient) ReadNewsletterEmail(ctx context.Context, cred StalwartCredential, accountID, mailboxID, emailID string) (NewsletterEmail, error) {
	if !validJMAPScopedID(accountID) || !validJMAPScopedID(mailboxID) || !validJMAPScopedID(emailID) {
		return NewsletterEmail{}, errors.New("Invalid scoped mail identifiers")
	}
	var got struct {
		List     []newsletterJMAPEmail `json:"list"`
		NotFound []string              `json:"notFound"`
	}
	args := map[string]any{
		"accountId": accountID, "ids": []string{emailID},
		"properties":          []string{"id", "subject", "receivedAt", "mailboxIds", "from", "to", "cc", "messageId", "textBody", "htmlBody", "bodyValues", listUnsubscribeProperty},
		"bodyProperties":      []string{"partId", "type"},
		"fetchTextBodyValues": true, "fetchHTMLBodyValues": true, "maxBodyValueBytes": maxNewsletterBodyBytes,
	}
	if err := s.call(ctx, cred, false, "Email/get", args, &got); err != nil {
		return NewsletterEmail{}, err
	}
	if len(got.List) != 1 || len(got.NotFound) != 0 || got.List[0].ID != emailID {
		return NewsletterEmail{}, errors.New("Email not found in scoped account")
	}
	src := got.List[0]
	if !src.MailboxIDs[mailboxID] {
		return NewsletterEmail{}, errors.New("Email is not in selected mailbox")
	}
	if len(src.From) > 20 || len(src.To) > 100 || len(src.Cc) > 100 || len(src.TextBody) > 32 || len(src.HTMLBody) > 32 {
		return NewsletterEmail{}, errors.New("Email metadata exceeds safe limits")
	}
	out := NewsletterEmail{
		ID: src.ID, Subject: src.Subject, ReceivedAt: src.ReceivedAt,
		From: src.From, To: src.To, Cc: src.Cc,
	}
	if len(src.MessageID) > 0 {
		out.MessageID = src.MessageID[0]
	}
	if len(src.ListUnsubscribe) <= 8 {
		out.ListUnsubscribe = src.ListUnsubscribe
	}
	collect := func(parts []jmapTextPart, wantType string) string {
		var text string
		for _, part := range parts {
			if part.Type != wantType || part.PartID == "" {
				continue
			}
			value, ok := src.BodyValues[part.PartID]
			if !ok {
				continue
			}
			if value.IsTruncated || value.IsEncodingProblem {
				out.Truncated = true
			}
			text += value.Value
		}
		return text
	}
	out.HTML = collect(src.HTMLBody, "text/html")
	out.PlainText = collect(src.TextBody, "text/plain")
	return out, nil
}
