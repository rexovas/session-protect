package browse

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Dragging selects text in-app and releasing copies it; the selection is
// highlighted until a key is pressed, and the wheel still scrolls.
func TestDragSelectsAndCopies(t *testing.T) {
	var copied string
	saved := copyToClipboard
	copyToClipboard = func(text string) error { copied = text; return nil }
	t.Cleanup(func() { copyToClipboard = saved })

	m := model{width: 100, height: 30, root: "/p", screen: &screenCache{},
		projects: []*Project{{Path: "/p", Sessions: []Session{
			{ID: "11111111-aaaa", Target: "claude", CustomName: "FIRST-SESSION", State: "OK"},
			{ID: "22222222-bbbb", Target: "claude", CustomName: "SECOND-SESSION", State: "OK"},
		}}}}
	m.rebuild()
	frame := m.View()
	row := -1
	for y, line := range m.screen.lines {
		if strings.Contains(line, "FIRST-SESSION") {
			row = y
		}
	}
	if row < 0 {
		t.Fatalf("session row not on screen:\n%s", frame)
	}
	plain := ansi.Strip(m.screen.lines[row])
	col := ansi.StringWidth(plain[:strings.Index(plain, "FIRST-SESSION")])

	send := func(msg tea.MouseMsg) {
		next, _ := m.Update(msg)
		m = next.(model)
	}
	send(tea.MouseMsg{X: col, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	send(tea.MouseMsg{X: col + 6, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	if !strings.Contains(m.View(), "\x1b[7m") {
		t.Error("the drag isn't highlighted")
	}
	send(tea.MouseMsg{X: col + 12, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if copied != "FIRST-SESSION" || !strings.Contains(m.notice, "copied 13 characters") {
		t.Fatalf("copied %q, notice %q", copied, m.notice)
	}

	// A key clears the selection; a plain click selects nothing.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = next.(model)
	if m.sel.active {
		t.Error("a key didn't clear the selection")
	}
	copied = ""
	send(tea.MouseMsg{X: 2, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	send(tea.MouseMsg{X: 2, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if copied != "" {
		t.Errorf("a click copied %q", copied)
	}

	// Multi-line drags copy whole lines between the ends.
	send(tea.MouseMsg{X: col, Y: row, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	send(tea.MouseMsg{X: col + 13, Y: row + 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if lines := strings.Split(copied, "\n"); len(lines) != 2 || !strings.HasPrefix(lines[0], "FIRST-SESSION") || !strings.Contains(lines[1], "SECOND-SESSION") {
		t.Fatalf("multi-line copy = %q", copied)
	}

	// The wheel still scrolls (not treated as a selection).
	send(tea.MouseMsg{X: 0, Y: row, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	top := m.currentCursor()
	send(tea.MouseMsg{X: 0, Y: row, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.currentCursor() == top {
		t.Error("wheel no longer scrolls")
	}
}
