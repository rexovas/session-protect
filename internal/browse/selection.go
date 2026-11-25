package browse

import (
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Mouse selection. The explorer reports mouse events (for the scroll
// wheel), which stops the terminal from selecting text itself, so it
// selects in-app: drag to highlight, release to copy to the clipboard —
// as Claude Code does. Holding Option (iTerm) still gives the terminal's
// own selection.

// point is a screen cell.
type point struct{ x, y int }

// selection is the drag in progress or the last one, kept highlighted
// until the next click or key.
type selection struct {
	active   bool
	dragging bool
	from, to point
}

// screenCache holds the last frame's lines, shared across model copies so
// a selection can be read back as text after it is drawn.
type screenCache struct{ lines []string }

// reverse video, written directly so a selection shows whatever colour
// profile the terminal reports
const selectOn, selectOff = "\x1b[7m", "\x1b[27m"

// ordered returns the selection's ends in reading order.
func (s selection) ordered() (point, point) {
	a, b := s.from, s.to
	if b.y < a.y || b.y == a.y && b.x < a.x {
		a, b = b, a
	}
	return a, b
}

// span is the column range [left, right) the selection covers on row y of
// a width-wide screen, or ok false.
func (s selection) span(y, width int) (int, int, bool) {
	if !s.active {
		return 0, 0, false
	}
	a, b := s.ordered()
	if y < a.y || y > b.y {
		return 0, 0, false
	}
	left, right := 0, width
	if y == a.y {
		left = a.x
	}
	if y == b.y {
		right = b.x + 1
	}
	if right <= left {
		return 0, 0, false
	}
	return left, right, true
}

// highlight draws the selection over a rendered frame and caches the
// frame's lines for copying.
func (m model) highlight(frame string) string {
	lines := strings.Split(frame, "\n")
	if m.screen != nil {
		m.screen.lines = lines
	}
	if !m.sel.active {
		return frame
	}
	out := make([]string, len(lines))
	for y, line := range lines {
		left, right, ok := m.sel.span(y, max(m.width, ansi.StringWidth(line)))
		width := ansi.StringWidth(line)
		if !ok || left >= width {
			out[y] = line
			continue
		}
		right = min(right, width)
		out[y] = ansi.Cut(line, 0, left) +
			selectOn + ansi.Strip(ansi.Cut(line, left, right)) + selectOff +
			ansi.Cut(line, right, width)
	}
	return strings.Join(out, "\n")
}

// selectedText is the plain text under the selection: whole lines in
// between, trailing padding trimmed.
func (m model) selectedText() string {
	if m.screen == nil || !m.sel.active {
		return ""
	}
	var rows []string
	for y, line := range m.screen.lines {
		left, right, ok := m.sel.span(y, max(m.width, ansi.StringWidth(line)))
		if !ok {
			continue
		}
		rows = append(rows, strings.TrimRight(ansi.Strip(ansi.Cut(line, left, right)), " "))
	}
	return strings.TrimRight(strings.Join(rows, "\n"), "\n")
}

// handleMouseSelect turns left-button drags into a selection and copies it
// on release. It reports whether it handled the event.
func (m model) handleMouseSelect(msg tea.MouseMsg) (model, bool) {
	if msg.Button != tea.MouseButtonLeft && !(msg.Action == tea.MouseActionMotion && m.sel.dragging) {
		return m, false
	}
	at := point{msg.X, msg.Y}
	switch msg.Action {
	case tea.MouseActionPress:
		m.sel = selection{dragging: true, from: at, to: at}
	case tea.MouseActionMotion:
		if m.sel.dragging {
			m.sel.to = at
			m.sel.active = m.sel.from != m.sel.to
		}
	case tea.MouseActionRelease:
		if !m.sel.dragging {
			return m, true
		}
		m.sel.to, m.sel.dragging = at, false
		m.sel.active = m.sel.from != m.sel.to
		if text := m.selectedText(); m.sel.active && text != "" {
			if err := copyToClipboard(text); err != nil {
				m.notice, m.noticeErr = "couldn't copy: "+err.Error(), true
			} else {
				m.notice, m.noticeErr = "copied "+describeCopy(text), false
			}
		}
	}
	return m, true
}

func describeCopy(text string) string {
	if lines := strings.Count(text, "\n") + 1; lines > 1 {
		return strconv.Itoa(lines) + " lines"
	}
	return strconv.Itoa(len([]rune(text))) + " characters"
}

// copyToClipboard puts text on the system clipboard with the platform's
// tool; seamed for tests.
var copyToClipboard = func(text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("clip")
	default:
		for _, candidate := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}} {
			if _, err := exec.LookPath(candidate[0]); err == nil {
				cmd = exec.Command(candidate[0], candidate[1:]...)
				break
			}
		}
	}
	if cmd == nil {
		return errors.New("no clipboard tool found (install wl-copy, xclip or xsel)")
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
