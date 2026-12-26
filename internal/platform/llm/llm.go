// Package llm 提供服务端统一的大模型摘要调用：开关、每日 token 预算、超时与审计。
package llm

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
)

// DefaultSummaryModel 是摘要的默认模型。
const DefaultSummaryModel = "claude-haiku-5-5"

const (
	defaultDailyTokenBudget = 2_000_000
	defaultTimeout          = 60 * time.Second
	defaultMaxTokens        = 1024
	// reserveTokens 在调用前预占，避免并发时超出预算太多。
	reserveTokens = 4000
)

var (
	ErrDisabled       = errors.New("llm: disabled")
	ErrBudgetExceeded = errors.New("llm: daily token budget exceeded")
)

// Request 是一次摘要请求。Text 为公开内容原文，不会写入审计。
type Request struct {
	ItemID    string
	System    string
	Text      string
	MaxTokens int
}

// Result 是一次摘要结果。
type Result struct {
	Text         string
	Model        string
	InputTokens  int
	OutputTokens int
}

// Client 是模型提供方的抽象。
type Client interface {
	Summarize(ctx context.Context, model string, req Request) (Result, error)
}

// Config 来自环境变量。
type Config struct {
	Enabled          bool
	Provider         string
	Model            string
	DailyTokenBudget int64
	Timeout          time.Duration
}

// ConfigFromEnv 读取 LLM_ENABLED、LLM_PROVIDER、LLM_SUMMARY_MODEL、LLM_DAILY_TOKEN_BUDGET。
func ConfigFromEnv() Config {
	cfg := Config{
		Enabled:          strings.EqualFold(strings.TrimSpace(os.Getenv("LLM_ENABLED")), "true"),
		Provider:         strings.ToLower(strings.TrimSpace(os.Getenv("LLM_PROVIDER"))),
		Model:            strings.TrimSpace(os.Getenv("LLM_SUMMARY_MODEL")),
		DailyTokenBudget: defaultDailyTokenBudget,
		Timeout:          defaultTimeout,
	}
	if cfg.Provider == "" {
		cfg.Provider = "anthropic"
	}
	if cfg.Model == "" {
		cfg.Model = DefaultSummaryModel
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("LLM_DAILY_TOKEN_BUDGET")), 10, 64); err == nil && v > 0 {
		cfg.DailyTokenBudget = v
	}
	return cfg
}

// Service 把 Client 与预算、审计组合在一起。
type Service struct {
	cfg    Config
	client Client
	budget Budget
	db     *gorm.DB
}

func NewService(cfg Config, client Client, budget Budget, db *gorm.DB) *Service {
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	return &Service{cfg: cfg, client: client, budget: budget, db: db}
}

// NewServiceFromEnv 按环境变量装配；未启用或缺少 key 时返回关闭状态的服务。
func NewServiceFromEnv(db *gorm.DB) *Service {
	cfg := ConfigFromEnv()
	var client Client
	if cfg.Enabled && cfg.Provider == "anthropic" {
		client = NewAnthropicClient(os.Getenv("ANTHROPIC_API_KEY"))
	}
	if client == nil {
		cfg.Enabled = false
	}
	return NewService(cfg, client, NewRedisBudget(), db)
}

func (s *Service) Enabled() bool { return s != nil && s.cfg.Enabled && s.client != nil }

// Unavailable 是对前端返回的 503。
func Unavailable() *apperr.AppError {
	return apperr.New(http.StatusServiceUnavailable, "llm.unavailable", "暂时无法生成摘要", nil)
}

// AsAppError 把包内错误转换为 503；其他错误原样返回。
func AsAppError(err error) error {
	if errors.Is(err, ErrDisabled) || errors.Is(err, ErrBudgetExceeded) {
		return Unavailable()
	}
	return err
}

// Summarize 调用模型并记录审计。actorID 可为空（后台任务）。
func (s *Service) Summarize(ctx context.Context, actorID *uuid.UUID, req Request) (Result, error) {
	if !s.Enabled() {
		return Result{}, ErrDisabled
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = defaultMaxTokens
	}
	used, err := s.budget.Add(ctx, reserveTokens)
	if err != nil {
		return Result{}, err
	}
	if used > s.cfg.DailyTokenBudget {
		_, _ = s.budget.Add(ctx, -reserveTokens)
		return Result{}, ErrBudgetExceeded
	}
	callCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	res, err := s.client.Summarize(callCtx, s.cfg.Model, req)
	if err != nil {
		_, _ = s.budget.Add(ctx, -reserveTokens)
		return Result{}, err
	}
	actual := int64(res.InputTokens + res.OutputTokens)
	_, _ = s.budget.Add(ctx, actual-reserveTokens)
	if s.db != nil {
		_ = audit.Record(s.db, audit.Entry{
			ActorID:    actorID,
			Action:     "llm.summarize",
			EntityType: "feed_item",
			Metadata: map[string]any{
				"item_id":       req.ItemID,
				"model":         res.Model,
				"input_tokens":  res.InputTokens,
				"output_tokens": res.OutputTokens,
			},
		})
	}
	return res, nil
}
