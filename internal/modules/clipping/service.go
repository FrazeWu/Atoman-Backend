// Package clipping 提供网页划线摘录：用户从已保存网页、订阅文章或任意网页里摘下的原文与笔记，只对本人可见。
package clipping

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/feed"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	MaxQuoteRunes   = 2000
	MaxNoteRunes    = 2000
	MaxContextRunes = 40
	maxTitleRunes   = 300
	maxURLLength    = 2048
	DailyLimit      = 500
)

var allowedColors = map[string]bool{"": true, "yellow": true, "green": true, "blue": true, "pink": true}

// CreateInput 是新建摘录的请求体。feed_item_id 与 url 至少填一个；填了 feed_item_id 时网页地址和标题取自该条目。
type CreateInput struct {
	FeedItemID *uuid.UUID `json:"feed_item_id"`
	URL        string     `json:"url" example:"https://example.com/article"`
	Title      string     `json:"title"`
	Quote      string     `json:"quote" example:"划线的原文"`
	Prefix     string     `json:"prefix"`
	Suffix     string     `json:"suffix"`
	Note       string     `json:"note"`
	Color      string     `json:"color" enums:",yellow,green,blue,pink"`
}

// ListQuery 是摘录列表的筛选条件。
type ListQuery struct {
	FeedItemID *uuid.UUID
	Page       int
	PageSize   int
}

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func errNotFound() *apperr.AppError {
	return apperr.NotFound("clipping.not_found", "找不到这条摘录")
}

func errItemNotFound() *apperr.AppError {
	return apperr.NotFound("clipping.item_not_found", "找不到这篇文章")
}

func cleanText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > limit {
		value = string([]rune(value)[:limit])
	}
	return value
}

// contextRunes 保留上下文里靠近划线的一端：前文取末尾，后文取开头。
func contextRunes(value string, keepTail bool) string {
	runes := []rune(value)
	if len(runes) <= MaxContextRunes {
		return value
	}
	if keepTail {
		return string(runes[len(runes)-MaxContextRunes:])
	}
	return string(runes[:MaxContextRunes])
}

func cleanPageURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > maxURLLength || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", apperr.BadRequest("clipping.invalid_url", "请输入以 http 或 https 开头的网页地址")
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String(), nil
}

func (s *Service) Create(user authctx.CurrentUser, input CreateInput) (model.WebClipping, error) {
	if user.ID == uuid.Nil {
		return model.WebClipping{}, apperr.Unauthorized("Login required")
	}
	quote := strings.TrimSpace(input.Quote)
	if quote == "" {
		return model.WebClipping{}, apperr.BadRequest("clipping.quote_required", "请先选中要摘录的文字")
	}
	if utf8.RuneCountInString(quote) > MaxQuoteRunes {
		return model.WebClipping{}, apperr.BadRequest("clipping.quote_too_long", "摘录最多 2000 字")
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.Note)) > MaxNoteRunes {
		return model.WebClipping{}, apperr.BadRequest("clipping.note_too_long", "笔记最多 2000 字")
	}
	color := strings.TrimSpace(input.Color)
	if !allowedColors[color] {
		return model.WebClipping{}, apperr.BadRequest("clipping.invalid_color", "颜色只能是黄、绿、蓝、粉")
	}
	pageURL, err := cleanPageURL(input.URL)
	if err != nil {
		return model.WebClipping{}, err
	}
	title := cleanText(input.Title, maxTitleRunes)

	var feedItemID *uuid.UUID
	if input.FeedItemID != nil && *input.FeedItemID != uuid.Nil {
		readable, err := feed.FeedItemReadable(s.db, *input.FeedItemID, user.ID)
		if err != nil {
			return model.WebClipping{}, err
		}
		if !readable {
			return model.WebClipping{}, errItemNotFound()
		}
		var item model.FeedItem
		if err := s.db.Select("id", "link", "title").First(&item, "id = ?", *input.FeedItemID).Error; err != nil {
			return model.WebClipping{}, err
		}
		id := item.ID
		feedItemID = &id
		if pageURL == "" {
			pageURL = item.Link
		}
		if title == "" {
			title = cleanText(item.Title, maxTitleRunes)
		}
	}
	if feedItemID == nil && pageURL == "" {
		return model.WebClipping{}, apperr.BadRequest("clipping.target_required", "请提供文章或网页地址")
	}

	clip := model.WebClipping{
		UserID:     user.ID,
		FeedItemID: feedItemID,
		PageURL:    pageURL,
		PageTitle:  title,
		Quote:      quote,
		Prefix:     contextRunes(input.Prefix, true),
		Suffix:     contextRunes(input.Suffix, false),
		Note:       strings.TrimSpace(input.Note),
		Color:      color,
		Version:    1,
	}
	if err := s.db.Create(&clip).Error; err != nil {
		return model.WebClipping{}, err
	}
	return clip, nil
}

// List 只返回当前用户自己的摘录，按创建时间倒序。
func (s *Service) List(user authctx.CurrentUser, query ListQuery) ([]model.WebClipping, int64, error) {
	if user.ID == uuid.Nil {
		return nil, 0, apperr.Unauthorized("Login required")
	}
	db := s.db.Model(&model.WebClipping{}).Where("user_id = ?", user.ID)
	if query.FeedItemID != nil {
		db = db.Where("feed_item_id = ?", *query.FeedItemID)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	clips := []model.WebClipping{}
	err := db.Order("created_at DESC, id DESC").
		Offset((query.Page - 1) * query.PageSize).
		Limit(query.PageSize).
		Find(&clips).Error
	return clips, total, err
}

// Delete 软删除当前用户的摘录；别人的摘录按不存在处理。
func (s *Service) Delete(user authctx.CurrentUser, id uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	result := s.db.Where("id = ? AND user_id = ?", id, user.ID).Delete(&model.WebClipping{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errNotFound()
	}
	return nil
}
