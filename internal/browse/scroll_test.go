package browse

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Scrolling past the top of a partly loaded transcript loads earlier
// messages and keeps the view where it was (it used to jump back to the
// bottom); g jumps to the very start, G back to the newest line.
func TestTranscriptScrollKeepsPlaceAndJumps(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "s.jsonl")
	var b strings.Builder
	for i := 0; i < 1200; i++ {
		fmt.Fprintf(&b, `{"type":"user","message":{"role":"user","content":"message number %04d"}}`+"\n", i)
	}
	writeFile(t, path, b.String())
	session := Session{ID: "s", Target: "claude", Title: "long", State: "OK", SourcePath: path}

	m := model{width: 100, height: 30, screen: &screenCache{}}
	m.detail = &session
	m.tailKeep = transcriptKeep
	m.detailData = LoadDetailKeep(session, m.tailKeep)
	m.detailTab = 2
	m.buildTailLines()
	if m.detailData.TranscriptTotal <= len(m.detailData.Transcript) {
		t.Fatalf("test transcript isn't truncated: %d of %d", len(m.detailData.Transcript), m.detailData.TranscriptTotal)
	}
	key := func(k string) {
		var msg tea.KeyMsg
		switch k {
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		next, _ := m.Update(msg)
		m = next.(model)
	}
	topOfLoaded := max(0, len(m.tailLines)-3)
	m.tailOffset = topOfLoaded
	before := len(m.tailLines)
	key("up") // past the top: loads more
	if len(m.tailLines) <= before {
		t.Fatal("scrolling past the top didn't load earlier messages")
	}
	if m.tailOffset != topOfLoaded+1 {
		t.Fatalf("view jumped: offset %d, want %d (just past where it was)", m.tailOffset, topOfLoaded+1)
	}

	key("g")
	if len(m.detailData.Transcript) != m.detailData.TranscriptTotal || m.tailOffset != max(0, len(m.tailLines)-3) {
		t.Fatalf("g didn't reach the start: %d/%d loaded, offset %d of %d", len(m.detailData.Transcript), m.detailData.TranscriptTotal, m.tailOffset, len(m.tailLines))
	}
	if !strings.Contains(m.View(), "message number 0000") {
		t.Error("the first message isn't on screen after g")
	}
	key("G")
	if m.tailOffset != 0 || !strings.Contains(m.View(), "message number 1199") {
		t.Fatal("G didn't return to the newest line")
	}
}
