package papers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"

	"atoman/internal/platform/apperr"
)

type paperAIStreamKey struct{}
type paperAIStreamSink struct {
	key     string
	send    func(string) error
	text    string
	emitted int
}

func paperAIStream(ctx context.Context) *paperAIStreamSink {
	s, _ := ctx.Value(paperAIStreamKey{}).(*paperAIStreamSink)
	return s
}
func paperAIWithoutStream(ctx context.Context) context.Context {
	return context.WithValue(ctx, paperAIStreamKey{}, (*paperAIStreamSink)(nil))
}

// Hold back any suffix that might be the beginning of the API credential.
// A provider can split an echoed secret across arbitrary event boundaries.
// Only public assistant output text enters this path, never reasoning deltas.
func (s *paperAIStreamSink) add(delta string) error {
	if delta == "" {
		return nil
	}
	if !paperAIValidText(delta, paperAIResponseLimit) || len(s.text)+len(delta) > paperAIResponseLimit {
		return paperAIProviderError("papers.ai_invalid_response")
	}
	s.text += delta
	if strings.Contains(s.text, s.key) {
		return paperAIProviderError("papers.ai_invalid_response")
	}
	end := len(s.text)
	for n := min(len(s.key)-1, len(s.text)); n > 0; n-- {
		if strings.HasSuffix(s.text, s.key[:n]) {
			end -= n
			break
		}
	}
	if end <= s.emitted {
		return nil
	}
	if err := s.send(s.text[s.emitted:end]); err != nil {
		return apperr.New(499, "papers.ai_cancelled", "AI request cancelled", nil)
	}
	s.emitted = end
	return nil
}

// SSE framing is bounded independently of the size of the final response.
// A clean EOF without the required terminal marker is an incomplete answer.
func paperAIReadSSE(ctx context.Context, body io.Reader, handle func(string) (bool, error)) error {
	reader := &io.LimitedReader{R: body, N: (2 << 20) + 1}
	scan := bufio.NewScanner(reader)
	scan.Buffer(make([]byte, 8192), 512<<10)
	var data bytes.Buffer
	for scan.Scan() {
		if ctx.Err() != nil {
			return paperAITransportError(ctx.Err())
		}
		line := scan.Text()
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			if data.Len() > 512<<10 {
				return paperAIProviderError("papers.ai_invalid_response")
			}
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		raw := data.String()
		data.Reset()
		done, err := handle(raw)
		if err != nil {
			return err
		}
		if done {
			if reader.N <= 0 {
				return paperAIProviderError("papers.ai_invalid_response")
			}
			return nil
		}
	}
	if ctx.Err() != nil {
		return paperAITransportError(ctx.Err())
	}
	if reader.N <= 0 || scan.Err() != nil {
		return paperAIProviderError("papers.ai_invalid_response")
	}
	return paperAIProviderError("papers.ai_incomplete_response")
}

func paperAIChatSSE(ctx context.Context, body io.Reader, key string) (paperAISuggestion, error) {
	var result paperAISuggestion
	var content strings.Builder
	finished := false
	err := paperAIReadSSE(ctx, body, func(raw string) (bool, error) {
		if raw == "[DONE]" {
			if !finished {
				return false, paperAIProviderError("papers.ai_incomplete_response")
			}
			return true, nil
		}
		var event struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Index        int    `json:"index"`
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content      string          `json:"content"`
					Role         string          `json:"role"`
					Refusal      string          `json:"refusal"`
					ToolCalls    json.RawMessage `json:"tool_calls"`
					FunctionCall json.RawMessage `json:"function_call"`
				} `json:"delta"`
			} `json:"choices"`
			Usage struct {
				Prompt     int64 `json:"prompt_tokens"`
				Completion int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(raw), &event) != nil || len(event.Error) > 0 && string(event.Error) != "null" || len(event.Choices) > 1 {
			return false, paperAIProviderError("papers.ai_invalid_response")
		}
		if event.Usage.Prompt > 0 && event.Usage.Prompt <= 10000000 {
			result.InputTokens = event.Usage.Prompt
		}
		if event.Usage.Completion > 0 && event.Usage.Completion <= 10000000 {
			result.OutputTokens = event.Usage.Completion
		}
		if len(event.Choices) == 0 {
			return false, nil
		}
		choice := event.Choices[0]
		d := choice.Delta
		if finished || choice.Index != 0 || d.Role != "" && d.Role != "assistant" || d.Refusal != "" || len(d.ToolCalls) > 0 && string(d.ToolCalls) != "null" && string(d.ToolCalls) != "[]" || len(d.FunctionCall) > 0 && string(d.FunctionCall) != "null" {
			return false, paperAIProviderError("papers.ai_invalid_response")
		}
		if !paperAIValidText(d.Content, paperAIResponseLimit) || content.Len()+len(d.Content) > paperAIResponseLimit {
			return false, paperAIProviderError("papers.ai_invalid_response")
		}
		content.WriteString(d.Content)
		if strings.Contains(content.String(), key) {
			return false, paperAIProviderError("papers.ai_invalid_response")
		}
		if s := paperAIStream(ctx); s != nil {
			if err := s.add(d.Content); err != nil {
				return false, err
			}
		}
		if choice.FinishReason != "" {
			if choice.FinishReason != "stop" {
				return false, paperAIProviderError("papers.ai_incomplete_response")
			}
			finished = true
		}
		return false, nil
	})
	if err != nil {
		return paperAISuggestion{}, err
	}
	if !finished || strings.TrimSpace(content.String()) == "" {
		return paperAISuggestion{}, paperAIProviderError("papers.ai_incomplete_response")
	}
	result.Text = content.String()
	return result, nil
}
