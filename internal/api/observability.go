package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strconv"
	"time"
)

// APIError is a structured error returned by the Rootly API.
type APIError struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	switch e.Code {
	case "insufficient_scope":
		return e.Message + " Run 'rootly login' again to grant it, or set ROOTLY_API_KEY."
	case "observability_unavailable":
		return "Observability logs are not available for your team yet. If Observability was just enabled, create an ingestion key and " +
			"try again in a few minutes. Otherwise, contact support@rootly.com for early access."
	default:
		return e.Message
	}
}

// FeatureFlags returns the features that the API reports for the caller.
func (c *Client) FeatureFlags(ctx context.Context) (map[string]bool, error) {
	body, err := c.getJSON(ctx, "/v1/users/me", nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data struct {
			Attributes struct {
				FeatureFlags map[string]bool `json:"feature_flags"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	return response.Data.Attributes.FeatureFlags, nil
}

// LogsQuery selects a page of Observability logs.
type LogsQuery struct {
	Query    string
	From     string
	To       string
	PageSize int
	Cursor   string
}

// LogEntry is one Observability log record.
type LogEntry struct {
	ID                 string            `json:"-"`
	Timestamp          time.Time         `json:"timestamp"`
	Service            string            `json:"service"`
	Index              string            `json:"index"`
	Severity           string            `json:"severity"`
	Body               string            `json:"body"`
	TraceID            string            `json:"trace_id"`
	SpanID             string            `json:"span_id"`
	PatternHash        string            `json:"pattern_hash"`
	Attributes         map[string]string `json:"attributes"`
	ResourceAttributes map[string]string `json:"resource_attributes"`
	// Raw is the JSON:API resource exactly as the API returned it.
	Raw json.RawMessage `json:"-"`
}

// ObservabilityWarning explains an empty or partial result.
type ObservabilityWarning struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// LogsResult contains one page of logs, newest first.
type LogsResult struct {
	Entries    []LogEntry
	Truncated  bool
	NextCursor string
	Warnings   []ObservabilityWarning
	RawBody    []byte
}

// LogCountsQuery selects the top values of one log field.
type LogCountsQuery struct {
	Query    string
	From     string
	To       string
	GroupBy  string
	PageSize int
}

// LogCount is the number of logs sharing one field value.
type LogCount struct {
	Value     string `json:"value"`
	Count     int64  `json:"count"`
	LogsQuery string `json:"logs_query"`
}

// LogCountsResult contains the top values of a log field.
type LogCountsResult struct {
	Counts    []LogCount
	Total     int64
	Truncated bool
	Warnings  []ObservabilityWarning
	RawBody   []byte
}

// LogPatternsQuery selects groups of similar logs.
type LogPatternsQuery struct {
	Query    string
	From     string
	To       string
	Sort     string
	Flagged  bool
	PageSize int
}

// LogPattern is a group of logs that share the same message shape.
type LogPattern struct {
	ID            string     `json:"-"`
	Service       string     `json:"service"`
	PatternHash   string     `json:"pattern_hash"`
	Template      string     `json:"template"`
	Total         int64      `json:"total"`
	PreviousTotal *int64     `json:"previous_total"`
	ChangePercent *int64     `json:"change_percent"`
	Errors        int64      `json:"errors"`
	Warnings      int64      `json:"warnings"`
	MaxSeverity   string     `json:"max_severity"`
	FirstSeen     *time.Time `json:"first_seen"`
	Detectors     []string   `json:"detectors"`
	LogsQuery     string     `json:"logs_query"`
}

// LogPatternsResult contains the top log patterns.
type LogPatternsResult struct {
	Patterns       []LogPattern
	IgnoredFilters string
	Truncated      bool
	Warnings       []ObservabilityWarning
	RawBody        []byte
}

type observabilityResponse struct {
	Data []json.RawMessage `json:"data"`
	Meta struct {
		Total          int64                  `json:"total"`
		Truncated      bool                   `json:"truncated"`
		IgnoredFilters *string                `json:"ignored_filters"`
		Warnings       []ObservabilityWarning `json:"warnings"`
		Page           struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"page"`
	} `json:"meta"`
}

// ListLogsCLI returns one page of Observability logs, newest first.
func (c *Client) ListLogsCLI(ctx context.Context, query LogsQuery) (*LogsResult, error) {
	params := observabilityParams(query.Query, query.From, query.To, query.PageSize)
	if query.Cursor != "" {
		params.Set("page[cursor]", query.Cursor)
	}
	body, response, err := c.getObservability(ctx, "/v1/observability/logs", params)
	if err != nil {
		return nil, err
	}

	result := &LogsResult{
		Entries:   make([]LogEntry, 0, len(response.Data)),
		Truncated: response.Meta.Truncated,
		Warnings:  response.Meta.Warnings,
		RawBody:   body,
	}
	if response.Meta.Page.NextCursor != nil {
		result.NextCursor = *response.Meta.Page.NextCursor
	}
	for _, raw := range response.Data {
		var entry LogEntry
		id, err := parseResource(raw, &entry)
		if err != nil {
			return nil, err
		}
		entry.ID = id
		entry.Raw = raw
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

// CountLogsCLI returns the top values of a log field.
func (c *Client) CountLogsCLI(ctx context.Context, query LogCountsQuery) (*LogCountsResult, error) {
	params := observabilityParams(query.Query, query.From, query.To, query.PageSize)
	if query.GroupBy != "" {
		params.Set("group_by", query.GroupBy)
	}
	body, response, err := c.getObservability(ctx, "/v1/observability/logs/counts", params)
	if err != nil {
		return nil, err
	}

	result := &LogCountsResult{
		Counts:    make([]LogCount, 0, len(response.Data)),
		Total:     response.Meta.Total,
		Truncated: response.Meta.Truncated,
		Warnings:  response.Meta.Warnings,
		RawBody:   body,
	}
	for _, raw := range response.Data {
		var count LogCount
		if _, err := parseResource(raw, &count); err != nil {
			return nil, err
		}
		result.Counts = append(result.Counts, count)
	}
	return result, nil
}

// ListLogPatternsCLI returns the top groups of similar logs.
func (c *Client) ListLogPatternsCLI(ctx context.Context, query LogPatternsQuery) (*LogPatternsResult, error) {
	params := observabilityParams(query.Query, query.From, query.To, query.PageSize)
	if query.Sort != "" {
		params.Set("sort", query.Sort)
	}
	if query.Flagged {
		params.Set("filter[flagged]", "true")
	}
	body, response, err := c.getObservability(ctx, "/v1/observability/patterns", params)
	if err != nil {
		return nil, err
	}

	result := &LogPatternsResult{
		Patterns:  make([]LogPattern, 0, len(response.Data)),
		Truncated: response.Meta.Truncated,
		Warnings:  response.Meta.Warnings,
		RawBody:   body,
	}
	if response.Meta.IgnoredFilters != nil {
		result.IgnoredFilters = *response.Meta.IgnoredFilters
	}
	for _, raw := range response.Data {
		var pattern LogPattern
		id, err := parseResource(raw, &pattern)
		if err != nil {
			return nil, err
		}
		pattern.ID = id
		result.Patterns = append(result.Patterns, pattern)
	}
	return result, nil
}

func observabilityParams(query, from, to string, pageSize int) neturl.Values {
	params := neturl.Values{}
	for key, value := range map[string]string{"filter[query]": query, "filter[from]": from, "filter[to]": to} {
		if value != "" {
			params.Set(key, value)
		}
	}
	if pageSize > 0 {
		params.Set("page[size]", strconv.Itoa(pageSize))
	}
	return params
}

func (c *Client) getObservability(ctx context.Context, path string, params neturl.Values) ([]byte, *observabilityResponse, error) {
	body, err := c.getJSON(ctx, path, params)
	if err != nil {
		return nil, nil, err
	}
	var response observabilityResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, nil, fmt.Errorf("failed to parse response: %w", err)
	}
	return body, &response, nil
}

func (c *Client) getJSON(ctx context.Context, path string, params neturl.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+path+"?"+params.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "rootly-cli/"+Version)

	httpResp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	body, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if httpResp.StatusCode != http.StatusOK {
		return nil, newAPIError(httpResp, body)
	}
	return body, nil
}

func newAPIError(resp *http.Response, body []byte) *APIError {
	apiErr := &APIError{Status: resp.StatusCode, Message: fmt.Sprintf("API returned status %d", resp.StatusCode)}
	if resp.StatusCode == http.StatusUnauthorized {
		apiErr.Message = "invalid API token"
	}
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
		apiErr.RetryAfter = time.Duration(seconds) * time.Second
	}

	var response struct {
		Errors []struct {
			Code  string `json:"code"`
			Title string `json:"title"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &response) == nil && len(response.Errors) > 0 {
		apiErr.Code = response.Errors[0].Code
		if title := response.Errors[0].Title; title != "" {
			apiErr.Message = title
		}
	}
	return apiErr
}

func parseResource(raw json.RawMessage, attributes interface{}) (string, error) {
	resource := struct {
		ID         string      `json:"id"`
		Attributes interface{} `json:"attributes"`
	}{Attributes: attributes}
	if err := json.Unmarshal(raw, &resource); err != nil {
		return "", fmt.Errorf("failed to parse response: %w", err)
	}
	return resource.ID, nil
}
