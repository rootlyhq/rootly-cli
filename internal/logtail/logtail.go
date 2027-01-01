// Package logtail follows Observability logs by polling a sliding time window.
package logtail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/rootlyhq/rootly-cli/internal/api"
)

const (
	// DefaultInterval keeps a tail well inside the API limit of 60 requests per minute.
	DefaultInterval = 4 * time.Second
	// MinInterval is the shortest interval that leaves room for other requests.
	MinInterval = 2 * time.Second

	pageSize       = 50
	maxPages       = 5
	pagesPerSecond = 0.8
	overlap        = 30 * time.Second
	maxWindow      = time.Hour
	seenRetention  = 5 * time.Minute
	maxBackoff     = time.Minute
)

// Fetcher loads one page of logs.
type Fetcher interface {
	ListLogsCLI(ctx context.Context, query api.LogsQuery) (*api.LogsResult, error)
}

// Batch contains the logs that arrived since the previous poll, newest first.
type Batch struct {
	Entries []api.LogEntry
	// Missed reports that more logs arrived than one poll may read.
	Missed bool
}

// Poller returns each log that matches a query once.
type Poller struct {
	fetcher Fetcher
	query   string
	since   time.Duration
	pages   int
	now     func() time.Time

	mu       sync.Mutex
	seen     map[string]time.Time
	lastPoll time.Time
}

// NewPoller creates a Poller that starts with the logs of the last since duration.
// The interval between polls sets how many pages a single poll may read.
func NewPoller(fetcher Fetcher, query string, since, interval time.Duration) *Poller {
	return &Poller{
		fetcher: fetcher,
		query:   query,
		since:   since,
		pages:   min(max(int(interval.Seconds()*pagesPerSecond), 1), maxPages),
		now:     time.Now,
		seen:    make(map[string]time.Time),
	}
}

// Poll reads the logs that arrived since the last successful poll. A failed poll
// changes nothing, so the next one covers the same logs again.
func (p *Poller) Poll(ctx context.Context) (Batch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	started := p.now()
	first := p.lastPoll.IsZero()
	window := p.since
	capped := false
	if !first {
		window = started.Sub(p.lastPoll) + overlap
		capped = window > maxWindow
		window = min(window, maxWindow)
	}

	query := api.LogsQuery{Query: p.query, From: relativeTime(window), PageSize: pageSize}
	var batch Batch
	var returned []string
	fresh := make(map[string]bool)
	// Pages run from new to old, so a known log means that nothing newer was skipped.
	reachedKnown := false
	for page := 1; ; page++ {
		result, err := p.fetcher.ListLogsCLI(ctx, query)
		if err != nil {
			return Batch{}, err
		}
		for _, entry := range result.Entries {
			returned = append(returned, entry.ID)
			if _, known := p.seen[entry.ID]; known {
				reachedKnown = true
				continue
			}
			if fresh[entry.ID] {
				continue
			}
			fresh[entry.ID] = true
			batch.Entries = append(batch.Entries, entry)
		}
		// Logs can arrive late, so a page of known logs may still hide new ones behind it.
		if result.NextCursor == "" {
			batch.Missed = capped
			break
		}
		if page == p.pages {
			batch.Missed = capped || !first && !reachedKnown
			break
		}
		query.Cursor = result.NextCursor
	}

	p.remember(returned, started, window)
	p.lastPoll = started
	return batch, nil
}

func (p *Poller) remember(ids []string, at time.Time, window time.Duration) {
	for _, id := range ids {
		p.seen[id] = at
	}
	for id, last := range p.seen {
		if at.Sub(last) > window+seenRetention {
			delete(p.seen, id)
		}
	}
}

// relativeTime uses the server's clock, so a skewed local clock cannot hide logs.
func relativeTime(window time.Duration) string {
	seconds := int64((window + time.Second - 1) / time.Second)
	return fmt.Sprintf("now-%ds", max(seconds, 1))
}

// Retryable reports whether polling again can succeed without changing the request.
func Retryable(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	return apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= http.StatusInternalServerError
}

// RetryDelay returns how long to wait after the given number of consecutive failures.
func RetryDelay(err error, interval time.Duration, failures int) time.Duration {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		return apiErr.RetryAfter
	}
	delay := interval
	for i := 1; i < failures && delay < maxBackoff; i++ {
		delay *= 2
	}
	return max(min(delay, maxBackoff), interval)
}
