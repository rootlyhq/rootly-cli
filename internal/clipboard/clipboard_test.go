package clipboard

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestCopy(t *testing.T) {
	original := writeAll
	defer func() { writeAll = original }()
	var native string
	writeAll = func(text string) error { native = text; return nil }

	batch, ok := Copy("hello")().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("got %v", batch)
	}
	for _, cmd := range batch {
		cmd()
	}
	if native != "hello" {
		t.Errorf("copied %q", native)
	}
}
