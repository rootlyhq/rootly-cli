package fakeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(s *Server, token, target string) (status int, body string) {
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

func TestServer(t *testing.T) {
	s := &Server{Token: "t"}
	s.Add(
		Log{Time: time.Now().Add(-2 * time.Hour), Service: "old", Severity: "info", Body: "old"},
		Log{Time: time.Now(), Service: "api", Severity: "error", Body: "boom"},
		Log{Time: time.Now(), Service: "web", Severity: "info", Body: "fine"},
	)
	tests := []struct {
		token, path string
		status      int
		want, not   string
	}{
		{"t", "/v1/observability/logs", 200, "boom", "old"},
		{"t", "/v1/observability/logs?page[size]=1", 200, `"next_cursor":"1"`, "boom"},
		{"t", "/v1/observability/logs?page[cursor]=99", 200, `"data":[]`, "boom"},
		{"t", "/v1/observability/logs?filter[query]=service:api+boom", 200, "boom", "fine"},
		{"t", "/v1/observability/logs?filter[query]=severity:info", 200, "fine", "boom"},
		{"t", "/v1/observability/logs?filter[query]=missing", 200, `"data":[]`, "boom"},
		{"t", "/v1/observability/logs?filter[from]=2020-01-01T00:00:00Z", 200, "old", "error\":"},
		{"t", "/v1/observability/logs?filter[from]=never", 400, "invalid_range", "boom"},
		{"t", "/v1/observability/logs/counts?group_by=severity&page[size]=1", 200, `"truncated":true`, "boom"},
		{"t", "/v1/observability/logs/counts", 200, `"value":"api"`, "boom"},
		{"t", "/v1/observability/patterns", 200, `"template":"boom"`, "old"},
		{"t", "/v1/observability/logs?filter[from]=2020-01-01T00:00:00Z&filter[to]=now-1h", 200, "old", "boom"},
		{"t", "/v1/observability/logs?filter[to]=never", 400, "invalid_range", "boom"},
		{"t", "/v1/users/me", 200, `"users"`, "feature_flags"},
		{"t", "/v1/other", 404, "not_found", "boom"},
		{"wrong", "/v1/observability/logs", 401, "Invalid token", "boom"},
	}
	for _, tt := range tests {
		status, body := get(s, tt.token, tt.path)
		if status != tt.status || !strings.Contains(body, tt.want) || strings.Contains(body, tt.not) {
			t.Errorf("%s: %d %s", tt.path, status, body)
		}
	}

	s.SetFlags(map[string]bool{"x": true})
	if _, body := get(s, "t", "/v1/users/me"); !strings.Contains(body, `"x":true`) {
		t.Errorf("flags missing: %s", body)
	}

	s.Fail(503, "unavailable", "Down")
	if status, body := get(s, "t", "/v1/observability/logs"); status != 503 || !strings.Contains(body, "Down") {
		t.Errorf("%d %s", status, body)
	}
	s.Fail(0, "", "")
	if status, _ := get(s, "t", "/v1/observability/logs"); status != 200 {
		t.Errorf("still failing: %d", status)
	}
}
