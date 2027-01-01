// Package clipboard copies text to the system clipboard.
package clipboard

import (
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
)

var writeAll = clipboard.WriteAll

// Copy copies text with the system's clipboard tool, and also through the terminal,
// which reaches the user's own computer over SSH.
func Copy(text string) tea.Cmd {
	return tea.Batch(tea.SetClipboard(text), func() tea.Msg {
		_ = writeAll(text)
		return nil
	})
}
