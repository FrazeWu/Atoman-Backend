package authsession

import (
	"errors"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/pat"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrTooManyPATs is returned when a user already has pat.MaxActiveTokens
// active personal access tokens.
var ErrTooManyPATs = errors.New("too many personal access tokens")

// neverUsed marks a personal access token that has not been used yet.
var neverUsed = time.Unix(0, 0).UTC()

type PATInput struct {
	Name     string
	Scopes   []string
	TTL      time.Duration
	Metadata Metadata
}

type PATCredentials struct {
	Token string
	Item  PATItem
}

type PATItem struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	Scopes      []string   `json:"scopes"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
}

// CreatePAT issues a personal access token at the user's current auth_version.
// The plaintext token is only returned here; only its hash is stored.
func (service *Service) CreatePAT(userID uuid.UUID, input PATInput) (PATCredentials, error) {
	scopes, ok := pat.NormalizeScopes(input.Scopes)
	if !ok || input.TTL <= 0 {
		return PATCredentials{}, ErrInvalid
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > 64 {
		return PATCredentials{}, ErrInvalid
	}
	secret, err := randomCredential()
	if err != nil {
		return PATCredentials{}, err
	}
	token := pat.TokenPrefix + secret
	now := service.now().UTC()
	session := model.AuthSession{
		UserID:       userID,
		TokenHash:    Hash(token),
		Kind:         KindPAT,
		Scopes:       pq.StringArray(scopes),
		Name:         name,
		TokenPrefix:  token[:len(pat.TokenPrefix)+6],
		UserAgent:    truncate(strings.TrimSpace(input.Metadata.UserAgent), 512),
		IPAddress:    truncate(strings.TrimSpace(input.Metadata.IPAddress), 45),
		IPPrefix:     truncate(strings.TrimSpace(input.Metadata.IPPrefix), 64),
		LastActiveAt: neverUsed,
		ExpiresAt:    now.Add(input.TTL),
	}
	err = service.db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		// Lock the user row so concurrent creates cannot exceed the cap.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("uuid", "auth_version").
			Where("uuid = ? AND is_active = ?", userID, true).
			First(&user).Error; err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.AuthSession{}).
			Where("user_id = ? AND kind = ? AND auth_version = ? AND revoked_at IS NULL AND expires_at > ?", userID, KindPAT, user.AuthVersion, now).
			Count(&active).Error; err != nil {
			return err
		}
		if active >= pat.MaxActiveTokens {
			return ErrTooManyPATs
		}
		session.AuthVersion = user.AuthVersion
		return tx.Create(&session).Error
	})
	if err != nil {
		return PATCredentials{}, err
	}
	return PATCredentials{Token: token, Item: patItem(session)}, nil
}

// ListPATs returns the user's usable personal access tokens.
func (service *Service) ListPATs(userID uuid.UUID) ([]PATItem, error) {
	var user model.User
	if err := service.db.Select("auth_version").First(&user, "uuid = ?", userID).Error; err != nil {
		return nil, err
	}
	var sessions []model.AuthSession
	if err := service.db.
		Where("user_id = ? AND kind = ? AND auth_version = ? AND revoked_at IS NULL AND expires_at > ?", userID, KindPAT, user.AuthVersion, service.now().UTC()).
		Order("created_at DESC").Order("id DESC").
		Find(&sessions).Error; err != nil {
		return nil, err
	}
	items := make([]PATItem, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, patItem(session))
	}
	return items, nil
}

// RevokeUserPAT revokes one of the user's personal access tokens and returns
// the revoked row.
func (service *Service) RevokeUserPAT(userID, tokenID uuid.UUID) (PATItem, error) {
	now := service.now().UTC()
	var session model.AuthSession
	err := service.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND kind = ? AND revoked_at IS NULL", tokenID, userID, KindPAT).
			First(&session).Error; err != nil {
			return ErrInvalid
		}
		return tx.Model(&model.AuthSession{}).Where("id = ?", session.ID).Update("revoked_at", &now).Error
	})
	if err != nil {
		return PATItem{}, err
	}
	return patItem(session), nil
}

func patItem(session model.AuthSession) PATItem {
	item := PATItem{
		ID:          session.ID,
		Name:        session.Name,
		TokenPrefix: session.TokenPrefix,
		Scopes:      append([]string{}, session.Scopes...),
		CreatedAt:   session.CreatedAt,
		ExpiresAt:   session.ExpiresAt,
	}
	if session.LastActiveAt.After(neverUsed) {
		lastUsed := session.LastActiveAt
		item.LastUsedAt = &lastUsed
	}
	return item
}
