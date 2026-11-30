package papers

import (
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"io"
	"log"
	"net/http"
	"strings"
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
	httpx.OK(c, http.StatusOK, map[string]any{"enabled": paperAIEnabled(), "base_urls": paperAIBases(), "max_source_bytes": paperAISourceLimit, "max_context_bytes": paperAIContextLimit, "max_extra_files": paperAIExtraLimit, "max_history_turns": paperAIHistoryTurns, "max_history_bytes": paperAIHistoryBytes, "project_edits": true, "activity": true, "agent": paperAIIdentity(), "historical_changes": true, "custom_base_urls": paperAICustomBasesEnabled(), "model_discovery": true, "connection_test": true, "responses_api": true, "automatic_protocol": true, "reasoning_effort": true})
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
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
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
