package meilisearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	DefaultFeedIndex = "feed_items_v1"
	defaultTimeout   = 5 * time.Second
	maxResponseBytes = 8 << 20
)

// Config controls optional Meilisearch integration.
// When URL is empty, integration stays disabled and PostgreSQL handles search.
type Config struct {
	URL       string
	APIKey    string
	FeedIndex string
	Timeout   time.Duration
}

func LoadConfigFromEnv() Config {
	feedIndex := strings.TrimSpace(os.Getenv("MEILISEARCH_FEED_INDEX"))
	if feedIndex == "" {
		feedIndex = DefaultFeedIndex
	}
	return Config{
		URL:       strings.TrimRight(strings.TrimSpace(os.Getenv("MEILISEARCH_URL")), "/"),
		APIKey:    strings.TrimSpace(os.Getenv("MEILISEARCH_API_KEY")),
		FeedIndex: feedIndex,
		Timeout:   defaultTimeout,
	}
}

func (c Config) Enabled() bool {
	return c.URL != ""
}

// FeedSearchBackend reports which engine serves public feed:article queries.
// Defaults to "postgres" so Phase 1A runs safely in shadow-indexing mode.
func FeedSearchBackend() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FEED_SEARCH_BACKEND"))) {
	case "meilisearch":
		return "meilisearch"
	default:
		return "postgres"
	}
}

type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func NewClient(cfg Config) (*Client, error) {
	if !cfg.Enabled() {
		return nil, errors.New("meilisearch url is required")
	}
	parsed, err := url.Parse(cfg.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid meilisearch url %q", cfg.URL)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Client{
		baseURL: strings.TrimRight(cfg.URL, "/"),
		apiKey:  cfg.APIKey,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}, nil
}

type StatusError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e StatusError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("meilisearch HTTP %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("meilisearch HTTP %d: %s", e.StatusCode, e.Message)
}

type IndexSettings struct {
	SearchableAttributes []string `json:"searchableAttributes,omitempty"`
	FilterableAttributes []string `json:"filterableAttributes,omitempty"`
	SortableAttributes   []string `json:"sortableAttributes,omitempty"`
	DisplayedAttributes  []string `json:"displayedAttributes,omitempty"`
}

type SearchRequest struct {
	Q                 string   `json:"q"`
	Filter            string   `json:"filter,omitempty"`
	Sort              []string `json:"sort,omitempty"`
	Limit             int      `json:"limit"`
	Offset            int      `json:"offset"`
	MatchingStrategy  string   `json:"matchingStrategy,omitempty"`
	AttributesToMatch []string `json:"attributesToSearchOn,omitempty"`
}

type SearchResponse struct {
	Hits               []json.RawMessage `json:"hits"`
	EstimatedTotalHits int64             `json:"estimatedTotalHits"`
	TotalHits          *int64            `json:"totalHits,omitempty"`
	ProcessingTimeMs   int64             `json:"processingTimeMs"`
}

func (c *Client) Health(ctx context.Context) error {
	var body struct {
		Status string `json:"status"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/health", nil, &body); err != nil {
		return err
	}
	if body.Status != "available" {
		return fmt.Errorf("meilisearch health status %q", body.Status)
	}
	return nil
}

func (c *Client) EnsureIndex(ctx context.Context, index, primaryKey string) error {
	payload := map[string]string{
		"uid":        index,
		"primaryKey": primaryKey,
	}
	err := c.doJSON(ctx, http.MethodPost, "/indexes", payload, nil)
	if err != nil {
		var statusErr StatusError
		if errors.As(err, &statusErr) && (statusErr.Code == "index_already_exists" || statusErr.StatusCode == http.StatusConflict) {
			return nil
		}
		return err
	}
	return nil
}

func (c *Client) UpdateSettings(ctx context.Context, index string, settings IndexSettings) error {
	return c.doJSON(ctx, http.MethodPatch, "/indexes/"+url.PathEscape(index)+"/settings", settings, nil)
}

func (c *Client) UpsertDocuments(ctx context.Context, index string, docs any) error {
	return c.doJSON(ctx, http.MethodPost, "/indexes/"+url.PathEscape(index)+"/documents?primaryKey=id", docs, nil)
}

func (c *Client) DeleteDocuments(ctx context.Context, index string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return c.doJSON(ctx, http.MethodPost, "/indexes/"+url.PathEscape(index)+"/documents/delete-batch", ids, nil)
}

func (c *Client) Search(ctx context.Context, index string, req SearchRequest) (SearchResponse, error) {
	var resp SearchResponse
	err := c.doJSON(ctx, http.MethodPost, "/indexes/"+url.PathEscape(index)+"/search", req, &resp)
	return resp, err
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(data, &apiErr)
		msg := strings.TrimSpace(apiErr.Message)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		if c.apiKey != "" {
			msg = strings.ReplaceAll(msg, c.apiKey, "[REDACTED]")
		}
		return StatusError{StatusCode: resp.StatusCode, Code: apiErr.Code, Message: msg}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return err
		}
	}
	return nil
}
