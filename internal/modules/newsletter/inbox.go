// Package newsletter 把用户专属收件地址收到的邮件转成订阅文章。
package newsletter

import (
	"crypto/rand"
	"errors"
	"math/big"
	"os"
	"strings"

	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DefaultDomain 是 newsletter 收件地址使用的独立子域。
const DefaultDomain = "nl.atoman.org"

const addressAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
const addressLength = 10

// DomainFromEnv 返回收件域名，可用 NEWSLETTER_DOMAIN 覆盖。
func DomainFromEnv() string {
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("NEWSLETTER_DOMAIN"))); value != "" {
		return value
	}
	return DefaultDomain
}

type Service struct {
	db     *gorm.DB
	domain string
}

func NewService(db *gorm.DB, domain string) *Service {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		domain = DefaultDomain
	}
	return &Service{db: db, domain: domain}
}

func (s *Service) Domain() string { return s.domain }

func randomLocalPart() (string, error) {
	max := big.NewInt(int64(len(addressAlphabet)))
	out := make([]byte, addressLength)
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = addressAlphabet[n.Int64()]
	}
	return string(out), nil
}

// ActiveInbox 返回用户当前有效的收件地址，没有时返回 nil。
func (s *Service) ActiveInbox(userID uuid.UUID) (*model.NewsletterInbox, error) {
	var inbox model.NewsletterInbox
	err := s.db.Where("user_id = ? AND status = ?", userID, model.NewsletterInboxActive).First(&inbox).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inbox, nil
}

// EnsureInbox 返回有效地址，没有时创建一个。
func (s *Service) EnsureInbox(userID uuid.UUID) (*model.NewsletterInbox, error) {
	return s.rotate(userID, false)
}

// ResetInbox 停用旧地址并生成新地址。
func (s *Service) ResetInbox(userID uuid.UUID) (*model.NewsletterInbox, error) {
	return s.rotate(userID, true)
}

func (s *Service) rotate(userID uuid.UUID, reset bool) (*model.NewsletterInbox, error) {
	if userID == uuid.Nil {
		return nil, errors.New("user id is required")
	}
	var result *model.NewsletterInbox
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 同一用户串行化，避免并发创建出两个有效地址。
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "newsletter_inbox:"+userID.String()).Error; err != nil {
			return err
		}
		var current model.NewsletterInbox
		err := tx.Where("user_id = ? AND status = ?", userID, model.NewsletterInboxActive).First(&current).Error
		if err == nil && !reset {
			result = &current
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if err := tx.Model(&model.NewsletterInbox{}).Where("id = ?", current.ID).Update("status", model.NewsletterInboxDisabled).Error; err != nil {
				return err
			}
		}
		for attempt := 0; attempt < 5; attempt++ {
			local, err := randomLocalPart()
			if err != nil {
				return err
			}
			next := model.NewsletterInbox{UserID: userID, Address: local + "@" + s.domain, Status: model.NewsletterInboxActive}
			created := tx.Exec("SAVEPOINT newsletter_address").Error
			if created != nil {
				return created
			}
			if err := tx.Create(&next).Error; err != nil {
				if rollback := tx.Exec("ROLLBACK TO SAVEPOINT newsletter_address").Error; rollback != nil {
					return rollback
				}
				continue
			}
			result = &next
			return nil
		}
		return errors.New("could not allocate a unique newsletter address")
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// inboxByAddress 只返回有效地址对应的用户。
func (s *Service) inboxByAddress(address string) (*model.NewsletterInbox, error) {
	var inbox model.NewsletterInbox
	err := s.db.Where("address = ? AND status = ?", strings.ToLower(strings.TrimSpace(address)), model.NewsletterInboxActive).First(&inbox).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inbox, nil
}
