package papers

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"time"

	"atoman/internal/platform/apperr"
)

const (
	wireChat      = "chat"
	wireChatAlt   = "chat_alt"
	wireResponses = "responses"
	wireCodex     = "codex_sse"
)

func paperAIWireTokenField(base, model, mode string) string {
	field := paperAIChatTokenField(base, model)
	if mode != wireChatAlt {
		return field
	}
	if field == "max_completion_tokens" {
		return "max_tokens"
	}
	return "max_completion_tokens"
}

type paperAIWireCacheEntry struct {
	mode  string
	until time.Time
}

var paperAIWireCache = struct {
	sync.Mutex
	entries map[[32]byte]paperAIWireCacheEntry
}{entries: make(map[[32]byte]paperAIWireCacheEntry)}

// A credential-scoped, bounded in-memory hint. No raw key, manuscript, or
// provider response is stored. Failed or ambiguous calls never establish it.
func paperAIWireCacheKey(base, model, key string) [32]byte {
	return sha256.Sum256([]byte(base + "\x00" + model + "\x00" + key))
}
func paperAIGetWire(id [32]byte) string {
	paperAIWireCache.Lock()
	defer paperAIWireCache.Unlock()
	e, ok := paperAIWireCache.entries[id]
	if !ok {
		return ""
	}
	if time.Now().After(e.until) {
		delete(paperAIWireCache.entries, id)
		return ""
	}
	return e.mode
}
func paperAIRememberWire(id [32]byte, mode string) {
	paperAIWireCache.Lock()
	defer paperAIWireCache.Unlock()
	if len(paperAIWireCache.entries) >= 512 {
		var oldest [32]byte
		var until time.Time
		for k, e := range paperAIWireCache.entries {
			if until.IsZero() || e.until.Before(until) {
				oldest = k
				until = e.until
			}
		}
		delete(paperAIWireCache.entries, oldest)
	}
	paperAIWireCache.entries[id] = paperAIWireCacheEntry{mode, time.Now().Add(24 * time.Hour)}
}
func paperAIForgetWire(id [32]byte, mode string) {
	paperAIWireCache.Lock()
	defer paperAIWireCache.Unlock()
	if paperAIWireCache.entries[id].mode == mode {
		delete(paperAIWireCache.entries, id)
	}
}

func paperAIWireOrder(base, model string, preferResponses bool) []string {
	newer := paperAINewChatModel.MatchString(model) || strings.Contains(strings.ToLower(model), "codex")
	if base != paperAIDefaultBase && newer {
		return []string{wireCodex, wireResponses, wireChat}
	}
	if preferResponses || newer {
		return []string{wireResponses, wireChat, wireCodex}
	}
	return []string{wireChat, wireResponses, wireCodex}
}
func paperAICompatibilityReason(err error) string {
	app := apperr.FromError(err)
	if app == nil || app.HTTPStatus != 502 {
		return ""
	}
	status, _ := app.Details["upstream_status"].(int)
	if status != 400 && status != 404 && status != 405 && status != 422 {
		return ""
	}
	reason, _ := app.Details["provider_reason"].(string)
	switch reason {
	case "endpoint", "stream", "input", "instructions", "token_limit", "store", "parameter", "reasoning":
		return reason
	}
	return ""
}

func paperAINegotiate[T any](ctx context.Context, base, model, key string, call func(root, mode string) (T, error)) (T, error) {
	preferResponses := strings.HasSuffix(base, "/responses")
	root := strings.TrimSuffix(base, "/responses")
	id := paperAIWireCacheKey(root, model, key)
	order := paperAIWireOrder(root, model, preferResponses)
	if cached := paperAIGetWire(id); cached != "" {
		order = append([]string{cached}, order...)
	}
	tried := map[string]bool{}
	var result T
	var err error
	// Never retry a successful, incomplete, timed-out, rate-limited, or
	// otherwise ambiguous generation. Only explicit pre-generation protocol
	// rejections permit another request, with one overall caller deadline.
	for len(order) > 0 && len(tried) < 4 {
		mode := order[0]
		order = order[1:]
		if tried[mode] {
			continue
		}
		if ctx.Err() != nil {
			return result, paperAITransportError(ctx.Err())
		}
		tried[mode] = true
		result, err = call(root, mode)
		if err == nil {
			if ctx.Err() != nil {
				return result, paperAITransportError(ctx.Err())
			}
			paperAIRememberWire(id, mode)
			return result, nil
		}
		reason := paperAICompatibilityReason(err)
		if reason == "" {
			return result, err
		}
		paperAIForgetWire(id, mode)
		if mode == wireChat && reason == "token_limit" {
			order = append([]string{wireChatAlt}, order...)
		}
		if mode == wireResponses && (reason == "stream" || reason == "input" || reason == "instructions" || reason == "token_limit") {
			order = append([]string{wireCodex}, order...)
		}
	}
	return result, err
}
