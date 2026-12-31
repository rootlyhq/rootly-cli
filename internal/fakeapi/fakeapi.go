// Package fakeapi is an in-memory stand-in for the Rootly Observability API, for tests.
package fakeapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Log is one stored log.
type Log struct {
	Time     time.Time
	Service  string
	Severity string
	Body     string
}

// Server stores logs and answers the logs, counts and patterns endpoints.
// Queries support service:value, severity:value and plain words; all must match.
type Server struct {
	// Token is the only accepted API key.
	Token string

	mu      sync.Mutex
	logs    []Log
	failure *failure
	flags   map[string]bool
}

type failure struct {
	status      int
	code, title string
}

type object map[string]any

// Add stores logs. Add them in time order.
func (s *Server) Add(logs ...Log) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, logs...)
}

// SetFlags sets the feature flags of the user. With nil, the API sends none, like older servers.
func (s *Server) SetFlags(flags map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flags = flags
}

// Fail makes every Observability request return an API error. A status of 0 restores normal answers.
func (s *Server) Fail(status int, code, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failure = nil
	if status != 0 {
		s.failure = &failure{status, code, title}
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil && r.URL.Path != "/v1/users/me" {
		writeError(w, s.failure.status, s.failure.code, s.failure.title)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		writeError(w, http.StatusUnauthorized, "", "Invalid token")
		return
	}
	from, err := parseTime(r.URL.Query().Get("filter[from]"), "now-1h")
	to, toErr := parseTime(r.URL.Query().Get("filter[to]"), "now-0s")
	if err != nil || toErr != nil {
		writeError(w, http.StatusBadRequest, "invalid_range", "Invalid time range.")
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("page[size]"))
	if size < 1 {
		size = 25
	}
	matches := s.search(r.URL.Query().Get("filter[query]"), from, to)

	switch r.URL.Path {
	case "/v1/users/me":
		attributes := object{}
		if s.flags != nil {
			attributes["feature_flags"] = s.flags
		}
		write(w, http.StatusOK, object{"data": object{"type": "users", "attributes": attributes}})
	case "/v1/observability/logs":
		start, _ := strconv.Atoi(r.URL.Query().Get("page[cursor]"))
		writeLogs(w, matches, start, size)
	case "/v1/observability/logs/counts":
		writeCounts(w, matches, r.URL.Query().Get("group_by"), size)
	case "/v1/observability/patterns":
		writePatterns(w, matches, size)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Not found")
	}
}

type match struct {
	id int
	Log
}

// search returns the matching logs, newest first.
func (s *Server) search(query string, from, to time.Time) []match {
	var matches []match
	for id := len(s.logs) - 1; id >= 0; id-- {
		log := s.logs[id]
		if !log.Time.Before(from) && log.Time.Before(to) && matchesQuery(log, query) {
			matches = append(matches, match{id, log})
		}
	}
	return matches
}

func matchesQuery(log Log, query string) bool {
	for _, term := range strings.Fields(query) {
		field, value, _ := strings.Cut(term, ":")
		switch field {
		case "service":
			if log.Service != value {
				return false
			}
		case "severity":
			if log.Severity != value {
				return false
			}
		default:
			if !strings.Contains(log.Body, term) {
				return false
			}
		}
	}
	return true
}

func parseTime(value, fallback string) (time.Time, error) {
	if value == "" {
		value = fallback
	}
	if ago, ok := strings.CutPrefix(value, "now-"); ok {
		duration, err := time.ParseDuration(ago)
		return time.Now().Add(-duration), err
	}
	return time.Parse(time.RFC3339, value)
}

func writeLogs(w http.ResponseWriter, matches []match, start, size int) {
	start = min(max(start, 0), len(matches))
	end := min(start+size, len(matches))
	data := make([]object, 0, end-start)
	for _, m := range matches[start:end] {
		data = append(data, object{"id": fmt.Sprintf("log-%d", m.id), "type": "observability_logs", "attributes": object{
			"timestamp": m.Time.UTC().Format(time.RFC3339Nano), "service": m.Service, "severity": m.Severity, "body": m.Body,
		}})
	}
	page := object{"next_cursor": nil}
	if end < len(matches) {
		page["next_cursor"] = strconv.Itoa(end)
	}
	write(w, http.StatusOK, object{"data": data, "meta": object{"page": page}})
}

func writeCounts(w http.ResponseWriter, matches []match, field string, size int) {
	groups := group(matches, func(m match) string {
		if field == "severity" {
			return m.Severity
		}
		return m.Service
	})
	data := []object{}
	for _, g := range groups[:min(size, len(groups))] {
		data = append(data, object{"id": g.key, "type": "observability_log_counts", "attributes": object{"value": g.key, "count": g.count}})
	}
	write(w, http.StatusOK, object{"data": data, "meta": object{"total": len(matches), "truncated": len(groups) > size}})
}

func writePatterns(w http.ResponseWriter, matches []match, size int) {
	groups := group(matches, func(m match) string { return m.Body })
	data := []object{}
	for _, g := range groups[:min(size, len(groups))] {
		data = append(data, object{"id": g.key, "type": "observability_log_patterns", "attributes": object{
			"service": g.first.Service, "template": g.key, "total": g.count,
			"max_severity": g.first.Severity, "logs_query": "service:" + g.first.Service,
		}})
	}
	write(w, http.StatusOK, object{"data": data, "meta": object{"truncated": len(groups) > size}})
}

type logGroup struct {
	key   string
	count int
	first match
}

// group counts the logs that share a key, most frequent first.
func group(matches []match, key func(match) string) []logGroup {
	var groups []logGroup
	for _, m := range matches {
		index := slices.IndexFunc(groups, func(g logGroup) bool { return g.key == key(m) })
		if index < 0 {
			index = len(groups)
			groups = append(groups, logGroup{key: key(m), first: m})
		}
		groups[index].count++
	}
	slices.SortStableFunc(groups, func(a, b logGroup) int { return cmp.Compare(b.count, a.count) })
	return groups
}

func writeError(w http.ResponseWriter, status int, code, title string) {
	write(w, status, object{"errors": []object{{"status": strconv.Itoa(status), "code": code, "title": title}}})
}

func write(w http.ResponseWriter, status int, body object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
