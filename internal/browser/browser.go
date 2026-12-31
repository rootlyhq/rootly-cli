// Package browser opens URLs in the user's default web browser.
package browser

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

// Open opens url in the default browser without waiting for it to close.
func Open(ctx context.Context, url string) error {
	name, args, err := command(runtime.GOOS, url)
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, name, args...).Start()
}

func command(goos, url string) (name string, args []string, err error) {
	switch goos {
	case "darwin":
		return "open", []string{url}, nil
	case "linux":
		return "xdg-open", []string{url}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}, nil
	default:
		return "", nil, fmt.Errorf("unsupported platform")
	}
}
