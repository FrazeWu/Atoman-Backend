package papers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/platform/apperr"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func sseLine(raw string) string { return "data: " + raw + "\n\n" }
func TestPaperAIStreamRealDeltas(t *testing.T) {
	const key = "synthetic-stream-key"
	for _, mode := range []string{wireChat, wireResponses, wireCodex} {
		t.Run(mode, func(t *testing.T) {
			var parts []string
			sink := &paperAIStreamSink{key: key, send: func(delta string) error { parts = append(parts, delta); return nil }}
			ctx := context.WithValue(context.Background(), paperAIStreamKey{}, sink)
			client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
				var req map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				require.Equal(t, true, req["stream"])
				require.Contains(t, r.Header.Get("Accept"), "text/event-stream")
				body := ""
				if mode == wireChat {
					require.True(t, strings.HasSuffix(r.URL.Path, "/chat/completions"))
					body = sseLine(`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"private thought","content":"Hello "},"finish_reason":null}]}`) + sseLine(`{"choices":[{"index":0,"delta":{"content":"论文"},"finish_reason":"stop"}]}`) + sseLine("[DONE]")
				} else {
					require.True(t, strings.HasSuffix(r.URL.Path, "/responses"))
					body = sseLine(`{"type":"response.reasoning_text.delta","delta":"private thought"}`) + sseLine(`{"type":"response.output_text.delta","delta":"Hello "}`) + sseLine(`{"type":"response.output_text.delta","delta":"论文"}`) + sseLine(`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello 论文"}]}]}}`)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			result, err := callPaperAIWithWire(ctx, client, "https://provider.example.net/v1", "test-model", key, paperAIPrompt{Task: "explain", Instruction: "Explain", Source: paperAIContextText{Path: "main.tex", Text: "Original"}}, mode)
			require.NoError(t, err)
			require.Equal(t, "Hello 论文", result.Text)
			require.Equal(t, []string{"Hello ", "论文"}, parts)
		})
	}
}
func TestPaperAIStreamRejectsTruncationAndSplitCredential(t *testing.T) {
	const key = "synthetic-stream-key"
	var sent []string
	sink := &paperAIStreamSink{key: key, send: func(delta string) error { sent = append(sent, delta); return nil }}
	require.NoError(t, sink.add("safe synthetic-"))
	require.Equal(t, []string{"safe "}, sent)
	require.Error(t, sink.add("stream-key"))
	require.Equal(t, []string{"safe "}, sent)
	ctx := context.Background()
	for _, body := range []string{
		sseLine(`{"choices":[{"index":0,"delta":{"content":"partial"}}]}`),
		sseLine(`{"choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":"length"}]}`) + sseLine("[DONE]"),
		sseLine(`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"test"}]}}]}`) + sseLine("[DONE]"),
	} {
		_, err := paperAIChatSSE(ctx, strings.NewReader(body), key)
		require.Error(t, err)
	}
	_, err := paperAICompletedSSE(ctx, strings.NewReader(sseLine(`{"type":"response.output_text.delta","delta":"partial"}`)+sseLine("[DONE]")))
	require.Error(t, err)
}
func TestPaperAIStreamHandlerTerminalEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &handler{}
	for _, kind := range []string{"success", "dependency", "precondition"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("POST", "/papers/ai", nil)
		h.streamAISuggestion(c, paperAIInput{APIKey: "synthetic-test-key"}, func(ctx context.Context) (paperAISuggestion, error) {
			if kind == "precondition" {
				return paperAISuggestion{}, apperr.Forbidden("papers.forbidden", "Forbidden")
			}
			require.NoError(t, paperAIStream(ctx).add("hello"))
			if kind == "dependency" {
				return paperAISuggestion{}, paperAIProviderError("papers.ai_incomplete_response")
			}
			return paperAISuggestion{Text: "hello", Model: "test-model"}, nil
		})
		body := rec.Body.String()
		if kind == "precondition" {
			require.Equal(t, 403, rec.Code)
			require.NotContains(t, body, "data:")
			continue
		}
		require.Equal(t, 200, rec.Code)
		require.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")
		require.Contains(t, body, `"type":"delta"`)
		if kind == "success" {
			require.Contains(t, body, `"type":"completed"`)
		} else {
			require.Contains(t, body, `"type":"error"`)
			require.NotContains(t, body, `"type":"completed"`)
		}
		require.NotContains(t, body, "synthetic-test-key")
	}
}
