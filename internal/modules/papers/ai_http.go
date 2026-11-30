package papers

import (
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// @Summary Check whether owner-initiated AI suggestions are available
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/capability [get]
func (h *handler) aiCapability(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	if err := h.service.checkAIOwner(c.Request.Context(), user, pid); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, map[string]any{"enabled": paperAIEnabled(), "base_urls": paperAIBases(), "max_source_bytes": paperAISourceLimit, "max_context_bytes": paperAIContextLimit, "max_analysis_source_bytes": paperAILargeSourceLimit, "max_analysis_context_bytes": paperAILargeContextLimit, "max_analysis_extra_file_bytes": paperAILargeExtraFileLimit, "max_extra_files": paperAIExtraLimit, "max_history_turns": paperAIHistoryTurns, "max_history_bytes": paperAIHistoryBytes, "project_edits": true, "activity": true, "agent": paperAIIdentity(), "historical_changes": true, "custom_base_urls": paperAICustomBasesEnabled(), "model_discovery": true, "connection_test": true, "responses_api": true, "automatic_protocol": true, "reasoning_effort": true, "streaming_chat": true})
}

// @Summary Request a read-only AI suggestion; no automatic manuscript mutation
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Param input body paperAIInput true "Explicit user-supplied credentials and approved source"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/suggestions [post]
func (h *handler) aiSuggestion(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, paperAIRequestLimit)
	var in paperAIInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		httpx.Error(c, paperAIInvalid())
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		httpx.Error(c, paperAIInvalid())
		return
	}
	if c.GetHeader("Accept") == "text/event-stream" && in.Task == "explain" {
		h.streamAISuggestion(c, in, func(ctx context.Context) (paperAISuggestion, error) { return h.service.suggestAI(ctx, user, pid, in) })
		return
	}
	out, err := h.service.suggestAI(c.Request.Context(), user, pid, in)
	if err != nil {
		paperAIHTTPError(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, out)
}

// @Summary List recent server-recorded AI activity (metadata only, owner private)
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/activity [get]
func (h *handler) aiActivity(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	events, err := h.service.listPaperAIActivity(user, pid)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, events)
}

// @Summary Read immutable versions bound to an approved AI change
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Param eventId path string true "Applied or rolled-back AI event UUID"
// @Param fileId path string true "File UUID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/activity/{eventId}/changes/{fileId} [get]
func (h *handler) aiHistoricalChange(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	event, ok := httpx.UUIDParam(c, "eventId")
	if !ok {
		return
	}
	fid, ok := httpx.UUIDParam(c, "fileId")
	if !ok {
		return
	}
	out, err := h.service.paperAIHistoricalChange(c.Request.Context(), user, pid, event, fid)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, out)
}

// @Summary Discover models available for an explicitly supplied API endpoint and key
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Param input body paperAIModelsInput true "Explicit model discovery credentials; no source"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/models [post]
func (h *handler) aiModels(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	var in paperAIModelsInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		httpx.Error(c, paperAIInvalid())
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		httpx.Error(c, paperAIInvalid())
		return
	}
	out, err := h.service.discoverAIModels(c.Request.Context(), user, pid, in)
	if err != nil {
		paperAIHTTPError(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, out)
}

// @Summary Test the selected chat model with a fixed, potentially billable prompt; no project content
// @Tags papers
// @Security BearerAuth
// @Param id path string true "Project UUID"
// @Param input body paperAIConnectionInput true "Explicit connection test credentials and consent"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/papers/projects/{id}/ai/connection-test [post]
func (h *handler) aiConnectionTest(c *gin.Context) {
	user, ok := current(c)
	if !ok {
		return
	}
	pid, ok := projectID(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	var in paperAIConnectionInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		httpx.Error(c, paperAIInvalid())
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		httpx.Error(c, paperAIInvalid())
		return
	}
	out, err := h.service.testAIConnection(c.Request.Context(), user, pid, in)
	if err != nil {
		paperAIHTTPError(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, out)
}

// Provider errors are application dependency failures, not reverse-proxy
// failures. Use a structured 424 so edge gateways do not replace our JSON
// with a generic Bad Gateway page. Log only fixed categories and status.
func paperAIHTTPError(c *gin.Context, err error) {
	app := apperr.FromError(err)
	if app != nil && app.HTTPStatus == http.StatusBadGateway && strings.HasPrefix(app.Code, "papers.ai_") {
		details := map[string]any{}
		status, _ := app.Details["upstream_status"].(int)
		if status >= 100 && status <= 599 {
			details["upstream_status"] = status
		}
		protocol, _ := app.Details["wire_protocol"].(string)
		switch protocol {
		case wireChat, wireChatAlt, wireResponses, wireCodex:
		default:
			protocol = "unknown"
		}
		reason, _ := app.Details["provider_reason"].(string)
		switch reason {
		case "model_unavailable", "quota", "endpoint", "stream", "input", "instructions", "token_limit", "store", "parameter", "reasoning":
			details["provider_reason"] = reason
		default:
			reason = "unknown"
		}
		log.Printf("papers.ai failure code=%s upstream_status=%d protocol=%s reason=%s", app.Code, status, protocol, reason)
		httpx.Error(c, apperr.New(http.StatusFailedDependency, app.Code, "AI provider request failed", details))
		return
	}
	httpx.Error(c, err)
}

// Only start the stream after all normal owner/consent/revision checks have
// passed and an upstream assistant delta is available. Errors before that
// retain the ordinary JSON error envelope and HTTP status.
func (h *handler) streamAISuggestion(c *gin.Context, in paperAIInput, call func(context.Context) (paperAISuggestion, error)) {
	if !paperAIValidKey(in.APIKey) {
		httpx.Error(c, paperAIInvalid())
		return
	}
	started := false
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	// Extend the deadline only for this bounded request (existing 45/90s
	// upstream deadline plus a small budget for final ownership checks).
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Now().Add(110 * time.Second))
	defer controller.SetWriteDeadline(time.Time{})
	send := func(event any) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if !started {
			c.Header("Content-Type", "text/event-stream; charset=utf-8")
			c.Header("Cache-Control", "private, no-store, no-transform")
			c.Header("X-Accel-Buffering", "no")
			c.Status(http.StatusOK)
			started = true
		}
		if _, err = fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
			cancel()
			return err
		}
		if err = controller.Flush(); err != nil {
			cancel()
			return err
		}
		return nil
	}
	sink := &paperAIStreamSink{key: in.APIKey, send: func(delta string) error { return send(map[string]any{"type": "delta", "text": delta}) }}
	out, err := call(context.WithValue(ctx, paperAIStreamKey{}, sink))
	if err == nil {
		_ = send(map[string]any{"type": "completed", "result": out})
		return
	}
	if !started {
		paperAIHTTPError(c, err)
		return
	}
	app := apperr.FromError(err)
	details := map[string]any{}
	if status, ok := app.Details["upstream_status"].(int); ok && status >= 100 && status <= 599 {
		details["upstream_status"] = status
	}
	if reason, ok := app.Details["provider_reason"].(string); ok {
		switch reason {
		case "model_unavailable", "quota", "endpoint", "stream", "input", "instructions", "token_limit", "store", "parameter", "reasoning":
			details["provider_reason"] = reason
		}
	}
	code := app.Code
	if !strings.HasPrefix(code, "papers.") && !strings.HasPrefix(code, "auth.") {
		code = "system.internal_error"
	}
	status := app.HTTPStatus
	if status == 502 {
		status = 424
	}
	_ = send(map[string]any{"type": "error", "status": status, "code": code, "details": details})
}
