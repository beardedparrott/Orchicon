package screenkit

// clipboard.go — the ONE clipboard write path shared by every surface.
//
// OSC 52 is written straight to the terminal: it is a control sequence that paints
// nothing, so it cannot disturb the frame the renderer is managing. Screens that
// cannot import package tui (the import cycle) go through here instead.

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// ClipboardCmd puts text on the system clipboard via an OSC 52 escape sequence.
func ClipboardCmd(text string) tea.Cmd {
	return func() tea.Msg {
		fmt.Fprint(os.Stdout, ansi.SetSystemClipboard(text))
		return nil
	}
}
