package logquery

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/rootlyhq/rootly-cli/internal/config"
)

func TestField(t *testing.T) {
	tests := []struct {
		values []string
		want   string
	}{
		{nil, ""}, {[]string{""}, ""}, {[]string{"api"}, "service:api"}, {[]string{"a", "b"}, "service:(a OR b)"},
		{[]string{`my "api"`}, `service:"my \"api\""`}, {[]string{"a:b"}, `service:"a:b"`},
	}
	for _, tt := range tests {
		if got := Field("service", tt.values...); got != tt.want {
			t.Errorf("%v: got %s, want %s", tt.values, got, tt.want)
		}
	}
}

func TestSplit(t *testing.T) {
	query := `service:(a OR b)  "two words" @k:"say \" hi" last`
	want := []string{"service:(a OR b)", `"two words"`, `@k:"say \" hi"`, "last"}
	if got := Split(query); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if rest, last := SplitLast("a b c"); rest != "a b" || last != "c" {
		t.Errorf("got %q and %q", rest, last)
	}
	if rest, last := SplitLast(""); rest != "" || last != "" {
		t.Error("an empty query has clauses")
	}
}

func TestKeepAndExclude(t *testing.T) {
	query := "timeout service:(a OR b) -service:c severity:error"
	if got := Keep(query, "service", "api"); got != "timeout severity:error service:api" {
		t.Errorf("Keep: %s", got)
	}
	if got := Exclude(query, "service", "a"); got != query+" -service:a" {
		t.Errorf("Exclude: %s", got)
	}
	if got := Exclude("service:a x", "service", "a"); got != "x -service:a" {
		t.Errorf("Exclude keeps the opposite filter: %s", got)
	}
}

func TestText(t *testing.T) {
	got := Text(`service:api time* -cron "say \"hi\"" -"no" *`)
	if !slices.Equal(got, []string{"time", `say "hi"`}) {
		t.Errorf("got %q", got)
	}
}

func TestSavedQueries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := Save("errors", "severity:error"); err != nil {
		t.Fatal(err)
	}
	if err := Save("api-errors", "@errors service:api"); err != nil {
		t.Fatal(err)
	}
	got, err := Expand("@api-errors @http.status:502 timeout")
	if err != nil || got != "severity:error service:api @http.status:502 timeout" {
		t.Errorf("got %q, %v", got, err)
	}
	for name, query := range map[string]string{"bad name": "x", "empty": " ", "unknown": "@nope"} {
		if Save(name, query) == nil {
			t.Errorf("saved %q as %q", query, name)
		}
	}
	if err := Delete("errors"); err != nil {
		t.Error(err)
	}
	if Delete("errors") == nil {
		t.Error("deleted a query twice")
	}
	if _, err := Expand("@errors"); err == nil {
		t.Error("expanded a deleted query")
	}

	if err := os.WriteFile(filepath.Join(config.Dir(), savedFile), []byte("- broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Expand("@errors"); err == nil {
		t.Error("ignored a broken file")
	}
	if Save("a", "b") == nil || Delete("a") == nil {
		t.Error("overwrote a broken file")
	}
}
