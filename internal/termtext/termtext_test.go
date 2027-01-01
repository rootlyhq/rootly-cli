package termtext

import "testing"

func TestClean(t *testing.T) {
	tests := map[string]string{
		"plain":                             "plain",
		"\x1b[31mred\x1b[0m":                "red",
		"\x1b]0;owned\x07title":             "title",
		"\x1b]8;;http://evil\x07link":       "link",
		"a\tb\r\nc":                         "a b\nc",
		"bell\a and backspace\b":            "bell and backspace",
		"right\u202eto\u202cleft\u200bzero": "righttoleftzero",
	}
	for input, want := range tests {
		if got := Clean(input); got != want {
			t.Errorf("Clean(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestLine(t *testing.T) {
	if got := Line("  first\n\tsecond  third "); got != "first second third" {
		t.Errorf("Line() = %q", got)
	}
}
