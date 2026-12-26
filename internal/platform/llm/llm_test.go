package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"atoman/internal/model"
	"atoman/internal/testdb"
)

type fakeClient struct {
	res   Result
	err   error
	delay time.Duration
	calls int
	model string
}

func (f *fakeClient) Summarize(ctx context.Context, model string, req Request) (Result, error) {
	f.calls++
	f.model = model
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	return f.res, f.err
}

func newTestService(client Client, budget int64, timeout time.Duration) *Service {
	cfg := Config{Enabled: true, Provider: "anthropic", Model: DefaultSummaryModel, DailyTokenBudget: budget, Timeout: timeout}
	return NewService(cfg, client, NewMemoryBudget(), nil)
}

func TestSummarizeDisabled(t *testing.T) {
	svc := NewService(Config{}, &fakeClient{}, NewMemoryBudget(), nil)
	_, err := svc.Summarize(context.Background(), nil, Request{Text: "x"})
	if !errors.Is(err, ErrDisabled) {
		t.Fatalf("err = %v", err)
	}
}

func TestSummarizeUsesDefaultModelAndTracksTokens(t *testing.T) {
	fc := &fakeClient{res: Result{Text: "ok", Model: DefaultSummaryModel, InputTokens: 100, OutputTokens: 20}}
	svc := newTestService(fc, 100000, time.Second)
	if _, err := svc.Summarize(context.Background(), nil, Request{ItemID: "i", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if fc.model != "claude-haiku-5-5" {
		t.Fatalf("model = %q", fc.model)
	}
	total, _ := svc.budget.Add(context.Background(), 0)
	if total != 120 {
		t.Fatalf("budget used = %d, want 120", total)
	}
}

func TestSummarizeBudgetExceeded(t *testing.T) {
	fc := &fakeClient{res: Result{Text: "ok"}}
	svc := newTestService(fc, reserveTokens-1, time.Second)
	_, err := svc.Summarize(context.Background(), nil, Request{Text: "x"})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("err = %v", err)
	}
	if fc.calls != 0 {
		t.Fatal("client must not be called when over budget")
	}
	if total, _ := svc.budget.Add(context.Background(), 0); total != 0 {
		t.Fatalf("reservation not released: %d", total)
	}
	appErr := AsAppError(err)
	if got := appErr.(interface{ Error() string }); !strings.Contains(got.Error(), "摘要") {
		t.Fatalf("unexpected message %v", got)
	}
}

func TestSummarizeTimeoutReleasesReservation(t *testing.T) {
	fc := &fakeClient{delay: time.Second}
	svc := newTestService(fc, 100000, 20*time.Millisecond)
	_, err := svc.Summarize(context.Background(), nil, Request{Text: "x"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if total, _ := svc.budget.Add(context.Background(), 0); total != 0 {
		t.Fatalf("reservation not released: %d", total)
	}
}

func TestUnavailableIs503(t *testing.T) {
	if Unavailable().HTTPStatus != http.StatusServiceUnavailable {
		t.Fatal("expected 503")
	}
}

func TestAuditExcludesText(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{})
	fc := &fakeClient{res: Result{Text: "summary", Model: DefaultSummaryModel, InputTokens: 10, OutputTokens: 5}}
	cfg := Config{Enabled: true, Model: DefaultSummaryModel, DailyTokenBudget: 100000, Timeout: time.Second}
	svc := NewService(cfg, fc, NewMemoryBudget(), db)
	actor := uuid.New()
	if _, err := svc.Summarize(context.Background(), &actor, Request{ItemID: "item-1", Text: "SECRET-BODY"}); err != nil {
		t.Fatal(err)
	}
	var row model.AuditLog
	if err := db.Where("action = ?", "llm.summarize").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row.Metadata, "SECRET-BODY") || !strings.Contains(row.Metadata, "item-1") || !strings.Contains(row.Metadata, "output_tokens") {
		t.Fatalf("metadata = %s", row.Metadata)
	}
}

func TestConfigFromEnvDefaults(t *testing.T) {
	t.Setenv("LLM_ENABLED", "")
	t.Setenv("LLM_SUMMARY_MODEL", "")
	t.Setenv("LLM_DAILY_TOKEN_BUDGET", "")
	cfg := ConfigFromEnv()
	if cfg.Enabled || cfg.Model != "claude-haiku-5-5" || cfg.Provider != "anthropic" || cfg.DailyTokenBudget <= 0 {
		t.Fatalf("cfg = %+v", cfg)
	}
	t.Setenv("LLM_DAILY_TOKEN_BUDGET", "5000")
	if ConfigFromEnv().DailyTokenBudget != 5000 {
		t.Fatal("budget env ignored")
	}
}

func TestNewAnthropicClientWithoutKey(t *testing.T) {
	if NewAnthropicClient("  ") != nil {
		t.Fatal("expected nil client without key")
	}
}
