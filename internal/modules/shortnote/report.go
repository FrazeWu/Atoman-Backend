package shortnote

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var shortNoteReportReasons = map[string]struct{}{
	"spam":           {},
	"harassment":     {},
	"copyright":      {},
	"misinformation": {},
	"other":          {},
}

type shortNoteReportInput struct {
	Reason string `json:"reason" binding:"required"`
	Note   string `json:"note"`
}

// report godoc
// @Summary 举报短笺
// @Tags shortnote
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param id path string true "短笺 UUID"
// @Param input body shortNoteReportInput true "举报信息"
// @Success 201 {object} model.ShortNoteReport
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Failure 429 {object} handlers.ErrorResponse
// @Router /api/v1/short-notes/{id}/reports [post]
func (h *Handler) report(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok || user.ID == uuid.Nil {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.reportLimiter != nil {
		if allowed, retryAfter := h.reportLimiter.Allow("shortnote:report:"+user.ID.String(), 20, time.Hour); !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			httpx.Error(c, apperr.New(http.StatusTooManyRequests, "shortnote.report_rate_limited", "举报过于频繁，请稍后再试", nil))
			return
		}
	}
	id := noteID(c)
	if id == uuid.Nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "invalid short note id"))
		return
	}
	var input shortNoteReportInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "reason is required"))
		return
	}
	report, err := h.service.Report(user, id, input.Reason, input.Note)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, report)
}

func (s *Service) Report(user authctx.CurrentUser, shortNoteID uuid.UUID, rawReason, rawNote string) (model.ShortNoteReport, error) {
	if user.ID == uuid.Nil {
		return model.ShortNoteReport{}, apperr.Unauthorized("Login required")
	}
	reason := strings.ToLower(strings.TrimSpace(rawReason))
	if _, valid := shortNoteReportReasons[reason]; !valid {
		return model.ShortNoteReport{}, apperr.BadRequest("shortnote.invalid_report_reason", "unsupported report reason")
	}
	var note model.ShortNote
	if err := s.db.Where("id = ?", shortNoteID).First(&note).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return model.ShortNoteReport{}, apperr.NotFound("shortnote.not_found", "short note not found")
		}
		return model.ShortNoteReport{}, err
	}
	if note.UserID == user.ID {
		return model.ShortNoteReport{}, apperr.BadRequest("shortnote.report_own_note", "cannot report your own short note")
	}
	var existing model.ShortNoteReport
	if err := s.db.Where("short_note_id = ? AND reporter_id = ?", shortNoteID, user.ID).First(&existing).Error; err == nil {
		return model.ShortNoteReport{}, apperr.Conflict("shortnote.report_exists", "you already reported this short note")
	} else if err != gorm.ErrRecordNotFound {
		return model.ShortNoteReport{}, err
	}
	report := model.ShortNoteReport{
		ShortNoteID: shortNoteID,
		ReporterID:  user.ID,
		Reason:      reason,
		Note:        strings.TrimSpace(rawNote),
		Status:      "pending",
	}
	if err := s.db.Create(&report).Error; err != nil {
		return model.ShortNoteReport{}, err
	}
	return report, nil
}
