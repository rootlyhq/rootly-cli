package logtail

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rootlyhq/rootly-cli/internal/api"
)

type fakeFetcher struct {
	pages   []*api.LogsResult
	err     error
	queries []api.LogsQuery
}

func (f *fakeFetcher) ListLogsCLI(_ context.Context, query api.LogsQuery) (*api.LogsResult, error) {
	f.queries = append(f.queries, query)
	if f.err != nil {
		return nil, f.err
	}
	if len(f.pages) == 0 {
		return &api.LogsResult{}, nil
	}
	page := f.pages[0]
	f.pages = f.pages[1:]
	return page, nil
}

func page(cursor string, ids ...string) *api.LogsResult {
	result := &api.LogsResult{NextCursor: cursor}
	for _, id := range ids {
		result.Entries = append(result.Entries, api.LogEntry{ID: id})
	}
	return result
}

func poll(t *testing.T, p *Poller) ([]string, bool) {
	t.Helper()
	batch, err := p.Poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range batch.Entries {
		ids = append(ids, entry.ID)
	}
	return ids, batch.Missed
}

func newTestPoller(f *fakeFetcher) (*Poller, *time.Time) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	p := NewPoller(f, "service:api", 5*time.Minute, DefaultInterval)
	p.now = func() time.Time { return now }
	return p, &now
}

func TestPollReturnsEachLogOnce(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("", "b", "a"), page("", "c", "b", "a")}}
	p, now := newTestPoller(f)
	if ids, _ := poll(t, p); !slices.Equal(ids, []string{"b", "a"}) {
		t.Errorf("first poll: %v", ids)
	}
	*now = now.Add(4 * time.Second)
	if ids, missed := poll(t, p); !slices.Equal(ids, []string{"c"}) || missed {
		t.Errorf("second poll: %v missed=%v", ids, missed)
	}
	if f.queries[0].From != "now-300s" || f.queries[1].From != "now-34s" || f.queries[0].Query != "service:api" {
		t.Errorf("queries: %+v", f.queries)
	}
}

func TestPollFollowsPagesUpToTheBudget(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("")}}
	p, _ := newTestPoller(f)
	poll(t, p)
	f.pages = []*api.LogsResult{page("1", "f", "e"), page("2", "e", "d"), page("3", "c"), page("4", "b")}
	ids, missed := poll(t, p)
	if !slices.Equal(ids, []string{"f", "e", "d", "c"}) || !missed {
		t.Errorf("got %v missed=%v", ids, missed)
	}
	if got := f.queries[3].Cursor; got != "2" {
		t.Errorf("cursor = %q", got)
	}
}

func TestPollThatReachesKnownLogsMissesNothing(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("", "a")}}
	p, _ := newTestPoller(f)
	poll(t, p)
	f.pages = []*api.LogsResult{page("1", "e"), page("2", "d"), page("3", "c", "a")}
	if ids, missed := poll(t, p); !slices.Equal(ids, []string{"e", "d", "c"}) || missed {
		t.Errorf("got %v missed=%v", ids, missed)
	}
}

func TestPollFindsLateLogsBehindKnownOnes(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("1", "d", "c"), page("", "a")}}
	p, _ := newTestPoller(f)
	poll(t, p)
	f.pages = []*api.LogsResult{page("1", "d", "c"), page("", "b", "a")}
	if ids, missed := poll(t, p); !slices.Equal(ids, []string{"b"}) || missed {
		t.Errorf("got %v missed=%v", ids, missed)
	}
}

func TestFirstPollDoesNotReportOlderLogsAsMissed(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("1", "c"), page("2", "b"), page("3", "a")}}
	p, _ := newTestPoller(f)
	if ids, missed := poll(t, p); len(ids) != 3 || missed {
		t.Errorf("got %v missed=%v", ids, missed)
	}
}

func TestFailedPollIsCoveredByTheNextOne(t *testing.T) {
	f := &fakeFetcher{}
	p, now := newTestPoller(f)
	poll(t, p)
	*now = now.Add(time.Minute)
	f.err = errors.New("offline")
	if _, err := p.Poll(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	f.err = nil
	*now = now.Add(time.Minute)
	poll(t, p)
	if got := f.queries[2].From; got != "now-150s" {
		t.Errorf("from = %q", got)
	}
}

func TestLongGapIsCappedAndReported(t *testing.T) {
	f := &fakeFetcher{pages: []*api.LogsResult{page("", "a")}}
	p, now := newTestPoller(f)
	poll(t, p)
	*now = now.Add(3 * time.Hour)
	if _, missed := poll(t, p); !missed {
		t.Error("expected missed logs after a long gap")
	}
	if f.queries[1].From != "now-3600s" {
		t.Errorf("from = %q", f.queries[1].From)
	}
	*now = now.Add(2 * time.Hour)
	poll(t, p)
	if len(p.seen) != 0 {
		t.Errorf("old IDs kept: %v", p.seen)
	}
}

func TestRetryable(t *testing.T) {
	tests := map[string]struct {
		err  error
		want bool
	}{
		"network":      {errors.New("offline"), true},
		"canceled":     {context.Canceled, false},
		"rate limited": {&api.APIError{Status: 429}, true},
		"unavailable":  {&api.APIError{Status: 503}, true},
		"forbidden":    {&api.APIError{Status: 403}, false},
		"bad query":    {&api.APIError{Status: 400}, false},
	}
	for name, tt := range tests {
		if got := Retryable(tt.err); got != tt.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestRetryDelay(t *testing.T) {
	err := errors.New("offline")
	for failures, want := range map[int]time.Duration{1: 4 * time.Second, 2: 8 * time.Second, 3: 16 * time.Second, 20: time.Minute} {
		if got := RetryDelay(err, 4*time.Second, failures); got != want {
			t.Errorf("%d failures: got %s, want %s", failures, got, want)
		}
	}
	if got := RetryDelay(&api.APIError{Status: 429, RetryAfter: 9 * time.Second}, time.Second, 1); got != 9*time.Second {
		t.Errorf("Retry-After ignored: %s", got)
	}
	if got := RetryDelay(err, 2*time.Minute, 3); got != 2*time.Minute {
		t.Errorf("shorter than the interval: %s", got)
	}
}
