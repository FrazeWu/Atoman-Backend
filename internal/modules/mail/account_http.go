package mail

import (
	"net/http"
	"os"
	"strconv"
	"strings"

	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AccountHandler struct {
	service   *AccountService
	read      *MailReadService
	outbox    *MailOutboxService
	workspace *MailWorkspaceService
	external  *MailExternalService
	provision *MailProvisionService
	aliases   *MailAliasService
	devMode   bool
	devStore  *devMailWorkspace
}

// RegisterAccountRoutes adds site-session-authenticated invitation and
// reservation endpoints. No endpoint provisions a real Stalwart mailbox.
func RegisterAccountRoutes(group *gin.RouterGroup, db *gorm.DB) {
	enabled := strings.TrimSpace(os.Getenv("ATOMAN_MAIL_INVITES_ENABLED")) == "1"
	var read *MailReadService
	if os.Getenv("ATOMAN_MAIL_READ_ENABLED") == "1" {
		client, clientErr := NewStalwartJMAPClient(os.Getenv("ATOMAN_MAIL_STALWART_URL"), nil)
		vault, vaultErr := NewMailCredentialVault(os.Getenv("ATOMAN_MAIL_JMAP_ENCRYPTION_KEY_B64"))
		if clientErr == nil && vaultErr == nil {
			read = NewMailReadService(db, client, vault, true)
		}
	}
	// All sending infrastructure gates are OFF by default. Invalid or
	// incomplete runtime configuration is not silently treated as readiness.
	outbox, _ := NewConfiguredMailOutbox(db)
	provision, _ := NewConfiguredMailProvision(db)
	devMode := strings.EqualFold(strings.TrimSpace(os.Getenv("ENV")), "development") &&
		strings.TrimSpace(os.Getenv("ATOMAN_MAIL_STALWART_URL")) == ""
	registerAccountRoutesWithDevMode(group, NewAccountService(db, enabled), read, outbox, provision, devMode)
}

func RegisterAccountRoutesWithService(group *gin.RouterGroup, service *AccountService) {
	RegisterAccountRoutesWithServices(group, service, nil)
}

func RegisterAccountRoutesWithServices(group *gin.RouterGroup, service *AccountService, read *MailReadService) {
	RegisterAccountRoutesWithOutbox(group, service, read, nil)
}

// RegisterAccountRoutesWithOutbox is the integration point for a future
// operator-authorized sender; production currently deliberately passes nil.
func RegisterAccountRoutesWithOutbox(group *gin.RouterGroup, service *AccountService, read *MailReadService, outbox *MailOutboxService) {
	registerAccountRoutes(group, service, read, outbox, nil)
}

func registerAccountRoutes(group *gin.RouterGroup, service *AccountService, read *MailReadService, outbox *MailOutboxService, provision *MailProvisionService) {
	registerAccountRoutesWithDevMode(group, service, read, outbox, provision, false)
}

func registerAccountRoutesWithDevMode(group *gin.RouterGroup, service *AccountService, read *MailReadService, outbox *MailOutboxService, provision *MailProvisionService, devMode bool) {
	var devStore *devMailWorkspace
	if devMode && read == nil && service != nil && service.db != nil {
		devStore = newDevMailWorkspace(service.db)
	}
	h := &AccountHandler{
		service:   service,
		read:      read,
		outbox:    outbox,
		workspace: NewMailWorkspaceService(read, outbox),
		provision: provision,
		devMode:   devMode,
		devStore:  devStore,
	}
	if service != nil {
		h.aliases, _ = NewConfiguredMailAliases(service.db)
	}
	if os.Getenv("ATOMAN_MAIL_EXTERNAL_IMAP_ENABLED") == "1" {
		h.external = NewMailExternalService(h.workspace, nil)
	}
	group.Use(middleware.AuthMiddleware())
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	h.registerWorkspace(group)
	group.GET("/me", h.me)
	group.GET("/folders", h.folders)
	group.GET("/messages", h.messages)
	group.GET("/message", h.messageDetail)
	group.POST("/messages/read", h.markSeen)
	group.POST("/activate", h.activate)
	group.GET("/admin/accounts", h.listAdminAccounts)
	group.POST("/admin/accounts/:id/approve", h.approveAdminAccount)
	group.POST("/admin/accounts/:id/reject", h.rejectAdminAccount)
	group.POST("/admin/accounts/:id/suspend", h.suspendAdminAccount)
	group.POST("/admin/accounts/:id/restore", h.restoreAdminAccount)
	group.GET("/admin/invites", h.listAdminInvites)
	group.POST("/admin/invites", h.issueInvite)
	group.POST("/admin/invites/:id/revoke", h.revokeAdminInvite)
	group.POST("/admin/reserve-self", h.reserveSelf)
	group.GET("/senders", h.mailSenders)
	group.POST("/outbox", h.queueMail)
	group.GET("/outbox/:id", h.outboxStatus)
	group.POST("/outbox/:id/cancel", h.cancelMail)
}

// me godoc
// @Summary Current Atoman mail reservation (not mail service readiness)
// @Tags mail
// @Produce json
// @Success 200 {object} AccountInfo
// @Failure 401 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/me [get]
func (h *AccountHandler) me(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	info, err := h.service.Me(user)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, info)
}

// activate godoc
// @Summary Redeem invitation using a custom mail address (reservation only)
// @Tags mail
// @Accept json
// @Produce json
// @Param input body ReserveInput true "Single-use invite and chosen mailbox local part"
// @Success 201 {object} AccountInfo
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/activate [post]
func (h *AccountHandler) activate(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input ReserveInput
	if !httpx.BindRequiredJSON(c, &input) {
		return
	}
	info, err := h.service.RedeemInviteWithLocalPart(user, input.Token, input.LocalPart)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if h.provision != nil {
		info, err = h.provision.ProvisionSelf(c.Request.Context(), user)
		if err != nil {
			httpx.Error(c, err)
			return
		}
	}
	httpx.OK(c, http.StatusCreated, info)
}

// issueInvite godoc
// @Summary Admin issues a single-use mail invite; target chooses their address
// @Tags mail
// @Accept json
// @Produce json
// @Param input body IssueInviteInput true "Target Atoman user; optional preselected mail local part"
// @Success 201 {object} IssuedInvite
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/admin/invites [post]
func (h *AccountHandler) issueInvite(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input IssueInviteInput
	if !httpx.BindRequiredJSON(c, &input) {
		return
	}
	issued, err := h.service.IssueInvite(user, input)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, issued)
}

// folders godoc
// @Summary List own Stalwart mail folders (requires active mailbox and encrypted user key)
// @Tags mail
// @Produce json
// @Success 200 {array} MailboxInfo
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/folders [get]
func (h *AccountHandler) folders(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.read == nil {
		if h.devStore != nil {
			h.devFolders(c)
			return
		}
		httpx.Error(c, apperr.New(503, "mail.read_not_ready", "Mail reading is not enabled", nil))
		return
	}
	folders, err := h.read.Folders(c.Request.Context(), user)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, folders)
}

// messages godoc
// @Summary List own mail messages in an accessible folder
// @Tags mail
// @Produce json
// @Param mailbox_id query string true "Mailbox ID from /mail/folders"
// @Param limit query int false "Page size (1-100)"
// @Success 200 {array} EmailSummary
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/messages [get]
func (h *AccountHandler) messages(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.read == nil {
		if h.devStore != nil {
			h.devMessages(c)
			return
		}
		httpx.Error(c, apperr.New(503, "mail.read_not_ready", "Mail reading is not enabled", nil))
		return
	}
	limit := 25
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			httpx.Error(c, apperr.BadRequest("mail.invalid_query", "Mail limit must be between 1 and 100"))
			return
		}
		limit = parsed
	}
	messages, err := h.read.Messages(c.Request.Context(), user, c.Query("mailbox_id"), limit)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, messages)
}

// reserveSelf godoc
// @Summary Administrator reserves their own chosen mailbox address without an invitation
// @Description Only reserves the address. Does not create or activate a Stalwart mailbox.
// @Tags mail
// @Accept json
// @Produce json
// @Param input body ReserveSelfInput true "Chosen mailbox local part"
// @Success 201 {object} AccountInfo
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/admin/reserve-self [post]
func (h *AccountHandler) reserveSelf(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input ReserveSelfInput
	if !httpx.BindRequiredJSON(c, &input) {
		return
	}
	result, err := h.service.ReserveSelf(user, input.LocalPart)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if h.provision != nil {
		result, err = h.provision.ProvisionSelf(c.Request.Context(), user)
		if err != nil {
			httpx.Error(c, err)
			return
		}
	}
	httpx.OK(c, http.StatusCreated, result)
}

// messageDetail godoc
// @Summary Read a bounded plain-text message in the current user's mailbox
// @Tags mail
// @Produce json
// @Param mailbox_id query string true "Selected mailbox ID"
// @Param message_id query string true "Selected JMAP message ID"
// @Success 200 {object} EmailDetail
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/message [get]
func (h *AccountHandler) messageDetail(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.read == nil {
		if h.devStore != nil {
			h.devMessageDetail(c)
			return
		}
		httpx.Error(c, apperr.New(503, "mail.read_not_ready", "Mail reading is not enabled", nil))
		return
	}
	detail, err := h.read.Detail(c.Request.Context(), user, c.Query("mailbox_id"), messageQueryID(c))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, detail)
}

type MarkSeenInput struct {
	MailboxID string `json:"mailbox_id" binding:"required"`
	MessageID string `json:"message_id" binding:"required"`
}

// markSeen godoc
// @Summary Mark a message read only when the client explicitly displays it
// @Tags mail
// @Accept json
// @Produce json
// @Param input body MarkSeenInput true "Scoped mail identifiers"
// @Success 200 {object} map[string]bool
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/messages/read [post]
func (h *AccountHandler) markSeen(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.read == nil && h.devStore == nil {
		httpx.Error(c, apperr.New(503, "mail.read_not_ready", "Mail reading is not enabled", nil))
		return
	}
	var input MarkSeenInput
	if !httpx.BindRequiredJSON(c, &input) {
		return
	}
	if h.read == nil && h.devStore != nil {
		h.devMarkSeen(c, input.MessageID)
		return
	}
	if err := h.read.MarkSeen(c.Request.Context(), user, input.MailboxID, input.MessageID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"read": true})
}

// queueMail godoc
// @Summary Queue a plaintext email with a server-persistent 5-second undo window
// @Description Disabled until mail delivery, R2, backup recovery and sender transport gates are operator-verified
// @Tags mail
// @Accept json
// @Produce json
// @Param input body ComposeMailInput true "Plaintext message and idempotency request UUID"
// @Success 202 {object} MailOutboxInfo
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/outbox [post]
func (h *AccountHandler) queueMail(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.outbox == nil && h.devStore == nil {
		httpx.Error(c, apperr.New(503, "mail.send_not_ready", "Mail sending is not available", nil))
		return
	}
	var input ComposeMailInput
	if !mailJSON(c, &input) {
		return
	}
	if h.outbox == nil && h.devStore != nil {
		h.devQueueMail(c, input)
		return
	}
	result, err := h.outbox.Queue(c.Request.Context(), user, input)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, result)
}

// outboxStatus godoc
// @Summary Read only current user's pending/sent status
// @Tags mail
// @Produce json
// @Param id path string true "Pending message UUID"
// @Success 200 {object} MailOutboxInfo
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/outbox/{id} [get]
func (h *AccountHandler) outboxStatus(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.outbox == nil {
		httpx.Error(c, apperr.New(503, "mail.send_not_ready", "Mail sending is not available", nil))
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("mail.invalid_outbox", "Invalid pending mail identifier"))
		return
	}
	result, err := h.outbox.Status(c.Request.Context(), user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, result)
}

// cancelMail godoc
// @Summary Undo a queued email before the 5-second delivery deadline
// @Tags mail
// @Produce json
// @Param id path string true "Pending message UUID"
// @Success 200 {object} MailOutboxInfo
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/mail/outbox/{id}/cancel [post]
func (h *AccountHandler) cancelMail(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.outbox == nil {
		httpx.Error(c, apperr.New(503, "mail.send_not_ready", "Mail sending is not available", nil))
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("mail.invalid_outbox", "Invalid pending mail identifier"))
		return
	}
	result, err := h.outbox.Cancel(c.Request.Context(), user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, result)
}
