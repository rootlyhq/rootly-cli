package browser

import (
	"context"
	"testing"
)

func TestCommand(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "open", "linux": "xdg-open", "windows": "rundll32"} {
		name, args, err := command(goos, "https://rootly.com")
		if err != nil || name != want || args[len(args)-1] != "https://rootly.com" {
			t.Errorf("command(%q) = %q %v, %v", goos, name, args, err)
		}
	}
	if _, _, err := command("plan9", "https://rootly.com"); err == nil {
		t.Error("expected an error on an unsupported platform")
	}
}

func TestOpenReportsMissingLauncher(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := Open(context.Background(), "https://rootly.com"); err == nil {
		t.Error("expected an error when no launcher is installed")
	}
}
