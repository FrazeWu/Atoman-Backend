package feed

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/service"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	savedPageMaxURLLength  = 2048
	savedPageMaxTitleRunes = 300
	savedPageDailyLimit    = 200
	savedPageSourceTitle   = "已保存网页"
)

// SavedPageInput 是保存网页的请求体。
type SavedPageInput struct {
	URL   string `json:"url" example:"https://example.com/article"`
	Title string `json:"title" example:"文章标题"`
}

// SavedPageResponse 是保存网页的结果。Created 为 false 表示该网页之前已保存过。
type SavedPageResponse struct {
	FeedItemID     uuid.UUID `json:"feed_item_id"`
	Title          string    `json:"title"`
	Link           string    `json:"link"`
	FullTextStatus string    `json:"full_text_status"`
	Created        bool      `json:"created"`
}

var errSavedPageInvalidURL = apperr.BadRequest("feed.saved_page_invalid_url", "请输入以 http 或 https 开头的网页地址")

// savedPageURL 校验并清理网页地址，返回保存用的链接和去重用的规范地址。
func savedPageURL(raw string) (link string, identity string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > savedPageMaxURLLength {
		return "", "", errSavedPageInvalidURL
	}
	parsed, parseErr := url.Parse(raw)
	if parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", "", errSavedPageInvalidURL
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment = ""
	parsed.RawFragment = ""
	query := parsed.Query()
	changed := false
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "utm_") {
			query.Del(key)
			changed = true
		}
	}
	if changed {
		parsed.RawQuery = query.Encode()
	}
	link = parsed.String()
	// 与抓取层同一套 SSRF 检查：拒绝内网、回环与保留地址。
	if service.ValidateFullTextTargetURL(link) != nil {
		return "", "", apperr.BadRequest("feed.saved_page_blocked_url", "这个网页地址无法保存")
	}
	return link, service.NormalizeFeedSourceURL(link), nil
}

func savedPageTitle(title string, link string) string {
	title = strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(title) > savedPageMaxTitleRunes {
		title = string([]rune(title)[:savedPageMaxTitleRunes])
	}
	if title != "" {
		return title
	}
	if parsed, err := url.Parse(link); err == nil {
		return parsed.Hostname()
	}
	return link
}

func savedPageSourceHash(userID uuid.UUID) string {
	sum := sha256.Sum256([]byte(model.SourceTypeSavedPage + ":" + userID.String()))
	return hex.EncodeToString(sum[:])
}

func savedPageGUID(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return "saved:" + hex.EncodeToString(sum[:])
}

// findOrCreateSavedPageSource 每个用户一个私有来源；SourceID 记录所有者，访问权只看它，不看订阅。
func findOrCreateSavedPageSource(tx *gorm.DB, userID uuid.UUID) (model.FeedSource, error) {
	hash := savedPageSourceHash(userID)
	var source model.FeedSource
	err := tx.Where("hash = ?", hash).First(&source).Error
	if err == nil {
		if source.SourceType != model.SourceTypeSavedPage || source.SourceID == nil || *source.SourceID != userID {
			return source, errors.New("saved page source hash collision")
		}
		return source, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return source, err
	}
	owner := userID
	source = model.FeedSource{
		SourceType:      model.SourceTypeSavedPage,
		SourceID:        &owner,
		Provider:        model.SourceTypeSavedPage,
		Hash:            hash,
		Title:           savedPageSourceTitle,
		FullTextEnabled: service.DefaultFullTextEnabled(model.SourceTypeSavedPage),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&source).Error; err != nil {
		return source, err
	}
	// 并发创建时 DoNothing 不会回填 ID，用新变量重新读取。
	var stored model.FeedSource
	if err := tx.Where("hash = ? AND source_type = ? AND source_id = ?", hash, model.SourceTypeSavedPage, userID).First(&stored).Error; err != nil {
		return stored, err
	}
	return stored, nil
}

// SavePage 把任意网页保存为当前用户私有来源下的条目，异步抓取正文，并加入稍后阅读。
// 同一规范地址重复保存返回原条目，不会重复创建，也不会把它移出稍后阅读。
func (s *Service) SavePage(user authctx.CurrentUser, input SavedPageInput) (SavedPageResponse, error) {
	if user.ID == uuid.Nil {
		return SavedPageResponse{}, apperr.Unauthorized("Login required")
	}
	link, identity, err := savedPageURL(input.URL)
	if err != nil {
		return SavedPageResponse{}, err
	}
	title := savedPageTitle(input.Title, link)
	now := time.Now().UTC()

	var item model.FeedItem
	created := false
	err = s.db.Transaction(func(tx *gorm.DB) error {
		source, err := findOrCreateSavedPageSource(tx, user.ID)
		if err != nil {
			return err
		}
		item = model.FeedItem{
			FeedSourceID:       source.ID,
			GUID:               savedPageGUID(identity),
			Title:              title,
			Link:               link,
			PublishedAt:        now,
			FetchedAt:          now,
			ReaderSource:       service.ReaderSourceSummary,
			ReaderQualityFlags: service.ReaderQualityFlagsJSON(nil),
			FullTextStatus:     service.FullTextStatusDisabled,
		}
		if service.IsFeedItemEligibleForFullText(source, item) {
			item.FullTextStatus = service.FullTextStatusPending
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&item)
		if result.Error != nil {
			return result.Error
		}
		created = result.RowsAffected > 0
		if !created {
			// item 已带上新生成的 ID，用新变量读取，避免主键条件把已有条目排除。
			var existing model.FeedItem
			if err := tx.Where("feed_source_id = ? AND guid = ?", source.ID, item.GUID).First(&existing).Error; err != nil {
				return err
			}
			item = existing
			if strings.TrimSpace(input.Title) != "" && item.Title != title {
				if err := tx.Model(&model.FeedItem{}).Where("id = ?", item.ID).Update("title", title).Error; err != nil {
					return err
				}
				item.Title = title
			}
		}
		return nil
	})
	if err != nil {
		return SavedPageResponse{}, err
	}
	if err := s.AddToReadingList(user, "feed_item", item.ID); err != nil {
		return SavedPageResponse{}, err
	}
	if created && item.FullTextStatus == service.FullTextStatusPending {
		service.RequestFullTextWorkerRun()
	}
	return SavedPageResponse{FeedItemID: item.ID, Title: item.Title, Link: item.Link, FullTextStatus: item.FullTextStatus, Created: created}, nil
}

func savedPageLimitError() *apperr.AppError {
	return apperr.New(http.StatusTooManyRequests, "feed.saved_page_limit", "今天保存的网页太多了，明天再试", nil)
}
