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
	DefaultFeedIndex = "feed_items_v2"
	defaultTimeout   = 15 * time.Second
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

type TypoToleranceSettings struct {
	Enabled             *bool    `json:"enabled,omitempty"`
	DisableOnAttributes []string `json:"disableOnAttributes,omitempty"`
}

type IndexSettings struct {
	SearchableAttributes []string               `json:"searchableAttributes,omitempty"`
	FilterableAttributes []string               `json:"filterableAttributes,omitempty"`
	SortableAttributes   []string               `json:"sortableAttributes,omitempty"`
	DisplayedAttributes  []string               `json:"displayedAttributes,omitempty"`
	ProximityPrecision   string                 `json:"proximityPrecision,omitempty"`
	PrefixSearch         string                 `json:"prefixSearch,omitempty"`
	TypoTolerance        *TypoToleranceSettings `json:"typoTolerance,omitempty"`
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

type taskRef struct {
	TaskUID int64 `json:"taskUid"`
}

type taskStatus struct {
	UID    int64  `json:"uid"`
	Status string `json:"status"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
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

func (c *Client) IndexExists(ctx context.Context, index string) (bool, error) {
	err := c.doJSON(ctx, http.MethodGet, "/indexes/"+url.PathEscape(index), nil, nil)
	if err == nil {
		return true, nil
	}
	var statusErr StatusError
	if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.Code == "index_not_found") {
		return false, nil
	}
	return false, err
}

func (c *Client) EnsureIndex(ctx context.Context, index, primaryKey string) error {
	_, err := c.EnsureIndexWithCreated(ctx, index, primaryKey)
	return err
}

// EnsureIndexWithCreated checks index existence before enqueueing creation so
// restarts do not spam failed indexCreation tasks into Meilisearch's queue.
func (c *Client) EnsureIndexWithCreated(ctx context.Context, index, primaryKey string) (bool, error) {
	exists, err := c.IndexExists(ctx, index)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	payload := map[string]string{
		"uid":        index,
		"primaryKey": primaryKey,
	}
	var ref taskRef
	err = c.doJSON(ctx, http.MethodPost, "/indexes", payload, &ref)
	if err != nil {
		var statusErr StatusError
		if errors.As(err, &statusErr) && (statusErr.Code == "index_already_exists" || statusErr.StatusCode == http.StatusConflict) {
			return false, nil
		}
		return false, err
	}
	if ref.TaskUID > 0 {
		if err := c.WaitForTask(ctx, ref.TaskUID); err != nil {
			var statusErr StatusError
			if errors.As(err, &statusErr) && statusErr.Code == "index_already_exists" {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

func (c *Client) GetSettings(ctx context.Context, index string) (IndexSettings, error) {
	var settings IndexSettings
	err := c.doJSON(ctx, http.MethodGet, "/indexes/"+url.PathEscape(index)+"/settings", nil, &settings)
	return settings, err
}

func (c *Client) UpdateSettings(ctx context.Context, index string, settings IndexSettings) error {
	var ref taskRef
	if err := c.doJSON(ctx, http.MethodPatch, "/indexes/"+url.PathEscape(index)+"/settings", settings, &ref); err != nil {
		return err
	}
	if ref.TaskUID > 0 {
		return c.WaitForTask(ctx, ref.TaskUID)
	}
	return nil
}

func (c *Client) WaitForTask(ctx context.Context, taskUID int64) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status taskStatus
		if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/tasks/%d", taskUID), nil, &status); err != nil {
			return err
		}
		switch status.Status {
		case "succeeded":
			return nil
		case "failed", "canceled":
			if status.Error != nil {
				return StatusError{Code: status.Error.Code, Message: status.Error.Message}
			}
			return fmt.Errorf("meilisearch task %d %s", taskUID, status.Status)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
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
