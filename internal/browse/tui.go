package browse

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"

	"github.com/rexovas/session-protect/internal/assist"
	"github.com/rexovas/session-protect/internal/audit"
	"github.com/rexovas/session-protect/internal/backup"
	"github.com/rexovas/session-protect/internal/config"
	"github.com/rexovas/session-protect/internal/focus"
	"github.com/rexovas/session-protect/internal/human"
	"github.com/rexovas/session-protect/internal/rescue"
	"github.com/rexovas/session-protect/internal/targets"
	"github.com/rexovas/session-protect/internal/transplant"
	"github.com/rexovas/session-protect/internal/update"
	"github.com/rexovas/session-protect/internal/version"
)

var (
	styleHeader   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#5A56E0", Dark: "#7D79F6"})
	styleDim      = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#999999", Dark: "#666666"})
	styleCursor   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#111111", Dark: "#FFFFFF"}).Background(lipgloss.AdaptiveColor{Light: "#E8E8FF", Dark: "#333355"})
	styleOK       = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#0A8754", Dark: "#3DDC97"})
	styleActive   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#9A7B0A", Dark: "#FFD700"})
	styleStale    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#C05621", Dark: "#FFA657"})
	styleUnbacked = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#C0392B", Dark: "#FF6B6B"})
	styleRecover  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#8E44AD", Dark: "#C39BD3"})
	styleFooter   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#666666", Dark: "#999999"})
	styleUserMsg  = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#E8E8E8", Dark: "#262626"}).Foreground(lipgloss.AdaptiveColor{Light: "#111111", Dark: "#E6E6E6"})
	styleBold     = lipgloss.NewStyle().Bold(true)
	styleAccount  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#0B7285", Dark: "#66D9E8"})
)

type model struct {
	cfg      config.Config
	projects []*Project

	start string   // where the shell launched us
	root  string   // directory currently viewed
	trail []string // roots we descended through, for going back up

	folders []Folder
	here    *Project  // project whose sessions live exactly at root
	visible []Session // here's sessions, filtered by the lost toggle

	// expandAll renders every folder's subtree indented in place; one
	// toggle for the whole view rather than per-folder state.
	expandAll bool

	// The f facet filter: multi-select states/agents/models plus a
	// modified-time window, applied to session panes alongside the query.
	showFilter   bool
	filterItems  []filterItem
	filterCursor int
	fStates      map[string]bool
	fAgents      map[string]bool
	fModels      map[string]bool
	fHomes       map[string]bool // claude home labels (ACCOUNT)
	fWindow      time.Duration   // 0 = any

	// homes are the claude homes (accounts) sessions come from; ownIndex
	// is folder ownership from the current scan (rebuilt with the view).
	homes    []targets.ClaudeHome
	ownIndex sessionIndex

	// query filters the current pane: the folder tree prunes to matching
	// branches (auto-expanded down to each match), session panes to
	// matching names/titles/ids. searching is true while / input is live.
	query     string
	searching bool

	// Transplant (t) is a two-stage page: type a target dir, enter plans,
	// enter again applies. tab toggles move/copy. Session scope from
	// session panes, project scope from folder rows.
	showTransplant bool
	tpSessionID    string // "" = project scope
	tpSource       string // source label (id or project path)
	tpProject      string
	tpInput        string
	tpCopy         bool
	tpPlan         *transplant.Plan
	tpBusy         bool

	// AI find (ctrl+g) is its own page: a free-text prompt that queries
	// on enter; ←/→ pick the answering model. askInput persists so a
	// follow-up refines the last ask.
	showAsk    bool
	askInput   string
	askModels  []assist.ModelOption
	askHistory []askHistoryEntry // prior searches with saved results, most recent first
	hitsCached time.Time         // when ask results were saved; zero = fresh model run
	spinFrame  int               // busy-spinner animation frame
	askHistSel int               // -1 = composing; otherwise index into askHistory
	askDraft   string            // in-progress text stashed while browsing history
	askModel   int

	// Content search (ctrl+s on a query) counts transcript hits per
	// session under the current root and shows them as their own pane.
	// AI find results reuse the pane with hitsMode "ask": ranked
	// matches whose snippet line is the model's reasoning.
	showHits      bool
	hitsBusy      bool
	hitsMode      string // "hits" | "ask"
	hitsNote      string // backend (ranker) name for ask results
	hitsRetrieval string // embedder name when semantic retrieval was used
	hitsQuery     string
	hits          []Hit
	hCursor       int
	hOffset       int

	// showLost reveals sessions known only from prompt history. Hidden by
	// default so losses don't crowd the living sessions.
	showLost bool

	// One pane is visible at a time; tab switches folders/sessions and
	// ctrl+a opens the recursive all-sessions pane. Each pane keeps its
	// own cursor so switching does not lose the user's place.
	showSessions bool
	showAll      bool
	allSessions  []Session
	detail       *Session
	detailData   Detail
	detailTab    int // 0 overview · 1 usage · 2 tail
	tailKeep     int // transcript window; grows when scrolling past the top
	tailLines    []string
	tailWidth    int
	tailOffset   int // lines scrolled up from the bottom
	// The menu pane collapses the non-navigation views behind one key:
	// tab-switchable stats / activity (audit log, newest first) / keys.
	showMenu bool
	menuTab  int // 0 stats · 1 activity · 2 keys
	// Session groups (virtual, cross-project; a view, never a move).
	showGroups        bool
	groups            []Group
	gCursor           int             // group-list cursor
	groupOpen         *Group          // the group currently scoped into the browser (nil = not scoped)
	fullProjects      []*Project      // saved full project set while a group is scoped
	scopeRoot         string          // browser root of the active group scope
	confirmDelGroup   *Group          // group awaiting delete confirmation
	xfer              *xferState      // account transfer dialog (A)
	groupNaming       string          // "" | new | snapshot | addnew
	groupInput        string          // name being typed
	addIDs            []string        // session ids awaiting a group choice (1 hovered, or many selected)
	addLabel          string          // picker label for the pending add
	agCursor          int             // add-to-group picker cursor
	selected          map[string]bool // multi-select set in the session pane
	selectMode        bool            // explicit multi-select mode (v)
	groupShowArchived bool            // reveal archived members in the open group
	weeklyCollapsed   bool            // groups page: weekly section folded away
	confirmResumeAll  *Group          // resume-all confirmation
	confirmResumeSel  []Session       // resume-selected confirmation (select mode)
	saveAsIDs         []string        // group membership being saved under a new name
	mergeSource       *Group          // group being merged into another
	mgCursor          int             // merge-target picker cursor
	stats             *Stats
	activity          []audit.Entry
	actOffset         int

	// confirmRestore holds the recoverable session awaiting a y/enter before
	// its backup copy is written back into the live tree; confirmResume
	// holds a closed session awaiting confirmation before a new terminal
	// window spawns to resume it; notice is the one-line outcome shown
	// until the next keypress.
	confirmRestore *Session
	confirmResume  *Session
	confirmRescue  *Session // a ✕ lost session offered export/rebuild
	rebuildChoice  *Session // rescued original with several rebuilds: pick which to resume
	rescueHow      bool     // rescue dialog page 2: mechanical rebuild vs rebuild with AI
	resumeHeading  string   // overrides the resume dialog title (rebuild-complete flow)
	// Folder-level bulk rescue: r on a folder row rescues that folder's
	// DIRECT lost sessions (never nested — the subtree is off limits) in
	// parallel, all into one chosen destination.
	confirmBulk *bulkRescue // the bulk dialog is open
	bulkTargets []Session   // the direct lost sessions being bulk-rescued (nil = single mode)
	bulkFolder  string      // folder display name, for headings
	bulkBusy    bool        // parallel rescue in flight
	// Semantic index (opt-in): built on request with live progress.
	confirmIndex  bool
	indexBusy     bool
	indexProg     *indexProgress
	semanticCount int    // sessions in the built index (0 = off), read when the ask page opens
	semanticModel string // embedder of the built index
	// The AI-rebuild stage: model choice (opus-first) before synthesis.
	rescueAI      *Session
	rescueModels  []assist.ModelOption
	rescueModel   int
	rescueBusy    bool
	rescueQuitArm bool     // one ctrl+c seen during synthesis; next one quits
	rescueDest    *Session // destination stage between choosing a rescue action and running it
	rescueAction  string   // export | rebuild | rebuild-ai
	rescueInput   string   // current directory of the destination picker (~ form)
	rescueCursor  int      // highlighted row in the picker list
	rescueNaming  bool     // typing a new folder name
	rescueName    string   // the name being typed
	rescueMode    string   // "" browsing | "filter" (/) | "jump" (~) — what typed text means
	rescueFilter  string   // the typed filter or jump text
	rescueDir     string   // resolved destination carried into the AI model stage
	confirmSel    int      // dialog button index; always starts on Cancel

	// A newer release triggers a launch-time offer; accepting swaps the
	// binary and relaunches into it.
	updateOffer string // version tag, "" when none
	updateBusy  bool
	updateBrew  bool // running binary is Homebrew-managed: route to brew upgrade
	// updateDeclined is the version the user answered "Later" to; it is not
	// offered again this session (a newer one still is).
	updateDeclined  string
	lastUpdateCheck time.Time // when the release check last ran
	// execOnExit replaces this process after the TUI closes: the updated
	// binary after a self-update, or the agent itself when resuming a
	// session in the current terminal.
	execOnExit []string
	notice     string
	noticeErr  bool

	sel     selection    // mouse selection (drag to copy)
	screen  *screenCache // last frame, for reading a selection back
	fCursor int
	fOffset int
	sCursor int
	sOffset int
	aCursor int
	aOffset int

	scanning bool      // a background rescan is in flight
	lastScan time.Time // when the most recent background rescan started
	blurred  bool      // the terminal reported losing focus; refresh backs off

	width  int
	height int
}

// Focus actions are indirected so tests can observe them without
// raising real windows.
var (
	focusSession = focus.Session
	spawnWindow  = focus.SpawnInNewWindow
)

// Update plumbing, seam-injected for tests. The check runs at most once
// a day and only for release-channel binaries with update.check enabled.
var (
	updateCheck  = update.ThrottledCheck
	updateApply  = update.Apply
	updateIsBrew = update.IsBrewManaged
)

// Rescue actions, seam-injected for tests.
var (
	rescueExport        = rescue.Export
	rescueReconstruct   = rescue.Reconstruct
	rescueReconstructAI = rescue.ReconstructAI
)

// Assist plumbing, seam-injected for tests.
var (
	assistModels     = assist.AvailableModels
	assistRank       = assist.RankWith
	assistEmbedModel = assist.EmbedModel
)

type rescanMsg []*Project

type hitsMsg []Hit

type updateAvailableMsg string // the newer version tag

type updateDoneMsg struct {
	path string
	err  error
}

type transplantMsg struct {
	err    error
	moved  int
	target string
	copied bool
}

type rescueAIMsg struct {
	original Session
	path     string
	dir      string

	newID string
	err   error
}

// bulkRescue holds a folder-level rescue offer: its direct lost sessions
// and how many more sit in subfolders (excluded, but named so the
// non-recursive boundary is visible).
type bulkRescue struct {
	folder    string
	path      string
	lost      []Session
	nested    int
	recovered int  // eligible-but-skipped: lost sessions already rebuilt
	claude    int  // how many of lost are claude (rebuild-eligible)
	selection bool // true = the selected-session set, not a folder
}

// indexProgress is shared between the build goroutine and the render:
// the goroutine stores counts, the overlay reads them each frame.
type indexProgress struct {
	done  atomic.Int64
	total atomic.Int64
}

// indexDoneMsg reports a finished semantic index build.
type indexDoneMsg struct {
	count int
	err   error
}

// bulkDoneMsg reports a finished parallel rescue.
type bulkDoneMsg struct {
	action  string
	ok      int
	failed  int
	skipped int
}

type askMsg struct {
	query     string
	retrieval string

	hits    []Hit
	backend string
	err     error
}

type tickMsg time.Time

// spinMsg animates the busy spinner while an AI call is in flight.
type spinMsg struct{}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func spin() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

// refreshEvery is the live-update cadence; rescans run asynchronously so
// the UI never blocks on them.
const refreshEvery = 5 * time.Second

// idleRefreshEvery is the cadence while the terminal reports it has lost
// focus: nobody is looking, so live status can lag without cost to anyone,
// and a browser left open for days stops rescanning every few seconds.
const idleRefreshEvery = time.Minute

// updateCheckEvery is how often the release check runs, both at launch
// and while the explorer stays open, so a window left open for days still
// learns about a release. The result is cached on disk and shared by every
// open window, so this bounds GitHub calls per machine, not per window.
const updateCheckEvery = 6 * time.Hour

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func newModel(cfg config.Config) model {
	projects := Scan(cfg)
	// Names and models come from a mtime-keyed cache read (no session files),
	// so the first paint shows custom names immediately instead of raw
	// first-prompt titles — which, being similarly worded, read as
	// duplicates. The async ScanNamed rescan in Init refreshes the rest.
	applyCachedNames(cfg, projects)
	start, err := os.Getwd()
	if err != nil {
		start = string(os.PathSeparator)
	}
	m := model{cfg: cfg, projects: projects, start: start, width: 100, height: 32, screen: &screenCache{}}
	m.homes = targets.Accounts()
	m.applyDefaultAccounts()
	m.root = NearestRoot(projects, start)
	m.groups = LoadGroups(cfg)
	// Init launches the first full scan; mark it in flight so the first
	// tick cannot start a second one on top of it.
	m.scanning, m.lastScan = true, time.Now()
	// Init runs the launch release check; the refresh loop repeats it.
	m.lastUpdateCheck = time.Now()
	m.rebuild()
	return m
}

func (m *model) rebuild() {
	if m.multiHome() {
		m.ownIndex = newSessionIndex(m.projects)
	}
	if m.query != "" {
		m.folders = m.filteredTree(ChildrenOf(m.projects, m.root, m.start), 0)
	} else {
		m.folders = m.treeRows(ChildrenOf(m.projects, m.root, m.start), 0)
	}
	m.here = ProjectAt(m.projects, m.root)
	m.visible = nil
	if m.here != nil {
		LoadCustomNames(m.here)
		m.visible = m.filterFacets(m.filterQuery(m.filterLost(m.here.Sessions)))
	}
	if m.showAll {
		m.allSessions = m.filterFacets(m.filterQuery(m.filterLost(AllUnder(m.projects, m.root))))
	}
	// Show the pane that has content when the other is empty — but never
	// while a query is active: a search with no matches yet must not yank
	// the user out of the pane they are searching.
	if m.query == "" {
		if len(m.folders) == 0 && m.sessionCount() > 0 {
			m.showSessions = true
		}
		if m.sessionCount() == 0 && len(m.folders) > 0 {
			m.showSessions = false
		}
	}
	m.setCursor(m.currentCursor())
}

// treeRows flattens the folder tree for display, descending everywhere
// when the expand-all toggle is on.
func (m *model) treeRows(folders []Folder, depth int) []Folder {
	var out []Folder
	for _, folder := range folders {
		folder.Depth = depth
		out = append(out, folder)
		if m.expandAll {
			out = append(out, m.treeRows(ChildrenOf(m.projects, folder.Path, m.start), depth+1)...)
		}
	}
	return out
}

// filteredTree prunes the folder tree to branches whose names match the
// query (case-insensitive), auto-expanded down to each match; ancestors
// of a match stay visible as path context.
func (m *model) filteredTree(folders []Folder, depth int) []Folder {
	query := strings.ToLower(m.query)
	var out []Folder
	for _, folder := range folders {
		children := m.filteredTree(ChildrenOf(m.projects, folder.Path, m.start), depth+1)
		if len(children) == 0 && !strings.Contains(strings.ToLower(folder.Name), query) {
			continue
		}
		folder.Depth = depth
		out = append(out, folder)
		out = append(out, children...)
	}
	return out
}

// filterQuery keeps sessions whose custom name, title, or id contains the
// query, case-insensitively.
func (m model) filterQuery(sessions []Session) []Session {
	if m.query == "" {
		return sessions
	}
	query := strings.ToLower(m.query)
	var out []Session
	for _, session := range sessions {
		if strings.Contains(strings.ToLower(session.CustomName), query) ||
			strings.Contains(strings.ToLower(session.Title), query) ||
			strings.Contains(strings.ToLower(session.ID), query) {
			out = append(out, session)
		}
	}
	return out
}

type filterItem struct {
	kind  string // header | state | agent | model | home | window
	key   string
	label string
}

// filterActive reports whether any facet constrains the list.
func (m model) filterActive() bool {
	return len(m.fStates) > 0 || len(m.fAgents) > 0 || len(m.fModels) > 0 || len(m.fHomes) > 0 || m.fWindow > 0
}

// matchesFacets applies the f-filter to one session.
func (m model) matchesFacets(session Session) bool {
	if len(m.fStates) > 0 && !m.fStates[displayState(session)] {
		return false
	}
	if len(m.fAgents) > 0 && !m.fAgents[session.Target] {
		return false
	}
	if len(m.fModels) > 0 && !m.fModels[displayModel(session.LastModel)] {
		return false
	}
	if len(m.fHomes) > 0 && !m.fHomes[homeOf(session)] {
		return false
	}
	if m.fWindow > 0 && time.Since(newest(session)) > m.fWindow {
		return false
	}
	return true
}

// displayState is the facet key for a session's state.
func displayState(session Session) string {
	label, _ := sessionState(session.State)
	return strings.TrimSpace(strings.TrimLeft(label, "●○~!✝✕✚⟳▶ "))
}

func (m model) filterFacets(sessions []Session) []Session {
	if !m.filterActive() {
		return sessions
	}
	var out []Session
	for _, session := range sessions {
		if m.matchesFacets(session) {
			out = append(out, session)
		}
	}
	return out
}

// buildFilterItems lays out the filter page from what actually exists
// under the current root.
func (m *model) buildFilterItems() {
	sessions := AllUnder(m.projects, m.root)
	states := map[string]int{}
	agents := map[string]int{}
	models := map[string]int{}
	accounts := map[string]int{}
	for _, session := range sessions {
		states[displayState(session)]++
		agents[session.Target]++
		accounts[homeOf(session)]++
		if model := displayModel(session.LastModel); model != "" && model != "-" {
			models[model]++
		}
	}
	var items []filterItem
	items = append(items, filterItem{kind: "header", label: "STATE"})
	for _, state := range []string{"ok", "open", "active", "stale", "unbacked", "recover", "lost", "restored", "rebuilt"} {
		if states[state] > 0 {
			items = append(items, filterItem{kind: "state", key: state,
				label: fmt.Sprintf("%-10s %d", state, states[state])})
		}
	}
	items = append(items, filterItem{kind: "header", label: "AGENT"})
	for _, agent := range []string{"claude", "codex"} {
		if agents[agent] > 0 {
			items = append(items, filterItem{kind: "agent", key: agent,
				label: fmt.Sprintf("%-10s %d", agent, agents[agent])})
		}
	}
	if m.multiHome() {
		saved := "all"
		if labels := loadPrefs(m.cfg).Accounts; len(labels) > 0 {
			saved = strings.Join(labels, ", ")
		}
		items = append(items, filterItem{kind: "header", label: "ACCOUNT  · default at launch: " + saved})
		for _, home := range m.homes {
			items = append(items, filterItem{kind: "home", key: home.Label,
				label: fmt.Sprintf("%-16s %d", home.Label, accounts[home.Label])})
		}
	}
	if len(models) > 0 {
		items = append(items, filterItem{kind: "header", label: "MODEL"})
		var names []string
		for name := range models {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			items = append(items, filterItem{kind: "model", key: name,
				label: fmt.Sprintf("%-16s %d", name, models[name])})
		}
	}
	items = append(items, filterItem{kind: "header", label: "MODIFIED"})
	for _, window := range []struct {
		key   string
		label string
	}{{"any", "any time"}, {"24h", "last 24 hours"}, {"168h", "last 7 days"}, {"720h", "last 30 days"}} {
		items = append(items, filterItem{kind: "window", key: window.key, label: window.label})
	}
	m.filterItems = items
	if m.filterCursor >= len(items) {
		m.filterCursor = 0
	}
	m.filterCursorSkip(1)
}

// filterCursorSkip moves off header rows in the given direction.
func (m *model) filterCursorSkip(direction int) {
	for m.filterCursor >= 0 && m.filterCursor < len(m.filterItems) &&
		m.filterItems[m.filterCursor].kind == "header" {
		m.filterCursor += direction
	}
	if m.filterCursor < 0 {
		m.filterCursor = 0
		m.filterCursorSkip(1)
	}
	if m.filterCursor >= len(m.filterItems) {
		m.filterCursor = len(m.filterItems) - 1
		m.filterCursorSkip(-1)
	}
}

// toggleFilterItem flips the item under the cursor.
func (m *model) toggleFilterItem() {
	if m.filterCursor >= len(m.filterItems) {
		return
	}
	item := m.filterItems[m.filterCursor]
	ensure := func(set *map[string]bool) *map[string]bool {
		if *set == nil {
			*set = map[string]bool{}
		}
		return set
	}
	switch item.kind {
	case "state":
		set := *ensure(&m.fStates)
		if set[item.key] {
			delete(set, item.key)
		} else {
			set[item.key] = true
		}
	case "agent":
		set := *ensure(&m.fAgents)
		if set[item.key] {
			delete(set, item.key)
		} else {
			set[item.key] = true
		}
	case "model":
		set := *ensure(&m.fModels)
		if set[item.key] {
			delete(set, item.key)
		} else {
			set[item.key] = true
		}
	case "home":
		set := *ensure(&m.fHomes)
		if set[item.key] {
			delete(set, item.key)
		} else {
			set[item.key] = true
		}
	case "window":
		if item.key == "any" {
			m.fWindow = 0
		} else if d, err := time.ParseDuration(item.key); err == nil {
			if m.fWindow == d {
				m.fWindow = 0
			} else {
				m.fWindow = d
			}
		}
	}
}

// filterItemChecked reports the display state of an item.
func (m model) filterItemChecked(item filterItem) bool {
	switch item.kind {
	case "state":
		return m.fStates[item.key]
	case "agent":
		return m.fAgents[item.key]
	case "model":
		return m.fModels[item.key]
	case "home":
		return m.fHomes[item.key]
	case "window":
		if item.key == "any" {
			return m.fWindow == 0
		}
		d, _ := time.ParseDuration(item.key)
		return m.fWindow == d
	}
	return false
}

// filterSummary is the footer chip describing active facets.
func (m model) filterSummary() string {
	var parts []string
	appendSet := func(set map[string]bool) {
		var keys []string
		for key := range set {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts = append(parts, keys...)
	}
	appendSet(m.fStates)
	appendSet(m.fAgents)
	appendSet(m.fModels)
	appendSet(m.fHomes)
	if m.fWindow > 0 {
		parts = append(parts, "<"+m.fWindow.String())
	}
	return strings.Join(parts, "·")
}

func (m model) sessionCount() int {
	return len(m.visible)
}

// filterLost hides history-only sessions unless the toggle is on. An
// active search overrides the toggle: a lost session is the one you most
// need to be able to find.
func (m model) filterLost(sessions []Session) []Session {
	if m.showLost || m.query != "" || m.fStates["lost"] {
		return sessions
	}
	var out []Session
	for _, session := range sessions {
		if session.State != "LOST" {
			out = append(out, session)
		}
	}
	return out
}

func (m model) itemCount() int {
	switch {
	case m.showHits:
		return len(m.hits)
	case m.showAll:
		return len(m.allSessions)
	case m.showSessions:
		return m.sessionCount()
	default:
		return len(m.folders)
	}
}

func (m model) currentCursor() int {
	switch {
	case m.showHits:
		return m.hCursor
	case m.showAll:
		return m.aCursor
	case m.showSessions:
		return m.sCursor
	default:
		return m.fCursor
	}
}

// Init starts the refresh loop and an immediate full-name scan; launch
// itself stays fast (names arrive from cache or the first background pass).
func (m model) Init() tea.Cmd {
	cfg := m.cfg
	return tea.Batch(tick(), func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }, m.updateCheckCmd())
}

// updateCheckCmd runs the release check in the background, or is nil when
// checks don't apply (source builds, or update.check = false).
func (m model) updateCheckCmd() tea.Cmd {
	if version.Channel != "release" || !m.cfg.Update.CheckEnabled() {
		return nil
	}
	stateDir := m.cfg.BackupRoot
	return func() tea.Msg {
		if latest, newer := updateCheck(stateDir, updateCheckEvery); newer {
			return updateAvailableMsg(latest)
		}
		return nil
	}
}

// maybeCheckUpdate re-runs the release check from the refresh loop once
// updateCheckEvery has passed, unless an offer is already showing.
func (m model) maybeCheckUpdate() (model, tea.Cmd) {
	if m.updateOffer != "" || m.updateBusy || time.Since(m.lastUpdateCheck) < updateCheckEvery {
		return m, nil
	}
	cmd := m.updateCheckCmd()
	if cmd != nil {
		m.lastUpdateCheck = time.Now()
	}
	return m, cmd
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.detail != nil {
			m.buildTailLines()
		}
		return m, nil
	case spinMsg:
		if m.hitsBusy || m.rescueBusy || m.bulkBusy || m.indexBusy {
			m.spinFrame++
			return m, spin()
		}
		return m, nil
	case indexDoneMsg:
		m.indexBusy = false
		m.indexProg = nil
		if msg.err != nil {
			m.notice, m.noticeErr = "index build stopped: "+msg.err.Error()+" (re-run to finish)", true
			return m, nil
		}
		m.notice = fmt.Sprintf("semantic index ready: %d sessions — ctrl+g now searches by meaning", msg.count)
		return m, nil
	case bulkDoneMsg:
		m.bulkBusy = false
		// A selection rescue consumes the selection; leave select mode clean.
		m.selectMode, m.selected = false, nil
		verb := map[string]string{"export": "exported", "rebuild": "rebuilt", "rebuild-ai": "rebuilt with AI"}[msg.action]
		parts := fmt.Sprintf("%s %d session(s)", verb, msg.ok)
		if msg.failed > 0 {
			parts += fmt.Sprintf(", %d failed (see audit)", msg.failed)
		}
		if msg.skipped > 0 {
			parts += fmt.Sprintf(", %d codex skipped (rebuild is claude-only)", msg.skipped)
		}
		m.notice, m.noticeErr = parts, msg.failed > 0
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
	case tickMsg:
		var check tea.Cmd
		m, check = m.maybeCheckUpdate()
		// Never stack scans, and while unfocused only rescan once a minute.
		if m.scanning || m.blurred && time.Since(m.lastScan) < idleRefreshEvery {
			return m, tea.Batch(tick(), check)
		}
		m.scanning, m.lastScan = true, time.Now()
		cfg := m.cfg
		return m, tea.Batch(tick(), check, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) })
	case tea.BlurMsg:
		m.blurred = true
		return m, nil
	case tea.FocusMsg:
		m.blurred = false
		// Coming back to a view that may be a minute stale: refresh now.
		if !m.scanning && time.Since(m.lastScan) >= refreshEvery {
			m.scanning, m.lastScan = true, time.Now()
			cfg := m.cfg
			return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
		}
		return m, nil
	case rescanMsg:
		m.scanning = false
		// A home registered meanwhile (its first session ran) joins the view.
		m.homes = targets.Accounts()
		if m.groupOpen != nil {
			// Keep the auto group and re-apply the active scope; the full
			// set lives in fullProjects while scoped.
			if groups, _ := snapshotOpen(m.cfg, m.groups, allProjectSessions(msg), ""); groups != nil {
				m.groups = groups
			}
			m.groups, _ = updateWeekly(m.cfg, m.groups, allProjectSessions(msg))
			// A weekly group grows while you browse it: follow it.
			if i := groupByName(m.groups, m.groupOpen.Name); i >= 0 {
				g := m.groups[i]
				m.groupOpen = &g
			}
			m = m.rescopeGroup(msg)
			return m, nil
		}
		m.projects = msg
		// Keep the reserved "recently open" group current so a workspace
		// survives a reboot.
		if groups, _ := snapshotOpen(m.cfg, m.groups, allProjectSessions(msg), ""); groups != nil {
			m.groups = groups
		}
		m.groups, _ = updateWeekly(m.cfg, m.groups, allProjectSessions(msg))
		// The hits pane holds Session copies from before the rescan;
		// refresh them so state changes (a rescue, a restore) show.
		if len(m.hits) > 0 {
			byID := map[string]Session{}
			for _, project := range m.projects {
				for _, session := range project.Sessions {
					byID[session.ID] = session
				}
			}
			for i := range m.hits {
				if session, ok := byID[m.hits[i].Session.ID]; ok {
					m.hits[i].Session = session
				}
			}
		}
		m.rebuild()
		return m, nil
	case updateAvailableMsg:
		if string(msg) == m.updateDeclined || m.updateOffer != "" || m.updateBusy {
			return m, nil
		}
		m.updateOffer = string(msg)
		m.updateBrew = updateIsBrew()
		m.confirmSel = 1
		return m, nil
	case updateDoneMsg:
		m.updateBusy = false
		m.updateOffer = ""
		// The binary was replaced but the schedule wasn't reloaded: relaunch
		// into the new binary anyway; `session-protect doctor` flags the agent.
		if msg.err != nil && !errors.Is(msg.err, update.ErrScheduleNotReloaded) {
			if errors.Is(msg.err, update.ErrBrewManaged) {
				m.notice = msg.err.Error()
				m.noticeErr = false
				return m, nil
			}
			m.notice, m.noticeErr = "update failed: "+msg.err.Error(), true
			return m, nil
		}
		// Relaunch into the new binary the moment the TUI exits.
		m.execOnExit = append([]string{msg.path}, os.Args[1:]...)
		return m, tea.Quit
	case hitsMsg:
		m.hitsBusy = false
		m.hitsMode = "hits"
		m.hits = msg
		m.showHits = true
		m.hCursor, m.hOffset = 0, 0
		return m, nil
	case transferMsg:
		m.xfer = nil
		if msg.err != nil {
			m.notice, m.noticeErr = "transfer failed: "+msg.err.Error(), true
			return m, nil
		}
		m.notice, m.noticeErr = fmt.Sprintf("transferred %d session(s) to %s", msg.moved, msg.to), false
		if len(msg.warnings) > 0 {
			m.notice, m.noticeErr = fmt.Sprintf("transferred to %s, but %d codex thread name(s) weren't restored: %s",
				msg.to, len(msg.warnings), msg.warnings[0]), true
		}
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
	case transplantMsg:
		m.tpBusy = false
		m.showTransplant = false
		m.tpPlan = nil
		if msg.err != nil {
			m.notice, m.noticeErr = "transplant failed: "+msg.err.Error(), true
			return m, nil
		}
		verb := "moved"
		if msg.copied {
			verb = "copied"
		}
		m.notice = fmt.Sprintf("%s %d session(s) to %s", verb, msg.moved, msg.target)
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
	case rescueAIMsg:
		m.rescueBusy = false
		m.rescueQuitArm = false
		m.rescueAI = nil
		if msg.err != nil {
			// The notice is transient; the audit log answers "why did
			// that fail an hour ago" after the screen has moved on.
			audit.Append(m.cfg.BackupRoot, []audit.Entry{{
				Time: time.Now(), Action: "rescue-failed", Target: "claude",
				SessionID: msg.original.ID, Detail: "rebuild-ai: " + msg.err.Error(),
			}})
			m.notice, m.noticeErr = "ai rebuild failed: "+msg.err.Error(), true
			return m, nil
		}
		m = m.offerRebuiltResume(msg.original, msg.newID, msg.path, msg.dir)
		m.notice = "rebuilt with AI as " + msg.newID[:8] + "… — the original stays marked lost"
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg {
			_, _ = backup.Execute(cfg, backup.Options{SyncOnly: true, AllowUnencrypted: true})
			return rescanMsg(ScanNamed(cfg))
		}
	case askMsg:
		m.hitsBusy = false
		m.showAsk = false
		entry := askHistoryEntry{Query: msg.query, Model: msg.backend, At: time.Now()}
		if msg.err != nil {
			// Keep the query recallable even when the run failed.
			if msg.query != "" {
				appendAskHistory(m.cfg, entry)
				m.askHistory = pushHistory(m.askHistory, entry)
			}
			m.notice, m.noticeErr = "ai find failed: "+msg.err.Error(), true
			return m, nil
		}
		for _, hit := range msg.hits {
			entry.Results = append(entry.Results, cachedResult{
				ID: hit.Session.ID, Reason: hit.Snippet, Count: hit.Count,
			})
		}
		if msg.query != "" {
			appendAskHistory(m.cfg, entry)
			m.askHistory = pushHistory(m.askHistory, entry)
		}
		m.hitsMode = "ask"
		m.hitsNote = msg.backend
		m.hitsRetrieval = msg.retrieval
		m.hitsCached = time.Time{}
		m.hits = msg.hits
		m.showHits = true
		m.hCursor, m.hOffset = 0, 0
		return m, nil
	case tea.KeyMsg:
		m.sel = selection{} // any key clears a selection
		return m.handleKey(msg)
	case tea.MouseMsg:
		if next, handled := m.handleMouseSelect(msg); handled {
			return next, nil
		}
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			if m.detail != nil {
				m.scrollTail(3)
			} else if m.showMenu {
				m.actOffset = max(0, m.actOffset-3)
			} else {
				m.setCursor(m.currentCursor() - 3)
			}
		case tea.MouseButtonWheelDown:
			if m.detail != nil {
				m.scrollTail(-3)
			} else if m.showMenu {
				m.actOffset = min(max(0, len(m.activity)-m.pageSize()), m.actOffset+3)
			} else {
				m.setCursor(m.currentCursor() + 3)
			}
		}
		return m, nil
	}
	return m, nil
}

// scrollTail moves the tail viewport; positive is toward earlier lines.
// Pushing past the top of a truncated transcript reloads with a larger
// window — the offset is anchored to the bottom, so the view stays put
// while older messages appear above.
func (m *model) scrollTail(delta int) {
	if m.detailTab != 2 {
		return
	}
	limit := max(0, len(m.tailLines)-3)
	if delta > 0 && m.tailOffset >= limit && m.moreTranscript() {
		m.loadMoreTranscript(m.tailKeep * 4)
		limit = max(0, len(m.tailLines)-3)
	}
	m.tailOffset = max(0, min(m.tailOffset+delta, limit))
}

// moreTranscript reports whether earlier messages exist beyond what's loaded.
func (m *model) moreTranscript() bool {
	return m.detail != nil && m.detail.State != "LOST" &&
		m.detailData.TranscriptTotal > len(m.detailData.Transcript)
}

// loadMoreTranscript reloads keeping the last keep messages, holding the
// view where it was: the position counts lines from the bottom and the
// new lines arrive above, so the same offset shows the same lines.
func (m *model) loadMoreTranscript(keep int) {
	offset := m.tailOffset
	m.tailKeep = keep
	m.detailData = LoadDetailKeep(*m.detail, m.tailKeep)
	m.buildTailLines()
	m.tailOffset = min(offset, max(0, len(m.tailLines)-3))
}

// scrollTailTo jumps to the start of the transcript (loading all of it)
// or back to the newest line.
func (m *model) scrollTailTo(top bool) {
	if m.detailTab != 2 {
		return
	}
	if !top {
		m.tailOffset = 0
		return
	}
	if m.moreTranscript() {
		m.loadMoreTranscript(m.detailData.TranscriptTotal)
	}
	m.tailOffset = max(0, len(m.tailLines)-3)
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detail != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "o", "r":
			session := *m.detail
			m.detail = nil
			m.detailTab, m.tailOffset = 0, 0
			m.tailLines = nil
			if msg.String() == "r" {
				return m.pressRescue(session), nil
			}
			return m.pressOpen(session), nil
		case "i", "esc", "q":
			m.detail = nil
			m.detailTab, m.tailOffset = 0, 0
			m.tailLines = nil
		case "tab", "right", "l":
			m.detailTab = (m.detailTab + 1) % 3
		case "left", "h":
			m.detailTab = (m.detailTab + 2) % 3
		case "up", "k":
			m.scrollTail(1)
		case "down", "j":
			m.scrollTail(-1)
		case "pgup":
			m.scrollTail(10)
		case "pgdown":
			m.scrollTail(-10)
		case "g", "home":
			m.scrollTailTo(true)
		case "G", "end":
			m.scrollTailTo(false)
		}
		return m, nil
	}
	if len(m.addIDs) > 0 {
		if m.groupNaming == "addnew" {
			return m.handleGroupNaming(msg), nil
		}
		names := manualGroupNames(m.groups)
		rows := len(names) + 1 // + new group
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.addIDs, m.agCursor = nil, 0
		case "up", "k":
			m.agCursor = (m.agCursor + rows - 1) % rows
		case "down", "j":
			m.agCursor = (m.agCursor + 1) % rows
		case "enter":
			if m.agCursor == len(names) {
				m.groupNaming, m.groupInput = "addnew", ""
				break
			}
			var added int
			m.groups, added = addSessionsToGroup(m.cfg, m.groups, names[m.agCursor], m.addIDs)
			total := len(m.addIDs)
			m.addIDs, m.agCursor, m.selected, m.selectMode = nil, 0, nil, false
			m.notice = fmt.Sprintf("added %d of %d to “%s”", added, total, names[m.agCursor])
		}
		return m, nil
	}
	if m.confirmResumeAll != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "esc", "n":
			m.confirmResumeAll = nil
		case "enter":
			grp := *m.confirmResumeAll
			m.confirmResumeAll = nil
			if m.confirmSel == 0 {
				m = m.runResumeAll(grp)
			}
		}
		return m, nil
	}
	if m.confirmResumeSel != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "esc", "n":
			m.confirmResumeSel = nil
		case "enter":
			members := m.confirmResumeSel
			m.confirmResumeSel = nil
			if m.confirmSel == 0 {
				m = m.runResumeSessions(members)
				m.selectMode, m.selected = false, nil
			}
		}
		return m, nil
	}
	if m.xfer != nil {
		return m.handleTransferKey(msg)
	}
	if m.confirmDelGroup != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "esc", "n":
			m.confirmDelGroup = nil
		case "enter":
			if m.confirmSel == 0 {
				m.groups = deleteGroup(m.cfg, m.groups, m.confirmDelGroup.Name)
				m.notice = "deleted group “" + m.confirmDelGroup.Name + "”"
				m.gCursor = 0
			}
			m.confirmDelGroup = nil
		}
		return m, nil
	}
	if m.mergeSource != nil {
		targets := m.mergeTargets(m.mergeSource.Name)
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.mergeSource, m.mgCursor = nil, 0
		case "up", "k":
			if len(targets) > 0 {
				m.mgCursor = (m.mgCursor + len(targets) - 1) % len(targets)
			}
		case "down", "j":
			if len(targets) > 0 {
				m.mgCursor = (m.mgCursor + 1) % len(targets)
			}
		case "enter":
			if m.mgCursor < len(targets) {
				target := targets[m.mgCursor]
				added := 0
				for _, id := range m.mergeSource.Sessions {
					var ok bool
					m.groups, ok = addSessionToGroup(m.cfg, m.groups, target, id)
					if ok {
						added++
					}
				}
				m.notice = fmt.Sprintf("merged %d new session(s) into “%s”", added, target)
				m.mergeSource, m.mgCursor = nil, 0
			}
		}
		return m, nil
	}
	if m.showGroups && m.confirmResume == nil {
		if m.groupNaming != "" {
			return m.handleGroupNaming(msg), nil
		}
		rows := m.groupRows()
		grp, onGroup := m.cursorGroup()
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc", "q", "w":
			m.showGroups, m.gCursor = false, 0
		case "up", "k":
			if len(rows) > 0 {
				m.gCursor = (m.gCursor + len(rows) - 1) % len(rows)
			}
		case "down", "j":
			if len(rows) > 0 {
				m.gCursor = (m.gCursor + 1) % len(rows)
			}
		case "enter", "right", "l":
			if m.gCursor < len(rows) && rows[m.gCursor].header {
				m.weeklyCollapsed = !m.weeklyCollapsed
				break
			}
			if onGroup && len(grp.Sessions) > 0 {
				return m.enterGroupScope(grp), nil
			}
		case "o":
			if onGroup && len(grp.Sessions) > 0 {
				m.confirmResumeAll = &grp
				m.confirmSel = 1
			}
		case "n":
			m.groupNaming, m.groupInput = "new", ""
		case "s":
			m.groupNaming, m.groupInput = "snapshot", ""
		case "d":
			switch {
			case onGroup && grp.Week != "":
				m.notice, m.noticeErr = "weekly groups clear themselves after 30 days — c saves a copy to keep", true
			case onGroup && !grp.Auto:
				m.confirmDelGroup = &grp
				m.confirmSel = 1 // Cancel default
			}
		case "c":
			// Copy this group's membership into a new named group —
			// freezes the auto group or a weekly group into a durable one.
			if onGroup && len(grp.Sessions) > 0 {
				m.saveAsIDs = append([]string(nil), grp.Sessions...)
				m.groupNaming, m.groupInput = "saveas", ""
			}
		case "M":
			// Merge this group's sessions into another (union; both kept).
			if onGroup && len(m.mergeTargets(grp.Name)) > 0 {
				src := grp
				m.mergeSource, m.mgCursor = &src, 0
			}
		}
		return m, nil
	}
	if m.showMenu {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "m", "esc", "q", "backspace", "enter":
			m.showMenu = false
			m.actOffset = 0
		case "tab", "right", "l":
			m.menuTab = (m.menuTab + 1) % 3
			m.actOffset = 0
		case "left", "h":
			m.menuTab = (m.menuTab + 2) % 3
			m.actOffset = 0
		case "up", "k":
			m.actOffset = max(0, m.actOffset-1)
		case "down", "j":
			m.actOffset = min(max(0, len(m.activity)-m.pageSize()), m.actOffset+1)
		case "pgup":
			m.actOffset = max(0, m.actOffset-m.pageSize())
		case "pgdown":
			m.actOffset = min(max(0, len(m.activity)-m.pageSize()), m.actOffset+m.pageSize())
		}
		return m, nil
	}
	if m.updateOffer != "" {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			if !m.updateBusy {
				m.confirmSel = (m.confirmSel + 1) % 2
			}
		case "esc", "n":
			if !m.updateBusy {
				m.updateDeclined, m.updateOffer = m.updateOffer, ""
			}
		case "y":
			m.confirmSel = 0
			fallthrough
		case "enter":
			if m.updateBusy {
				break
			}
			if m.confirmSel != 0 {
				m.updateDeclined, m.updateOffer = m.updateOffer, ""
				break
			}
			if m.updateBrew {
				// Homebrew owns the binary; run the upgrade in the user's
				// terminal (visible output) instead of a doomed self-swap.
				m.execOnExit = []string{"/bin/sh", "-c", update.BrewUpgradeCommand}
				return m, tea.Quit
			}
			m.updateBusy = true
			tag := m.updateOffer
			return m, func() tea.Msg {
				path, err := updateApply(tag)
				return updateDoneMsg{path: path, err: err}
			}
		}
		return m, nil
	}
	if m.rebuildChoice != nil {
		rebuilds := m.validRebuilds(*m.rebuildChoice)
		buttons := len(rebuilds) + 1
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "right", "tab", "l", "down", "j":
			m.confirmSel = (m.confirmSel + 1) % buttons
		case "left", "h", "up", "k":
			m.confirmSel = (m.confirmSel + buttons - 1) % buttons
		case "esc", "n":
			m.rebuildChoice = nil
		case "enter":
			if m.confirmSel >= len(rebuilds) {
				m.rebuildChoice = nil
				break
			}
			rebuilt := m.sessionByID(rebuilds[m.confirmSel])
			m.rebuildChoice = nil
			if rebuilt == nil {
				break
			}
			copied := *rebuilt
			m.confirmResume = &copied
			m.resumeHeading = "Lost original — resume its rebuild " + copied.ID[:8] + "…?"
			m.confirmSel = 2
		}
		return m, nil
	}
	if m.confirmResume != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "right", "tab", "l", "down", "j":
			m.confirmSel = (m.confirmSel + 1) % 3
		case "left", "h", "up", "k":
			m.confirmSel = (m.confirmSel + 2) % 3
		case "esc", "n":
			m.confirmResume = nil
			m.resumeHeading = ""
		case "y":
			m.confirmSel = 0
			fallthrough
		case "enter":
			session := *m.confirmResume
			m.confirmResume = nil
			m.resumeHeading = ""
			project := session.ProjectPath
			if project == "" {
				project = m.root
			}
			switch m.confirmSel {
			case 0: // new terminal window
				if err := spawnWindow(resumeCommand(session, project)); err != nil {
					m.noticeErr = true
					if errors.Is(err, focus.ErrNotAuthorized) {
						focus.OpenAutomationSettings()
						m.notice = "macOS blocked the spawn — enable your terminal under " +
							"Automation in the Settings pane just opened, then press o again"
					} else {
						m.notice = "resume failed: " + err.Error()
					}
				} else {
					m.notice = "resuming " + session.ID[:8] + "… in a new " + session.Target + " window"
				}
			case 1: // this terminal: leave sp and become the agent
				m.execOnExit = []string{"/bin/sh", "-c", resumeCommand(session, project)}
				return m, tea.Quit
			}
		}
		return m, nil
	}
	if m.rescueAI != nil {
		if m.rescueBusy {
			// Quitting mid-synthesis abandons the rebuild with nothing
			// written — require a deliberate second ctrl+c.
			if msg.String() == "ctrl+c" {
				if m.rescueQuitArm {
					return m, tea.Quit
				}
				m.rescueQuitArm = true
				return m, nil
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "up", "k":
			if n := len(m.rescueModels); n > 0 {
				m.rescueModel = (m.rescueModel + n - 1) % n
			}
		case "down", "j":
			if n := len(m.rescueModels); n > 0 {
				m.rescueModel = (m.rescueModel + 1) % n
			}
		case "esc", "n":
			m.rescueAI = nil
			m.notice, m.noticeErr = "ai rebuild cancelled — nothing was written (the session stays lost)", true
		case "y":
			m.confirmSel = 0
			fallthrough
		case "enter":
			if m.confirmSel != 0 {
				// Cancel is the default: a reflexive enter lands here, so
				// say loudly that no rebuild happened.
				m.rescueAI = nil
				m.notice, m.noticeErr = "ai rebuild cancelled — nothing was written (the session stays lost)", true
				break
			}
			if len(m.rescueModels) == 0 {
				m.rescueAI = nil
				break
			}
			if len(m.bulkTargets) > 0 {
				m.rescueAI = nil
				return m.fireBulk(m.rescueModels[m.rescueModel], m.rescueDir)
			}
			m.rescueBusy = true
			session := *m.rescueAI
			cfg, option, dir := m.cfg, m.rescueModels[m.rescueModel], m.rescueDir
			return m, tea.Batch(spin(), func() tea.Msg {
				newID, path, err := rescueReconstructAI(cfg, option, session.ID, session.Title, dir)
				return rescueAIMsg{original: session, path: path, dir: dir, newID: newID, err: err}
			})
		}
		return m, nil
	}
	if m.rescueDest != nil {
		if m.rescueNaming {
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "esc":
				m.rescueNaming, m.rescueName = false, ""
			case "backspace":
				if runes := []rune(m.rescueName); len(runes) > 0 {
					m.rescueName = string(runes[:len(runes)-1])
				}
			case "enter":
				if name := strings.TrimSpace(m.rescueName); name != "" {
					m.rescueInput = tildePath(filepath.Join(expandTilde(m.rescueInput), name))
					m.rescueCursor = 0
				}
				m.rescueNaming, m.rescueName = false, ""
			default:
				if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
					m.rescueName += msg.String()
				}
			}
			return m, nil
		}
		subdirs := m.rescueSubdirs()
		rows := len(subdirs) + 3 // use-this-dir, .., dirs…, new-folder
		clearTyping := func() {
			m.rescueMode, m.rescueFilter = "", ""
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.rescueMode != "" {
				clearTyping()
				m.rescueCursor = 0
				break
			}
			session := *m.rescueDest
			m.rescueDest = nil
			m.confirmRescue = &session
			m.rescueHow = false
			m.confirmSel = m.rescueDefaultSel(session)
		case "up":
			m.rescueCursor = (m.rescueCursor + rows - 1) % rows
		case "down":
			m.rescueCursor = (m.rescueCursor + 1) % rows
		case "backspace":
			// Backspace edits typed text, nothing else — it never
			// navigates and never leaves the picker.
			if m.rescueMode == "" {
				break
			}
			if runes := []rune(m.rescueFilter); len(runes) > 0 {
				m.rescueFilter = string(runes[:len(runes)-1])
			} else {
				clearTyping()
			}
		case "left":
			if m.rescueMode != "" {
				break // typing; left is not navigation mid-entry
			}
			m.rescueInput = pickerUp(m.rescueInput)
			m.rescueCursor = 0
		case "/":
			if m.rescueMode == "" {
				m.rescueMode, m.rescueFilter = "filter", ""
				break
			}
			if m.rescueMode == "jump" {
				m.rescueFilter += "/"
			}
		case "~":
			if m.rescueMode == "" {
				m.rescueMode, m.rescueFilter = "jump", "~"
				break
			}
			m.rescueFilter += "~"
		case "right", "enter":
			if m.rescueMode == "jump" {
				if msg.String() == "right" {
					break
				}
				if text := strings.TrimSpace(m.rescueFilter); text != "" && text != "~" {
					m.rescueInput = tildePath(filepath.Clean(expandTilde(text)))
				}
				clearTyping()
				m.rescueCursor = 0
				break
			}
			switch {
			case m.rescueCursor == 1: // ..
				m.rescueInput = pickerUp(m.rescueInput)
				clearTyping()
				m.rescueCursor = 0
			case m.rescueCursor == rows-1: // + new folder…
				m.rescueNaming, m.rescueName = true, ""
			case m.rescueCursor > 1: // descend
				m.rescueInput = tildePath(filepath.Join(expandTilde(m.rescueInput), subdirs[m.rescueCursor-2]))
				clearTyping()
				m.rescueCursor = 0
			default: // ✓ use this directory — enter only; → must never run an action
				if msg.String() == "right" {
					break
				}
				dir := expandTilde(strings.TrimSpace(m.rescueInput))
				if dir == "" {
					break
				}
				if len(m.bulkTargets) > 0 {
					m.rescueDest = nil
					return m.runBulkRescue(dir)
				}
				session := *m.rescueDest
				m.rescueDest = nil
				return m.runRescue(session, dir)
			}
		default:
			if m.rescueMode != "" && (msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace) {
				m.rescueFilter += msg.String()
				if m.rescueMode == "filter" {
					if len(m.rescueSubdirs()) > 0 {
						m.rescueCursor = 2 // first match
					} else {
						m.rescueCursor = 0
					}
				}
			}
		}
		return m, nil
	}
	if m.confirmBulk != nil {
		bulk := *m.confirmBulk
		labels := m.bulkButtons(bulk)
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "right", "tab", "l", "down", "j":
			m.confirmSel = (m.confirmSel + 1) % len(labels)
		case "left", "h", "up", "k":
			m.confirmSel = (m.confirmSel + len(labels) - 1) % len(labels)
		case "esc", "n":
			m.confirmBulk = nil
		case "enter":
			switch labels[m.confirmSel] {
			case "Rebuild all":
				m = m.openBulkPicker(bulk, "rebuild")
			case "Rebuild with AI all":
				m.rescueModels = rescueAIModels(m.cfg.Assist)
				if len(m.rescueModels) == 0 {
					m.notice, m.noticeErr = "ai rebuild needs ollama running or the claude/codex CLI on PATH", true
					m.confirmBulk = nil
					break
				}
				m = m.openBulkPicker(bulk, "rebuild-ai")
			case "Export all":
				m = m.openBulkPicker(bulk, "export")
			case "Cancel":
				m.confirmBulk = nil
			}
		}
		return m, nil
	}
	if m.confirmRescue != nil {
		labels := m.rescueButtons(*m.confirmRescue)
		if m.rescueHow {
			labels = rescueHowButtons()
		}
		buttons := len(labels)
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "right", "tab", "l", "down", "j":
			m.confirmSel = (m.confirmSel + 1) % buttons
		case "left", "h", "up", "k":
			m.confirmSel = (m.confirmSel + buttons - 1) % buttons
		case "esc", "n":
			if m.rescueHow {
				m.rescueHow = false
				m.confirmSel = m.rescueDefaultSel(*m.confirmRescue)
				break
			}
			m.confirmRescue = nil
		case "enter":
			session := *m.confirmRescue
			switch labels[m.confirmSel] {
			case "Resume":
				m.confirmRescue = nil
				m = m.pressOpen(session)
			case "Rebuild…":
				m.rescueHow = true
				m.confirmSel = len(rescueHowButtons()) - 1 // Back default
			case "Rebuild with AI":
				m.rescueModels = rescueAIModels(m.cfg.Assist)
				if len(m.rescueModels) == 0 {
					m.notice, m.noticeErr = "ai rebuild needs ollama running or the claude CLI on PATH", true
					break
				}
				m.confirmRescue, m.rescueHow = nil, false
				m = m.openRescuePicker(session, "rebuild-ai")
			case "Rebuild":
				m.confirmRescue, m.rescueHow = nil, false
				m = m.openRescuePicker(session, "rebuild")
			case "Export prompts":
				m.confirmRescue = nil
				m = m.openRescuePicker(session, "export")
			case "Back":
				m.rescueHow = false
				m.confirmSel = m.rescueDefaultSel(session)
			case "Cancel":
				m.confirmRescue = nil
			}
		}
		return m, nil
	}
	if m.confirmIndex {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "esc", "n":
			m.confirmIndex = false
		case "enter":
			if m.confirmSel != 0 {
				m.confirmIndex = false
				break
			}
			return m.fireIndexBuild()
		}
		return m, nil
	}
	if m.confirmRestore != nil {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left", "right", "tab", "h", "l", "up", "down", "j", "k":
			m.confirmSel = (m.confirmSel + 1) % 2
		case "esc", "n":
			m.confirmRestore = nil
		case "y":
			m.confirmSel = 0
			fallthrough
		case "enter":
			if m.confirmSel != 0 {
				m.confirmRestore = nil
				break
			}
			session := *m.confirmRestore
			m.confirmRestore = nil
			dest, err := RestoreSession(m.cfg, session)
			if err != nil {
				m.notice, m.noticeErr = "restore failed: "+err.Error(), true
			} else {
				m.notice, m.noticeErr = "restored "+session.ID+" → "+dest, false
			}
			m.scanning = true
			cfg := m.cfg
			return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
		}
		return m, nil
	}
	if m.showTransplant {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.tpPlan != nil {
				m.tpPlan = nil
			} else if !m.tpBusy {
				m.showTransplant = false
			}
		case "tab":
			if !m.tpBusy {
				m.tpCopy = !m.tpCopy
				m.tpPlan = nil
			}
		case "enter":
			if m.tpBusy {
				break
			}
			if m.tpPlan != nil {
				return m.fireTransplant()
			}
			if strings.TrimSpace(m.tpInput) != "" {
				plan, err := transplant.Build(m.cfg, m.transplantOptions())
				if err != nil {
					m.notice, m.noticeErr = err.Error(), true
					break
				}
				m.notice = ""
				m.tpPlan = plan
			}
		case "backspace":
			if m.tpPlan == nil {
				if runes := []rune(m.tpInput); len(runes) > 0 {
					m.tpInput = string(runes[:len(runes)-1])
				}
			}
		default:
			if m.tpPlan == nil && (msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace) {
				m.tpInput += msg.String()
			}
		}
		return m, nil
	}
	if m.showAsk {
		if m.hitsBusy {
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "esc":
				m.showAsk = false // background it; the search continues
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "left":
			if n := len(m.askModels); n > 0 {
				m.askModel = (m.askModel + n - 1) % n
			}
		case "right", "tab":
			if n := len(m.askModels); n > 0 {
				m.askModel = (m.askModel + 1) % n
			}
		case "down":
			// The list sits under the input, so down walks into it.
			if m.askHistSel+1 < len(m.askHistory) {
				if m.askHistSel == -1 {
					m.askDraft = m.askInput
				}
				m.askHistSel++
				m.askInput = m.askHistory[m.askHistSel].Query
			}
		case "up":
			if m.askHistSel > -1 {
				m.askHistSel--
				if m.askHistSel == -1 {
					m.askInput = m.askDraft
				} else {
					m.askInput = m.askHistory[m.askHistSel].Query
				}
			}
		case "esc", "ctrl+g":
			m.showAsk = false
		case "ctrl+b":
			return m.pressBuildIndex()
		case "enter":
			if strings.TrimSpace(m.askInput) == "" || m.hitsBusy {
				break
			}
			// A recalled search with saved results replays instantly —
			// no model call. Typing a query fresh, or recalling an entry
			// without results, runs the model.
			if m.askHistSel >= 0 {
				entry := m.askHistory[m.askHistSel]
				if len(entry.Results) > 0 && strings.TrimSpace(m.askInput) == entry.Query {
					if done, ok := m.replayAsk(entry); ok {
						return done, nil
					}
					// Never silently swap a replay for a model run.
					m.notice = "none of that search's saved results exist anymore — asking the model again"
					m.noticeErr = false
				}
			}
			return m.fireAsk()
		case "backspace":
			m.askHistSel = -1
			if runes := []rune(m.askInput); len(runes) > 0 {
				m.askInput = string(runes[:len(runes)-1])
			}
		default:
			if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
				m.askHistSel = -1
				m.askInput += msg.String()
			}
		}
		return m, nil
	}
	if m.showFilter {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc", "f", "enter", "q":
			m.showFilter = false
			m.rebuild()
		case "up", "k":
			m.filterCursor--
			m.filterCursorSkip(-1)
		case "down", "j":
			m.filterCursor++
			m.filterCursorSkip(1)
		case " ", "x":
			(&m).toggleFilterItem()
		case "c":
			m.fStates, m.fAgents, m.fModels, m.fHomes, m.fWindow = nil, nil, nil, nil, 0
		case "D":
			if m.multiHome() {
				(&m).saveDefaultAccounts()
			}
		}
		return m, nil
	}
	if m.searching {
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.searching = false
			m.query = ""
			m.rebuild()
		case "enter":
			m.searching = false
		case "ctrl+s":
			if m.query != "" && !m.hitsBusy {
				m.searching = false
				return m.fireContentSearch()
			}
		case "ctrl+g":
			m.searching = false
			return m.openAsk()
		case "backspace":
			if runes := []rune(m.query); len(runes) > 0 {
				m.query = string(runes[:len(runes)-1])
			}
			m.rebuild()
			m.setCursor(0)
		case "up":
			m.setCursor(m.currentCursor() - 1)
		case "down":
			m.setCursor(m.currentCursor() + 1)
		case "pgup":
			m.setCursor(m.currentCursor() - m.pageSize())
		case "pgdown":
			m.setCursor(m.currentCursor() + m.pageSize())
		default:
			if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
				m.query += msg.String()
				m.rebuild()
				m.setCursor(0)
			}
		}
		return m, nil
	}
	m.notice = ""

	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "m", "s", "a":
		m.stats = LoadStats()
		entries := audit.Read(m.cfg.BackupRoot)
		for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
			entries[i], entries[j] = entries[j], entries[i]
		}
		m.activity = entries
		m.actOffset = 0
		switch msg.String() {
		case "s":
			m.menuTab = 0
		case "a":
			m.menuTab = 1
		}
		m.showMenu = true
	case "x":
		m.showLost = !m.showLost
		m.rebuild()
	case "w":
		if m.groupOpen != nil {
			return m.exitGroupScope(), nil
		}
		m.groups = LoadGroups(m.cfg)
		m.showGroups, m.gCursor = true, 0
	case "v":
		// Toggle multi-select mode. Entering it drops into the session
		// pane so there is something to select; leaving clears the set.
		m.selectMode = !m.selectMode
		if m.selectMode {
			if !m.showSessions && !m.showAll && !m.showHits && len(m.folders) > 0 && m.sessionCount() > 0 {
				m.showSessions = true
				m.setCursor(m.currentCursor())
			}
		} else {
			m.selected = nil
		}
	case " ":
		// Select only in select mode, and only on a session row.
		if m.selectMode {
			if session := m.selectedSession(); session != nil {
				if m.selected == nil {
					m.selected = map[string]bool{}
				}
				if m.selected[session.ID] {
					delete(m.selected, session.ID)
				} else {
					m.selected[session.ID] = true
				}
			}
		}
	case "+":
		if len(m.selected) > 0 {
			for id := range m.selected {
				m.addIDs = append(m.addIDs, id)
			}
			m.addLabel = fmt.Sprintf("%d selected session(s)", len(m.addIDs))
			m.agCursor = 0
		} else if session := m.selectedSession(); session != nil {
			label := session.CustomName
			if label == "" {
				label = session.Title
			}
			if label == "" {
				label = session.ID
			}
			m.addIDs, m.addLabel, m.agCursor = []string{session.ID}, label, 0
		}
	case "-":
		// While scoped into a group, remove the highlighted session.
		if m.groupOpen != nil && m.groupOpen.Week != "" {
			m.notice, m.noticeErr = "weekly groups track activity — e archives a session here instead", true
			break
		}
		if m.groupOpen != nil && !m.groupOpen.Auto {
			if session := m.selectedSession(); session != nil {
				m.groups = removeSessionFromGroup(m.cfg, m.groups, m.groupOpen.Name, session.ID)
				if i := groupByName(m.groups, m.groupOpen.Name); i >= 0 {
					m = m.rescopeGroupTo(m.groups[i])
				}
				m.notice = "removed from “" + m.groupOpen.Name + "”"
			}
		}
	case "e":
		// Archive / unarchive the highlighted session within the group.
		if m.groupOpen != nil && !m.groupOpen.Auto {
			if session := m.selectedSession(); session != nil {
				now := !isArchived(*m.groupOpen, session.ID)
				m.groups = setArchived(m.cfg, m.groups, m.groupOpen.Name, session.ID, now)
				if i := groupByName(m.groups, m.groupOpen.Name); i >= 0 {
					m = m.rescopeGroupTo(m.groups[i])
				}
				if now {
					m.notice = "archived in “" + m.groupOpen.Name + "” (z to show archived)"
				} else {
					m.notice = "unarchived"
				}
			}
		}
	case "z":
		// Toggle visibility of archived members in the open group.
		if m.groupOpen != nil {
			m.groupShowArchived = !m.groupShowArchived
			m = m.rescopeGroup(m.fullProjects)
		}
	case "i":
		(&m).openDetail()
	case "r":
		if m.selectMode {
			// In select mode r rescues the checked lost sessions in bulk,
			// so it never falls through to single-session or folder rescue.
			m = m.pressBulkRescueSelected()
		} else if m.showSessions || m.showAll || m.showHits {
			if session := m.selectedSession(); session != nil {
				m = m.pressRescue(*session)
			}
		} else {
			m = m.pressBulkRescue()
		}
	case "ctrl+r":
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg { return rescanMsg(ScanNamed(cfg)) }
	case "tab":
		if m.showHits {
			break
		}
		if m.showAll {
			m.showAll = false
			m.showSessions = len(m.folders) == 0 && m.sessionCount() > 0
		} else if len(m.folders) > 0 && m.sessionCount() > 0 {
			m.showSessions = !m.showSessions
		}
		m.setCursor(m.currentCursor())
	case "ctrl+a":
		if m.showHits {
			break
		}
		if len(m.folders) == 0 {
			break // sessions here ARE all nested sessions; nothing to add
		}
		m.showAll = !m.showAll
		if m.showAll {
			m.allSessions = m.filterLost(AllUnder(m.projects, m.root))
			m.aCursor, m.aOffset = 0, 0
		}
		m.setCursor(m.currentCursor())
	case "ctrl+e":
		m.expandAll = !m.expandAll
		m.rebuild()
	case "f":
		(&m).buildFilterItems()
		m.showFilter = true
	case "/":
		if m.showHits {
			m.showHits = false
		}
		m.searching = true
		m.query = ""
		m.rebuild()
	case "ctrl+s":
		if m.query != "" && !m.hitsBusy {
			return m.fireContentSearch()
		}
	case "ctrl+g":
		return m.openAsk()
	case "ctrl+b":
		return m.pressBuildIndex()
	case "o":
		if m.selectMode {
			// In select mode o opens/resumes every checked session at once.
			m = m.pressResumeSelected()
			break
		}
		session := m.selectedSession()
		if session == nil {
			break
		}
		m = m.pressOpen(*session)
	case "A":
		m = m.pressTransfer()
	case "t":
		if m.showSessions || m.showAll || m.showHits {
			session := m.selectedSession()
			if session == nil {
				break
			}
			if session.State == "LOST" {
				m.notice, m.noticeErr = "lost sessions have no transcript to transplant", true
				break
			}
			m.tpSessionID = session.ID
			m.tpSource = "session " + session.ID
		} else {
			if m.fCursor >= len(m.folders) || m.folders[m.fCursor].Pseudo {
				break
			}
			m.tpSessionID = ""
			m.tpProject = m.folders[m.fCursor].Path
			m.tpSource = "project " + tildePath(m.tpProject)
		}
		m.tpInput = m.root + string(os.PathSeparator)
		m.tpPlan = nil
		m.tpCopy = false
		m.showTransplant = true
	case "up", "k":
		m.setCursor(m.currentCursor() - 1)
	case "down", "j":
		m.setCursor(m.currentCursor() + 1)
	case "pgup":
		m.setCursor(m.currentCursor() - m.pageSize())
	case "pgdown":
		m.setCursor(m.currentCursor() + m.pageSize())
	case "g":
		m.setCursor(0)
	case "G":
		m.setCursor(1 << 30)
	case "enter", "l", "right":
		if m.showHits || m.showSessions || m.showAll {
			(&m).openDetail()
		} else if m.fCursor < len(m.folders) {
			m.trail = append(m.trail, m.root)
			m.root = m.folders[m.fCursor].Path
			m.resetPanes()
			m.rebuild()
		}
	case "esc", "backspace", "h", "left":
		// Select mode is a modal overlay on whatever pane it was entered from,
		// so esc/back must leave it first — before any pane navigation.
		if m.selectMode {
			m.selectMode, m.selected = false, nil
			return m, nil
		}
		if m.showHits {
			m.showHits = false
			return m, nil
		}
		if m.query != "" {
			m.query = ""
			m.rebuild()
			return m, nil
		}
		// Leave the current pane first, but never land on an empty pane:
		// at a leaf folder (sessions only) back means up.
		if m.showAll {
			m.showAll = false
			m.showSessions = len(m.folders) == 0 && m.sessionCount() > 0
			m.setCursor(m.currentCursor())
			return m, nil
		}
		if m.showSessions && len(m.folders) > 0 {
			m.showSessions = false
			m.setCursor(m.currentCursor())
			return m, nil
		}
		if m.groupOpen != nil && len(m.trail) == 0 && m.root == m.scopeRoot {
			return m.exitGroupScope(), nil
		}
		m.goUp()
	}
	return m, nil
}

// pressRescue opens the restore or rescue dialog for a session — the r key,
// shared by the list and the inspector.
func (m model) pressRescue(session Session) model {
	switch session.State {
	case "MISSING_SOURCE":
		m.confirmRestore = &session
		m.confirmSel = 1
	case "LOST":
		m.confirmRescue = &session
		m.rescueHow = false
		m.confirmSel = m.rescueDefaultSel(session)
	}
	return m
}

// pressOpen jumps to a live session or offers to resume a closed one — the
// o key, shared by the list and the inspector.
func (m model) pressOpen(session Session) model {
	switch {
	case session.LiveStatus != "" && session.LivePID > 0:
		// Open somewhere: jump to its window.
		if err := focusSession(session.LivePID); err != nil {
			m.noticeErr = true
			if errors.Is(err, focus.ErrNotAuthorized) {
				focus.OpenAutomationSettings()
				m.notice = "macOS blocked the jump — in the Settings pane just opened, " +
					"enable your terminal under Automation, then press o again"
			} else {
				m.notice = "jump failed: " + err.Error()
			}
		} else {
			m.notice = "brought the session's window to the front"
		}
	case session.State == "LOST":
		// The original is never resumable — but its rebuilds are, so o
		// routes there instead of dead-ending: straight to the resume
		// dialog for a single rebuild, a chooser when there are several.
		switch rebuilds := m.validRebuilds(session); len(rebuilds) {
		case 0:
			m.notice, m.noticeErr = "lost sessions have no transcript to resume", true
		case 1:
			copied := *m.sessionByID(rebuilds[0])
			m.confirmResume = &copied
			m.resumeHeading = "Lost original — resume its rebuild " + copied.ID[:8] + "…?"
			m.confirmSel = 2
		default:
			copied := session
			m.rebuildChoice = &copied
			m.confirmSel = len(rebuilds) // Cancel default
		}
	case session.SourcePath == "":
		m.notice, m.noticeErr = "backup-only session — restore it first (r), then resume", true
	default:
		// Closed: confirm before spawning a window to resume it.
		m.confirmResume = &session
		m.confirmSel = 2
	}
	return m
}

// validRebuilds returns the reconstructions of an original that still
// exist in the scan, newest first.
func (m model) validRebuilds(session Session) []string {
	var out []string
	for _, id := range session.RebuiltAs {
		if m.sessionByID(id) != nil {
			out = append(out, id)
		}
	}
	return out
}

// spinGlyph is the current busy-spinner frame.
func (m model) spinGlyph() string {
	return spinFrames[m.spinFrame%len(spinFrames)]
}

// shortModel trims an ollama tag suffix for display (nomic-embed-text:latest → nomic-embed-text).
func shortModel(name string) string {
	if i := strings.IndexByte(name, ':'); i > 0 && name[i:] == ":latest" {
		return name[:i]
	}
	return name
}

// sessionByID finds a session anywhere in the scan.
func (m model) sessionByID(id string) *Session {
	for _, project := range m.projects {
		for i := range project.Sessions {
			if project.Sessions[i].ID == id {
				return &project.Sessions[i]
			}
		}
	}
	return nil
}

// pressBulkRescue opens the folder-level rescue dialog for the folder
// under the cursor. Only the folder's DIRECT lost sessions (the project
// at exactly this path) are eligible — nested ones are counted and
// named, never acted on.
func (m model) pressBulkRescue() model {
	if m.fCursor >= len(m.folders) || m.folders[m.fCursor].Pseudo {
		return m
	}
	folder := m.folders[m.fCursor]
	var lost []Session
	claude, directLost, recovered := 0, 0, 0
	for _, project := range m.projects {
		if project.Path != folder.Path {
			continue
		}
		for _, session := range project.Sessions {
			if session.State != "LOST" {
				continue
			}
			directLost++
			// Already-recovered originals are skipped: they have a
			// surviving reconstruction, so rescuing again would only
			// make a duplicate.
			if len(m.validRebuilds(session)) > 0 {
				recovered++
				continue
			}
			session.ProjectPath = project.Path
			lost = append(lost, session)
			if session.Target == "claude" {
				claude++
			}
		}
	}
	nested := folder.Lost - directLost
	if nested < 0 {
		nested = 0
	}
	if len(lost) == 0 {
		switch {
		case recovered > 0 && nested > 0:
			m.notice, m.noticeErr = fmt.Sprintf("all lost sessions directly in %s are already recovered — %d more are in subfolders", folder.Name, nested), true
		case recovered > 0:
			m.notice, m.noticeErr = fmt.Sprintf("all lost sessions directly in %s are already recovered", folder.Name), true
		case nested > 0:
			m.notice, m.noticeErr = fmt.Sprintf("no lost sessions directly in %s — %d are in subfolders, open one to rescue them", folder.Name, nested), true
		default:
			m.notice, m.noticeErr = "no lost sessions in "+folder.Name, true
		}
		return m
	}
	m.confirmBulk = &bulkRescue{folder: folder.Name, path: folder.Path, lost: lost, nested: nested, recovered: recovered, claude: claude}
	m.bulkFolder = folder.Name
	m.confirmSel = len(m.bulkButtons(*m.confirmBulk)) - 1 // Cancel default
	return m
}

// pressBulkRescueSelected opens the bulk rescue dialog over the lost
// sessions currently selected in select mode. Like the folder path,
// already-recovered originals are skipped, and non-lost selections are
// simply ignored (only lost sessions can be rescued).
func (m model) pressBulkRescueSelected() model {
	byID := m.sessionIndex()
	var lost []Session
	claude, recovered := 0, 0
	for id := range m.selected {
		session, ok := byID[id]
		if !ok || session.State != "LOST" {
			continue
		}
		if len(m.validRebuilds(session)) > 0 {
			recovered++
			continue
		}
		lost = append(lost, session)
		if session.Target == "claude" {
			claude++
		}
	}
	if len(lost) == 0 {
		if recovered > 0 {
			m.notice, m.noticeErr = "every lost session in the selection is already recovered", true
		} else {
			m.notice, m.noticeErr = "no lost sessions selected — check some ✕ lost sessions to bulk-recover", true
		}
		return m
	}
	sort.Slice(lost, func(i, j int) bool { return lost[i].Modified.After(lost[j].Modified) })
	m.confirmBulk = &bulkRescue{folder: fmt.Sprintf("the selection (%d)", len(lost)), path: m.root, lost: lost, recovered: recovered, claude: claude, selection: true}
	m.bulkFolder = "selection"
	m.confirmSel = len(m.bulkButtons(*m.confirmBulk)) - 1 // Cancel default
	return m
}

// bulkButtons: rebuild is claude-only, export covers both agents.
func (m model) bulkButtons(b bulkRescue) []string {
	if b.claude > 0 {
		return []string{"Rebuild all", "Rebuild with AI all", "Export all", "Cancel"}
	}
	return []string{"Export all", "Cancel"}
}

// allProjectSessions flattens every project's sessions machine-wide.
// "What is open" is a global fact, so snapshots must span all projects
// rather than only the current browse root.
func allProjectSessions(projects []*Project) []Session {
	var all []Session
	for _, project := range projects {
		for _, session := range project.Sessions {
			session.ProjectPath = project.Path
			all = append(all, session)
		}
	}
	return all
}

// sessionIndex maps every session id (across all projects) to its
// record — groups are cross-project, so lookups span the whole scan.
func (m model) sessionIndex() map[string]Session {
	byID := map[string]Session{}
	for _, project := range m.projects {
		for _, session := range project.Sessions {
			session.ProjectPath = project.Path
			byID[session.ID] = session
		}
	}
	return byID
}

// groupRow is one line of the groups page: a group (index into m.groups)
// or the weekly section's fold/unfold header.
type groupRow struct {
	header bool
	idx    int
}

// groupRows lays out the groups page: the auto and manual groups, then —
// when any exist — the weekly section header and, unless folded, the
// weekly groups (newest week first; sortGroups keeps them last).
func (m model) groupRows() []groupRow {
	var rows []groupRow
	for i, g := range m.groups {
		if g.Week == "" {
			rows = append(rows, groupRow{idx: i})
		}
	}
	if m.weeklyCount() == 0 {
		return rows
	}
	rows = append(rows, groupRow{header: true, idx: -1})
	if !m.weeklyCollapsed {
		for i, g := range m.groups {
			if g.Week != "" {
				rows = append(rows, groupRow{idx: i})
			}
		}
	}
	return rows
}

func (m model) weeklyCount() int {
	n := 0
	for _, g := range m.groups {
		if g.Week != "" {
			n++
		}
	}
	return n
}

// cursorGroup returns the group under the groups-page cursor; false on the
// weekly header or an empty page.
func (m model) cursorGroup() (Group, bool) {
	rows := m.groupRows()
	if m.gCursor >= len(rows) || rows[m.gCursor].header {
		return Group{}, false
	}
	return m.groups[rows[m.gCursor].idx], true
}

// manualGroupNames lists user groups (excluding the auto and weekly
// groups, which are maintained automatically, not hand-curated).
func manualGroupNames(groups []Group) []string {
	var names []string
	for _, g := range groups {
		if !g.Auto && g.Week == "" {
			names = append(names, g.Name)
		}
	}
	return names
}

// mergeTargets lists manual groups other than the named source — the
// valid destinations for a merge (auto and weekly groups never are).
func (m model) mergeTargets(source string) []string {
	var out []string
	for _, g := range m.groups {
		if !g.Auto && g.Week == "" && g.Name != source {
			out = append(out, g.Name)
		}
	}
	return out
}

// handleGroupNaming edits and commits a group name for the new /
// snapshot / add-new flows.
func (m model) handleGroupNaming(msg tea.KeyMsg) model {
	switch msg.String() {
	case "esc":
		if m.groupNaming == "addnew" {
			m.addIDs, m.agCursor, m.selected = nil, 0, nil
		}
		m.groupNaming, m.groupInput = "", ""
	case "backspace":
		if r := []rune(m.groupInput); len(r) > 0 {
			m.groupInput = string(r[:len(r)-1])
		}
	case "enter":
		name := strings.TrimSpace(m.groupInput)
		if name != "" && name != autoGroupName {
			switch m.groupNaming {
			case "new":
				m.groups, _ = addSessionToGroup(m.cfg, m.groups, name, "") // empty group
				m.groups = removeSessionFromGroup(m.cfg, m.groups, name, "")
			case "snapshot":
				var n int
				m.groups, n = snapshotOpen(m.cfg, m.groups, allProjectSessions(m.projects), name)
				m.notice = fmt.Sprintf("snapshotted %d open session(s) → “%s”", n, name)
			case "saveas":
				for _, id := range m.saveAsIDs {
					m.groups, _ = addSessionToGroup(m.cfg, m.groups, name, id)
				}
				m.notice = fmt.Sprintf("saved %d session(s) → new group “%s”", len(m.saveAsIDs), name)
				m.saveAsIDs = nil
				if m.groupOpen != nil {
					if i := groupByName(m.groups, m.groupOpen.Name); i >= 0 {
						m.groupOpen = &m.groups[i]
					}
				}
			case "addnew":
				added := 0
				if len(m.addIDs) > 0 {
					m.groups, added = addSessionsToGroup(m.cfg, m.groups, name, m.addIDs)
				}
				m.notice = fmt.Sprintf("added %d session(s) to new group “%s”", added, name)
				m.addIDs, m.agCursor, m.selected, m.selectMode = nil, 0, nil, false
			}
		}
		m.groupNaming, m.groupInput = "", ""
	default:
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			m.groupInput += msg.String()
		}
	}
	return m
}

// runResumeAll spawns a new terminal window resuming each closed member
// of a group (open members are already running).
func (m model) runResumeAll(grp Group) model {
	return m.runResumeSessions(groupMembers(grp, m.sessionIndex()))
}

// runResumeSessions spawns a new terminal window resuming each closed
// session in the set. Already-open sessions are left alone (counted), and
// lost originals are skipped — they have no transcript to resume.
func (m model) runResumeSessions(members []Session) model {
	ok, failed, live, lost := 0, 0, 0, 0
	for _, s := range members {
		switch {
		case s.LiveStatus != "" && s.LivePID > 0:
			live++
			continue
		case s.State == "LOST":
			lost++
			continue
		}
		project := s.ProjectPath
		if project == "" {
			project = m.root
		}
		if err := spawnWindow(resumeCommand(s, project)); err != nil {
			failed++
		} else {
			ok++
		}
	}
	m.notice = fmt.Sprintf("resuming %d session(s) in new windows", ok)
	if live > 0 {
		m.notice += fmt.Sprintf(" (%d already open)", live)
	}
	if lost > 0 {
		m.notice += fmt.Sprintf(" — %d lost skipped", lost)
	}
	if failed > 0 {
		m.notice += fmt.Sprintf(" — %d failed", failed)
		m.noticeErr = true
	}
	return m
}

// pressResumeSelected opens the resume-all confirmation for the sessions
// currently checked in select mode.
func (m model) pressResumeSelected() model {
	byID := m.sessionIndex()
	var members []Session
	for id := range m.selected {
		if s, ok := byID[id]; ok {
			members = append(members, s)
		}
	}
	if len(members) == 0 {
		m.notice, m.noticeErr = "no sessions selected to open", true
		return m
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Modified.After(members[j].Modified) })
	m.confirmResumeSel = members
	m.confirmSel = 1 // Cancel default
	return m
}

func (m model) selectedSession() *Session {
	switch {
	case m.showHits:
		if m.hCursor < len(m.hits) {
			return &m.hits[m.hCursor].Session
		}
	case m.showAll:
		if m.aCursor < len(m.allSessions) {
			return &m.allSessions[m.aCursor]
		}
	case m.showSessions:
		if m.sCursor < len(m.visible) {
			return &m.visible[m.sCursor]
		}
	}
	return nil
}

func (m *model) resetPanes() {
	m.fCursor, m.fOffset, m.sCursor, m.sOffset, m.aCursor, m.aOffset = 0, 0, 0, 0, 0, 0
	m.showSessions = false
	m.showAll = false
}

func (m *model) goUp() {
	target := ""
	if len(m.trail) > 0 {
		target = m.trail[len(m.trail)-1]
		m.trail = m.trail[:len(m.trail)-1]
	} else if parent := parentDir(m.root); parent != m.root {
		target = parent
	}
	if target == "" {
		return
	}
	m.root = target
	m.resetPanes()
	m.rebuild()
}

func parentDir(path string) string {
	if !strings.HasPrefix(path, string(os.PathSeparator)) {
		return path // pseudo root; only the trail can leave it
	}
	parent := path
	if idx := strings.LastIndex(path, string(os.PathSeparator)); idx > 0 {
		parent = path[:idx]
	} else if idx == 0 && path != string(os.PathSeparator) {
		parent = string(os.PathSeparator)
	}
	return parent
}

func (m *model) setCursor(position int) {
	if position < 0 {
		position = 0
	}
	if position > m.itemCount()-1 {
		position = max(0, m.itemCount()-1)
	}
	switch {
	case m.showHits:
		m.hCursor = position
		m.hOffset = clampOffset(m.hOffset, position, m.pageSize())
	case m.showAll:
		m.aCursor = position
		m.aOffset = clampOffset(m.aOffset, position, m.pageSize())
	case m.showSessions:
		m.sCursor = position
		m.sOffset = clampOffset(m.sOffset, position, m.pageSize())
	default:
		m.fCursor = position
		m.fOffset = clampOffset(m.fOffset, position, m.pageSize())
	}
}

func (m model) pageSize() int { return max(4, m.height-6) }

// buildVersion is the installed build's identity, shown faintly in the
// footer: the release version when stamped, else the commit.
func buildVersion() string {
	if v := version.Version; v != "" && v != "dev" {
		return v
	}
	commit := version.Commit
	if len(commit) > 7 {
		commit = commit[:7]
	}
	if commit == "unknown" {
		return ""
	}
	return commit
}

// nameWidth is the flexible folder-name column: everything the fixed
// columns don't use.
func (m model) nameWidth() int { return max(24, m.width-46) }

// titleWidth is the flexible session-title column; the all pane reserves
// room for the IN column.
func (m model) titleWidth() int {
	width := m.width - 54 - m.accountColumns() // state, agent, account, model, size, modified columns
	if m.showAll {
		width -= 31
	}
	return max(24, width)
}

// displayModel compacts a model id for column display.
func displayModel(model string) string {
	if model == "" {
		return "-"
	}
	model = strings.TrimPrefix(model, "claude-")
	if idx := strings.LastIndex(model, "-20"); idx > 0 && len(model)-idx >= 9 {
		model = model[:idx]
	}
	return model
}

func clampOffset(offset int, cursor int, page int) int {
	if cursor < offset {
		return cursor
	}
	if cursor >= offset+page {
		return cursor - page + 1
	}
	return offset
}

// View draws the frame with any mouse selection highlighted.
func (m model) View() string {
	return m.highlight(m.frame())
}

func (m model) frame() string {
	if m.detail != nil {
		return m.detailView()
	}
	if m.updateOffer != "" {
		body := []string{
			"A new version of SessionProtect is available.",
			"",
			styleDim.Render("current  ") + version.Version,
			styleDim.Render("latest   ") + styleOK.Render(m.updateOffer),
		}
		if m.updateBrew {
			body = append(body, "",
				styleDim.Render("installed via Homebrew — this runs, in your terminal:"),
				"  "+styleBold.Render(update.BrewUpgradeCommand))
			if m.updateBusy {
				body = append(body, "", styleDim.Render("upgrading …"))
			}
			return m.dialog("Update to "+m.updateOffer+"?", body, "Upgrade with brew", "Later")
		}
		if m.updateBusy {
			body = append(body, "", styleDim.Render("updating …"))
		}
		return m.dialog("Update to "+m.updateOffer+"?", body, "Update", "Later")
	}
	if m.rebuildChoice != nil {
		original := *m.rebuildChoice
		title := original.Title
		if title == "" {
			title = original.ID
		}
		rebuilds := m.validRebuilds(original)
		body := []string{
			styleDim.Render("✕ ") + truncate(title, 68),
			styleDim.Render("this lost original has several reconstructions — resume which?"),
			"",
		}
		labels := make([]string, 0, len(rebuilds)+1)
		for _, id := range rebuilds {
			line := "  ⟳ " + id[:8] + "…"
			if rebuilt := m.sessionByID(id); rebuilt != nil {
				line += styleDim.Render("  " + ago(rebuilt.Modified) + "  " + truncate(tildePath(rebuilt.ProjectPath), 48))
			}
			body = append(body, line)
			labels = append(labels, id[:8]+"…")
		}
		labels = append(labels, "Cancel")
		return m.dialog("Resume which rebuild?", body, labels...)
	}
	if m.confirmResume != nil {
		session := *m.confirmResume
		title := session.CustomName
		if title == "" {
			title = session.Title
		}
		if title == "" {
			title = session.ID
		}
		project := session.ProjectPath
		if project == "" {
			project = m.root
		}
		heading, last := "Open session?", "Cancel"
		if m.resumeHeading != "" {
			heading, last = m.resumeHeading, "Later"
		}
		return m.dialog(heading,
			[]string{
				truncate(title, 70),
				styleDim.Render("in    ") + truncate(tildePath(project), 64),
				styleDim.Render("runs  ") + truncate(resumeCommand(session, project), 64),
			}, "New window", "This terminal", last)
	}
	if m.rescueAI != nil {
		session := *m.rescueAI
		title := session.Title
		if title == "" {
			title = session.ID
		}
		model := "—"
		if len(m.rescueModels) > 0 {
			model = m.rescueModels[m.rescueModel].Label()
		}
		lead := styleDim.Render("✕ ") + truncate(title, 68)
		if len(m.bulkTargets) > 0 {
			lead = styleBold.Render(fmt.Sprintf("%d sessions · %d model calls (bounded)", len(m.bulkTargets), len(m.bulkTargets)))
		}
		body := []string{
			lead,
			"",
			" model  " + styleDim.Render("‹ ") + styleBold.Render(model) + styleDim.Render(" ›") +
				styleDim.Render("   ↑/↓ change"),
			"",
			styleDim.Render("The model reads your surviving prompts and writes a reconstruction"),
			styleDim.Render("brief — clearly marked AI-inferred — as the session's final message."),
			styleDim.Render("Original responses are NOT recovered or invented."),
		}
		if m.rescueBusy {
			busy := m.spinGlyph() + " synthesizing with " + model + " … usually well under a minute"
			body = append(body, "", styleStale.Render(busy),
				styleDim.Render("quitting now abandons the rebuild — nothing would be written"))
			if m.rescueQuitArm {
				body = append(body, styleStale.Render("ctrl+c again to abandon the rebuild and quit"))
			}
		}
		heading := "Rebuild with AI?"
		if len(m.bulkTargets) > 0 {
			heading = "Rebuild all with AI?"
		}
		return m.dialog(heading, body, "Rebuild", "Cancel")
	}
	if m.rescueDest != nil {
		session := *m.rescueDest
		title := session.Title
		if title == "" {
			title = session.ID
		}
		heading := map[string]string{
			"export":     "Export prompts — where?",
			"rebuild":    "Rebuild — into which project directory?",
			"rebuild-ai": "Rebuild with AI — into which project directory?",
		}[m.rescueAction]
		expanded := expandTilde(strings.TrimSpace(m.rescueInput))
		note := styleDim.Render("directory exists")
		if !dirIsPresent(expanded) {
			note = styleStale.Render("will be created on confirm")
		}
		detail := "the rebuilt session resumes here; default is the original project dir"
		if m.rescueAction == "export" {
			detail = "writes " + session.ID + ".md; default is the project dir (or the backup root)"
		}
		leadLine := styleDim.Render("✕ ") + truncate(title, 68)
		if len(m.bulkTargets) > 0 {
			leadLine = styleBold.Render(fmt.Sprintf("%d sessions → one directory", len(m.bulkTargets)))
		}
		body := []string{
			leadLine,
			"",
			styleActive.Render(truncate(m.rescueInput, 72)) + "  " + note,
			"",
		}
		switch m.rescueMode {
		case "filter":
			body = append(body, "  /"+m.rescueFilter+"▌", "")
		case "jump":
			body = append(body, "  go to: "+m.rescueFilter+"▌"+styleDim.Render("  (enter jumps there)"), "")
		}
		if m.rescueNaming {
			body = append(body,
				"  new folder: "+m.rescueName+"▌",
				"",
				styleDim.Render(truncate(detail, 74)))
			return m.inputDialog(heading, body, "type name · enter add · esc cancel")
		}
		subdirs := m.rescueSubdirs()
		row := func(index int, label string, style lipgloss.Style) string {
			if index == m.rescueCursor {
				return styleCursor.Render("❯ " + label)
			}
			return "  " + style.Render(label)
		}
		rows := []string{
			row(0, "✓ use this directory", styleBold),
			row(1, "..", styleDim),
		}
		const window = 8
		first, last := 0, len(subdirs)
		if len(subdirs) > window {
			first = max(0, min(m.rescueCursor-2-window/2, len(subdirs)-window))
			last = first + window
		}
		if first > 0 {
			rows = append(rows, styleDim.Render(fmt.Sprintf("    … %d above", first)))
		}
		for i := first; i < last; i++ {
			rows = append(rows, row(i+2, subdirs[i]+"/", lipgloss.NewStyle()))
		}
		if last < len(subdirs) {
			rows = append(rows, styleDim.Render(fmt.Sprintf("    … %d more", len(subdirs)-last)))
		}
		rows = append(rows, row(len(subdirs)+2, "+ new folder…", styleDim))
		body = append(body, rows...)
		body = append(body, "", styleDim.Render(truncate(detail, 74)))
		return m.inputDialog(heading, body, "↑/↓ choose · enter confirm · → open · ← up · / filter · ~ jump to path")
	}
	if m.xfer != nil {
		return m.transferView()
	}
	if m.confirmDelGroup != nil {
		grp := *m.confirmDelGroup
		body := []string{
			styleBold.Render("“"+grp.Name+"”") + styleDim.Render(fmt.Sprintf(" — %d session(s)", len(grp.Sessions))),
			"",
			styleDim.Render("removes the group only — the sessions themselves are untouched"),
		}
		return m.dialog("Delete this group?", body, "Delete", "Cancel")
	}
	if m.mergeSource != nil {
		targets := m.mergeTargets(m.mergeSource.Name)
		body := []string{
			styleDim.Render("merge ") + styleBold.Render(m.mergeSource.Name) +
				styleDim.Render(fmt.Sprintf(" (%d session(s)) into:", len(m.mergeSource.Sessions))),
			"",
		}
		for i, name := range targets {
			row := "  " + name
			if i == m.mgCursor {
				row = styleCursor.Render("❯ " + name)
			}
			body = append(body, row)
		}
		body = append(body, "", styleDim.Render("union — both groups kept; delete the source after if you want"))
		return m.inputDialog("Merge into which group?", body, "↑/↓ choose · enter merge · esc cancel")
	}
	if len(m.addIDs) > 0 && m.groupNaming != "addnew" {
		names := manualGroupNames(m.groups)
		body := []string{styleDim.Render("add ") + truncate(m.addLabel, 60), ""}
		for i, name := range names {
			row := "  " + name
			if i == m.agCursor {
				row = styleCursor.Render("❯ " + name)
			}
			body = append(body, row)
		}
		newRow := "  ＋ new group"
		if m.agCursor == len(names) {
			newRow = styleCursor.Render("❯ ＋ new group")
		}
		body = append(body, newRow)
		return m.inputDialog("Add to which group?", body, "↑/↓ choose · enter add · esc cancel")
	}
	if m.confirmResumeAll != nil {
		grp := *m.confirmResumeAll
		members := groupMembers(grp, m.sessionIndex())
		closed := 0
		for _, s := range members {
			if s.LiveStatus == "" {
				closed++
			}
		}
		body := []string{
			styleBold.Render(fmt.Sprintf("“%s” — %d session(s)", grp.Name, len(members))),
			styleDim.Render(fmt.Sprintf("%d will open in new terminal windows (%d already open)", closed, len(members)-closed)),
		}
		return m.dialog("Resume all in this group?", body, "Resume all", "Cancel")
	}
	if m.confirmResumeSel != nil {
		members := m.confirmResumeSel
		closed, live, lost := 0, 0, 0
		for _, s := range members {
			switch {
			case s.LiveStatus != "" && s.LivePID > 0:
				live++
			case s.State == "LOST":
				lost++
			default:
				closed++
			}
		}
		body := []string{
			styleBold.Render(fmt.Sprintf("%d selected session(s)", len(members))),
			styleDim.Render(fmt.Sprintf("%d will open in new terminal windows (%d already open)", closed, live)),
		}
		if lost > 0 {
			body = append(body, styleStale.Render(fmt.Sprintf("%d lost — skipped (no transcript to resume)", lost)))
		}
		return m.dialog("Resume all selected sessions?", body, "Resume all", "Cancel")
	}
	if m.indexBusy {
		done, total := int64(0), int64(0)
		if m.indexProg != nil {
			done, total = m.indexProg.done.Load(), m.indexProg.total.Load()
		}
		line := m.spinGlyph() + " building semantic index …"
		if total > 0 {
			line = fmt.Sprintf("%s embedding %d/%d  (%d%%)", m.spinGlyph(), done, total, done*100/total)
		} else if total == 0 && done == 0 {
			line = m.spinGlyph() + " scanning sessions …"
		}
		body := []string{
			styleStale.Render(line),
			"",
			styleDim.Render("one-time, local; incremental after this. ctrl+g will search by meaning"),
		}
		return m.inputDialog("Semantic index", body, "please wait · ctrl+c quits sp")
	}
	if m.confirmIndex {
		count, model := m.semanticCount, m.semanticModel
		total := 0
		for _, p := range m.projects {
			total += len(p.Sessions)
		}
		lead := fmt.Sprintf("embed %d sessions locally for meaning-based search", total)
		if count > 0 {
			lead = fmt.Sprintf("refresh the index (%d already embedded via %s)", count, shortModel(model))
		}
		body := []string{
			styleBold.Render(lead),
			"",
			styleDim.Render("runs your local embedder once; the search path then only reads it"),
			styleDim.Render("nothing leaves your machine · re-run anytime to pick up new sessions"),
		}
		return m.dialog("Build semantic search index?", body, "Build", "Cancel")
	}
	if m.bulkBusy {
		body := []string{
			styleStale.Render(m.spinGlyph() + " rescuing sessions in parallel …"),
			"",
			styleDim.Render("each writes as it finishes; anything done is kept if you quit"),
		}
		return m.inputDialog("Working", body, "please wait · ctrl+c quits sp")
	}
	if m.confirmBulk != nil {
		bulk := *m.confirmBulk
		labels := m.bulkButtons(bulk)
		describe := map[string][2]string{
			"Rebuild all":         {"rebuild every lost session here into one chosen directory,", "each a new resumable session; the originals stay marked lost"},
			"Rebuild with AI all": {"the same, plus an AI brief per session — you pick the model;", "runs several model calls at once (bounded), can take a minute"},
			"Export all":          {"write every lost session's surviving prompts to markdown", "files in one chosen directory"},
			"Cancel":              {"closes this dialog without touching anything", ""},
		}
		desc := describe[labels[min(m.confirmSel, len(labels)-1)]]
		var body []string
		title := "Rescue all lost sessions in this folder?"
		if bulk.selection {
			title = "Rescue the selected lost sessions?"
			body = []string{
				styleBold.Render(fmt.Sprintf("%d lost session(s) checked in select mode", len(bulk.lost))),
				styleDim.Render("only lost sessions are rescued — any other checked sessions are ignored"),
			}
		} else {
			body = []string{
				styleBold.Render(fmt.Sprintf("%d lost session(s) directly in %s", len(bulk.lost), bulk.folder)),
				styleDim.Render("this folder only — nested subfolders are never included"),
			}
			if bulk.nested > 0 {
				body = append(body, styleStale.Render(fmt.Sprintf("(%d more lost sessions live in subfolders — open one to rescue those)", bulk.nested)))
			}
		}
		if bulk.recovered > 0 {
			body = append(body, styleRecover.Render(fmt.Sprintf("(%d already recovered — skipped)", bulk.recovered)))
		}
		if bulk.claude > 0 && bulk.claude < len(bulk.lost) {
			body = append(body, styleDim.Render(fmt.Sprintf("%d claude · %d codex — rebuild acts on claude only, export on both", bulk.claude, len(bulk.lost)-bulk.claude)))
		}
		body = append(body, "", styleDim.Render(desc[0]), styleDim.Render(desc[1]),
			styleDim.Render("all rescue into ONE destination you pick next"))
		return m.dialog(title, body, labels...)
	}
	if m.confirmRescue != nil {
		session := *m.confirmRescue
		title := session.Title
		if title == "" {
			title = session.ID
		}
		// The description follows the highlighted button; both lines are
		// always present so the dialog never changes height.
		describe := map[string][2]string{
			"Resume": {
				"opens the resume dialog for the existing reconstruction —",
				"the resumable descendant of this lost original",
			},
			"Rebuild…": {
				"reconstruction options: a mechanical replay of your prompts, or",
				"one with an AI-written brief of where the work stood (next page)",
			},
			"Rebuild": {
				"creates a NEW resumable session from your prompts; lost responses",
				"appear as [response lost] — the original stays marked lost",
			},
			"Rebuild with AI": {
				"rebuilds the session AND adds a model-written brief of where the",
				"work stood — you pick the model; the original stays marked lost",
			},
			"Export prompts": {
				"writes the surviving prompts to a markdown file you can keep",
				"anywhere — re-runnable; the original stays marked lost",
			},
			"Back": {
				"returns to the previous page",
				"",
			},
			"Cancel": {
				"closes this dialog without touching anything",
				"",
			},
		}
		labels := m.rescueButtons(session)
		heading := "Rescue lost session?"
		if m.rescueHow {
			labels = rescueHowButtons()
			heading = "Rebuild how?"
		}
		desc := describe[labels[min(m.confirmSel, len(labels)-1)]]
		body := []string{
			styleDim.Render("✕ ") + truncate(title, 68),
			styleDim.Render(fmt.Sprintf("%d prompt(s) survive in the agent's history; the transcript is gone", session.Prompts)),
		}
		if len(session.RebuiltAs) > 0 {
			body = append(body, "", styleRecover.Render("already rebuilt — resumable now:"))
			for i, id := range session.RebuiltAs {
				if i == 2 && len(session.RebuiltAs) > 3 {
					body = append(body, styleDim.Render(fmt.Sprintf("  … and %d more", len(session.RebuiltAs)-i)))
					break
				}
				line := "  ⟳ " + id[:8] + "…"
				if rebuilt := m.sessionByID(id); rebuilt != nil {
					line += styleDim.Render("  " + ago(rebuilt.Modified) + "  " + truncate(tildePath(rebuilt.ProjectPath), 44))
				}
				body = append(body, line)
			}
			body = append(body, styleDim.Render("  rebuilding again creates ANOTHER session mapped to this original"))
		}
		body = append(body, "",
			styleDim.Render(desc[0]),
			styleDim.Render(desc[1]),
			styleDim.Render("(each action then asks where to write)"))
		return m.dialog(heading, body, labels...)
	}
	if m.confirmRestore != nil {
		session := *m.confirmRestore
		dest, _, err := restoreDest(m.cfg, session)
		if err != nil {
			dest = "unresolvable: " + err.Error()
		}
		title := session.CustomName
		if title == "" {
			title = session.Title
		}
		if title == "" {
			title = session.ID
		}
		return m.dialog("Restore session?",
			[]string{
				styleRecover.Render("✝ ") + truncate(title, 68),
				styleDim.Render("from  ") + truncate(tildePath(session.BackupPath), 64),
				styleDim.Render("to    ") + truncate(tildePath(dest), 64),
			}, "Restore", "Cancel")
	}
	if m.showMenu {
		return m.menuView()
	}
	if m.showGroups {
		return m.groupsView()
	}
	if m.showTransplant {
		return m.transplantView()
	}
	if m.showAsk {
		return m.askView()
	}
	if m.showFilter {
		return m.filterView()
	}
	if m.showHits {
		return m.hitsView()
	}
	var b strings.Builder

	// Distinct sessions under the root. A session whose cwd changed lives
	// in two projects, so summing per-folder counts would count it twice;
	// AllUnder dedupes by id, matching the all-nested pane exactly.
	total := len(AllUnder(m.projects, m.root))
	name := m.root
	if idx := strings.LastIndex(m.root, string(os.PathSeparator)); idx >= 0 && len(m.root) > idx+1 {
		name = m.root[idx+1:]
	}
	beneath := fmt.Sprintf("  total nested sessions %d ", total)
	countStyle := styleDim
	if m.showAll {
		countStyle = styleCursor // the all pane is exactly this set
	}
	crumb := "Session Explorer ▸ " + truncate(name, 40)
	if m.selectMode {
		crumb += styleActive.Render("  ✓ SELECT")
	}
	if m.groupOpen != nil {
		crumb = "Session Explorer ▸ group: " + truncate(m.groupOpen.Name, 30) + " ▸ " + truncate(name, 30)
		if m.groupShowArchived {
			crumb += styleDim.Render("  (showing archived)")
		}
	}
	left := styleHeader.Render(crumb) + countStyle.Render(beneath)
	right := m.tabBar()
	if pad := m.width - lipgloss.Width(left) - lipgloss.Width(right); pad > 0 {
		left += strings.Repeat(" ", pad)
	}
	b.WriteString(left + right + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")

	cursor := m.currentCursor()
	switch {
	case m.showAll:
		b.WriteString(styleDim.Render(fmt.Sprintf(" %-11s  %-*s %-7s %s%-12s %8s  %-8s %s",
			"STATE", m.titleWidth(), "TITLE", "AGENT", m.accountHeader(), "MODEL", "SIZE", "MODIFIED", "IN")) + "\n")
		end := min(len(m.allSessions), m.aOffset+m.pageSize())
		for i := m.aOffset; i < end; i++ {
			b.WriteString(m.allSessionRow(m.allSessions[i], i == cursor) + "\n")
		}
	case m.showSessions:
		b.WriteString(styleDim.Render(fmt.Sprintf(" %-11s  %-*s %-7s %s%-12s %8s  %s",
			"STATE", m.titleWidth(), "TITLE", "AGENT", m.accountHeader(), "MODEL", "SIZE", "MODIFIED")) + "\n")
		end := min(m.sessionCount(), m.sOffset+m.pageSize())
		for i := m.sOffset; i < end; i++ {
			b.WriteString(m.sessionRow(m.visible[i], i == cursor) + "\n")
		}
	default:
		b.WriteString(styleDim.Render(fmt.Sprintf("   %-*s  %8s  %8s  %-9s%s",
			m.nameWidth(), "FOLDER", "SESSIONS", "SIZE", "LAST USED", " HEALTH")) + "\n")
		end := min(len(m.folders), m.fOffset+m.pageSize())
		for i := m.fOffset; i < end; i++ {
			b.WriteString(m.folderRow(m.folders[i], i == cursor) + "\n")
		}
	}
	if m.itemCount() == 0 {
		empty := "  nothing here"
		if m.query != "" {
			empty = "  no matches for /" + m.query + " in this pane"
		}
		b.WriteString(styleDim.Render(empty) + "\n")
	}
	if m.notice != "" {
		noticeStyle := styleOK
		if m.noticeErr {
			noticeStyle = styleUnbacked
		}
		b.WriteString("\n " + noticeStyle.Render(truncate(m.notice, m.width-2)) + "\n")
	}

	help := "↑/↓ move · enter open · o resume · v select · w groups · + add to group · m menu · q"
	if m.groupOpen != nil {
		help = "in group “" + truncate(m.groupOpen.Name, 20) + "” · o resume · + add · - remove · e archive · z show/hide archived · w back"
	}
	if m.selectMode {
		help = fmt.Sprintf("SELECT MODE (%d) · space toggle · o open all · + add all to a group · r recover lost · v/esc exit", len(m.selected))
	}
	if m.searching {
		help = "/" + m.query + "▌   enter keep · ctrl+s transcripts · ctrl+g ai find · esc cancel"
	} else if m.query != "" {
		help = "/" + m.query + "   enter open · ctrl+s transcripts · ctrl+g ai find · esc clear"
	}
	if summary := m.filterSummary(); summary != "" && !m.searching {
		help = "f:" + summary + "   " + help
	}
	if m.hitsBusy {
		help = m.spinGlyph() + " searching transcripts for /" + m.hitsQuery + " … (first run builds the text index)"
		if m.hitsMode == "ask" {
			help = m.spinGlyph() + " asking the local model about \"" + m.hitsQuery + "\" …"
		}
	}
	// Explain the health markers on the highlighted FOLDER row — these
	// hints are about a directory (r bulk-rescues its lost sessions, t
	// transplants it), so they must not leak into the session views.
	folderPane := !m.showSessions && !m.showAll && !m.showHits
	if folderPane && !m.searching && m.query == "" && !m.hitsBusy && m.filterSummary() == "" && m.fCursor < len(m.folders) {
		if f := m.folders[m.fCursor]; f.HomeGone {
			help = "⌂! this project's directory is gone — t transplants its sessions somewhere that exists"
		} else if f.Lost > 0 {
			help = "✕N lost sessions (no transcript anywhere) — r here bulk-rescues them · enter to browse"
		}
	}

	return m.pinBottom(b.String(), help)
}

// fireContentSearch kicks the transcript search off in the background;
// the first run also builds the extracted-text cache.
func (m model) fireContentSearch() (tea.Model, tea.Cmd) {
	m.hitsBusy = true
	m.hitsQuery = m.query
	cfg, query := m.cfg, m.query
	scope := AllUnder(m.projects, m.root)
	return m, tea.Batch(spin(), func() tea.Msg { return hitsMsg(ContentSearch(cfg, scope, query)) })
}

func (m model) transplantOptions() transplant.Options {
	return transplant.Options{
		SessionID: m.tpSessionID,
		Project:   m.tpProject,
		To:        strings.TrimSpace(m.tpInput),
		Copy:      m.tpCopy,
	}
}

// fireTransplant commits the pre-move state to backup, applies the plan,
// then commits the transplanted state — both ends land in git history.
func (m model) fireTransplant() (tea.Model, tea.Cmd) {
	m.tpBusy = true
	cfg, plan, opts := m.cfg, m.tpPlan, m.transplantOptions()
	return m, func() tea.Msg {
		if _, err := backup.Execute(cfg, backup.Options{AllowUnencrypted: true, Action: "pre-transplant"}); err != nil {
			return transplantMsg{err: fmt.Errorf("pre-move backup: %w", err)}
		}
		if err := transplant.Apply(cfg, plan, opts); err != nil {
			return transplantMsg{err: err}
		}
		if _, err := backup.Execute(cfg, backup.Options{AllowUnencrypted: true, Action: "post-transplant"}); err != nil {
			return transplantMsg{err: fmt.Errorf("moved, but post-transplant backup failed: %w", err)}
		}
		return transplantMsg{moved: len(plan.Sessions), target: plan.TargetPath, copied: opts.Copy}
	}
}

// openAsk shows the ai find page, seeding the prompt with an active
// filter query when the prompt is empty. The backend is probed once here,
// never per frame.
func (m model) openAsk() (tea.Model, tea.Cmd) {
	m.askModels = assistModels(m.cfg.Assist)
	if len(m.askModels) == 0 {
		m.notice = "ai find needs ollama running or the claude CLI on PATH (assist.backend in config)"
		m.noticeErr = true
		return m, nil
	}
	if m.askModel >= len(m.askModels) {
		m.askModel = 0
	}
	if m.askInput == "" {
		m.askInput = m.query
	}
	m.askHistory = loadAskHistory(m.cfg)
	m.askHistSel = -1
	m.semanticCount, m.semanticModel = VecIndexStats(m.cfg)
	m.showAsk = true
	return m, nil
}

// pressBuildIndex opens the opt-in confirm for building the semantic
// index, or explains what is missing.
func (m model) pressBuildIndex() (tea.Model, tea.Cmd) {
	if m.indexBusy {
		return m, nil
	}
	if assistEmbedModel(m.cfg.Assist) == "" {
		m.notice, m.noticeErr = "semantic search needs a local embedder — run: ollama pull nomic-embed-text", true
		return m, nil
	}
	m.confirmIndex = true
	m.confirmSel = 0 // Build is the reasonable default here — it is opt-in already
	return m, nil
}

// fireIndexBuild starts the background embedding build with live progress.
func (m model) fireIndexBuild() (model, tea.Cmd) {
	prog := &indexProgress{}
	m.indexProg = prog
	m.indexBusy = true
	m.confirmIndex = false
	cfg := m.cfg
	model := assistEmbedModel(cfg.Assist)
	return m, tea.Batch(spin(), func() tea.Msg {
		count, err := BuildVecIndex(cfg, AllSessions(cfg), model, func(done, total int) {
			prog.done.Store(int64(done))
			prog.total.Store(int64(total))
		})
		return indexDoneMsg{count: count, err: err}
	})
}

// fireAsk asks the chosen local model which sessions match the
// description, grounded on keyword-scored candidates with excerpts.
func (m model) fireAsk() (tea.Model, tea.Cmd) {
	if len(m.askModels) == 0 {
		return m, nil
	}
	m.askHistSel = -1
	option := m.askModels[m.askModel]
	m.hitsBusy = true
	m.hitsMode = "ask"
	m.hitsQuery = m.askInput
	// The page stays open while the model works — closing it instantly
	// made a 10s ranking read as "enter did nothing".
	cfg, query := m.cfg, strings.TrimSpace(m.askInput)
	scope := AllUnder(m.projects, m.root)
	return m, tea.Batch(spin(), func() tea.Msg {
		candidates, rawHits, retrieval := BuildCandidates(cfg, scope, query)
		matches, err := assistRank(cfg.Assist, option, query, candidates)
		if err != nil {
			return askMsg{query: query, backend: option.Label(), err: err}
		}
		byID := map[string]Session{}
		for _, session := range scope {
			byID[session.ID] = session
		}
		var hits []Hit
		for _, match := range matches {
			if session, ok := byID[match.ID]; ok {
				hits = append(hits, Hit{Session: session, Snippet: match.Reason, Count: rawHits[match.ID]})
			}
		}
		return askMsg{query: query, retrieval: shortModel(retrieval), hits: hits, backend: option.Label()}
	})
}

// replayAsk shows a saved search's results without a model call,
// rehydrating each result against the current scan so states, badges,
// and titles are current. Returns ok=false when none of the saved
// sessions exist anymore — the caller then runs the model live.
func (m model) replayAsk(entry askHistoryEntry) (model, bool) {
	// Rehydrate against every project, not the current browse root — a
	// saved search's results are what they are, wherever you happen to
	// be standing when you replay them.
	byID := map[string]Session{}
	for _, project := range m.projects {
		for _, session := range project.Sessions {
			byID[session.ID] = session
		}
	}
	var hits []Hit
	for _, saved := range entry.Results {
		if session, ok := byID[saved.ID]; ok {
			hits = append(hits, Hit{Session: session, Snippet: saved.Reason, Count: saved.Count})
		}
	}
	if len(hits) == 0 {
		return m, false
	}
	m.showAsk = false
	m.hitsMode = "ask"
	m.hitsQuery = entry.Query
	m.hitsNote = entry.Model
	m.hitsRetrieval = ""
	m.hitsCached = entry.At
	m.hits = hits
	m.showHits = true
	m.hCursor, m.hOffset = 0, 0
	return m, true
}

// resumeCommand is the shell line a spawned window runs to pick the
// session back up in its project directory.
//
// With several claude homes the agent is pinned to the session's own home
// through env(1), which also skips any shell wrapper that picks a home by
// folder. The default home runs with CLAUDE_CONFIG_DIR removed rather than
// set to ~/.claude: the agent keys its stored login on whether the
// variable is set at all, so setting it would ask for a fresh login.
func resumeCommand(session Session, project string) string {
	agent := "claude --resume " + session.ID
	kind := targets.AgentClaude
	if session.Target == "codex" {
		agent, kind = "codex resume "+session.ID, targets.AgentCodex
	}
	if homes := targets.HomesOf(kind); len(homes) > 1 {
		home := targets.HomeForOf(kind, session.Home)
		if value, unset := home.Pin(); unset {
			agent = "env -u " + home.EnvVar() + " " + agent
		} else {
			agent = "env " + home.EnvVar() + "=" + focus.ShellQuote(value) + " " + agent
		}
	}
	return "cd " + focus.ShellQuote(project) + " && " + agent
}

// openDetail loads the inspector for the selected session.
func (m *model) openDetail() {
	session := m.selectedSession()
	if session == nil {
		return
	}
	m.detail = session
	m.tailKeep = transcriptKeep
	if session.State == "LOST" {
		m.detailData = LoadLostDetail(session.Home, session.ID)
	} else {
		m.detailData = LoadDetail(*session)
	}
	m.buildTailLines()
}

// menuView is the tabbed home of everything that is not navigation:
// usage stats, the activity log, and the full key reference.
// groupsView renders the Groups page: the list of groups, or one
// group's members when opened, with a naming overlay when creating.
func (m model) groupsView() string {
	if m.groupNaming == "new" || m.groupNaming == "snapshot" || m.groupNaming == "saveas" {
		kind := "new empty group"
		switch m.groupNaming {
		case "snapshot":
			kind = "snapshot of currently-open sessions"
		case "saveas":
			kind = fmt.Sprintf("copy of this group's %d session(s) under a new name", len(m.saveAsIDs))
		}
		body := []string{
			styleDim.Render(kind),
			"",
			styleActive.Render("❯ ") + m.groupInput + "▌",
		}
		return m.inputDialog("Name the group", body, "type a name · enter create · esc cancel")
	}

	var b strings.Builder
	byID := m.sessionIndex()

	b.WriteString(styleHeader.Render("Session Explorer ▸ groups") +
		styleDim.Render(fmt.Sprintf("  %d group(s) ", len(m.groups))) + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")
	if len(m.groups) == 0 {
		b.WriteString(styleDim.Render("  no groups yet") + "\n\n")
		b.WriteString(styleDim.Render("  s  snapshot your currently-open sessions into a group") + "\n")
		b.WriteString(styleDim.Render("  n  create an empty group, then + on sessions to fill it") + "\n")
		return m.pinBottomBare(b.String(), "s snapshot open · n new · esc close")
	}
	b.WriteString(styleDim.Render(fmt.Sprintf("  %-34s %8s %8s", "GROUP", "SESSIONS", "OPEN")) + "\n")
	thisWeek := weekKey(nowFn())
	for i, r := range m.groupRows() {
		var row string
		var style lipgloss.Style
		styled := false
		if r.header {
			fold := "▾"
			if m.weeklyCollapsed {
				fold = "▸"
			}
			row = fmt.Sprintf("  %s weekly sessions (%d) — last 30 days", fold, m.weeklyCount())
			style, styled = styleHeader, true
		} else {
			grp := m.groups[r.idx]
			members := groupMembers(grp, byID)
			open := 0
			for _, s := range members {
				if s.LiveStatus != "" {
					open++
				}
			}
			name := grp.Name
			switch {
			case grp.Auto:
				name = "◷ " + name
				style, styled = styleStale, true
			case grp.Week == thisWeek:
				name = "  this week (" + name + ")"
			case grp.Week != "":
				name = "  " + name
				style, styled = styleDim, true
			}
			row = fmt.Sprintf("  %-34s %8d %8d", truncate(name, 34), len(members), open)
		}
		switch {
		case i == m.gCursor:
			b.WriteString(styleCursor.Render(fmt.Sprintf("%-*s", m.width, row)) + "\n")
		case styled:
			b.WriteString(style.Render(row) + "\n")
		default:
			b.WriteString(row + "\n")
		}
	}
	help := "↑/↓ move · enter open · o resume all · s snapshot · n new · c copy · M merge · d delete · esc"
	if rows := m.groupRows(); m.gCursor < len(rows) && rows[m.gCursor].header {
		help = "enter fold/unfold weekly sessions · ↑/↓ move · esc"
	} else if grp, ok := m.cursorGroup(); ok && grp.Week != "" {
		help = "↑/↓ move · enter open · o resume all · c copy to keep · M merge · clears after 30 days · esc"
	}
	return m.pinBottomBare(b.String(), help)
}

func (m model) menuView() string {
	tab := func(label string, index int) string {
		if m.menuTab == index {
			return styleCursor.Render(" " + label + " ")
		}
		return styleDim.Render(" " + label + " ")
	}
	left := styleHeader.Render("Session Explorer ▸ menu")
	right := tab("Stats", 0) + tab("Activity", 1) + tab("Keys", 2)
	if pad := m.width - lipgloss.Width(left) - lipgloss.Width(right); pad > 0 {
		left += strings.Repeat(" ", pad)
	}

	var b strings.Builder
	b.WriteString(left + right + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")

	help := "tab sections · esc close"
	switch m.menuTab {
	case 1:
		m.activityBody(&b)
		help = "↑/↓/wheel scroll · tab sections · esc close"
	case 2:
		m.keysBody(&b)
	default:
		m.statsBody(&b)
	}
	return m.pinBottom(b.String(), help)
}

// statsBody shows the protection summary plus global usage statistics from
// the agent's own stats cache.
func (m model) statsBody(b *strings.Builder) {
	var ok, stale, unbacked, recoverable, lost, restored int
	for _, project := range m.projects {
		for _, session := range project.Sessions {
			switch session.State {
			case "OK", "ACTIVE", "OPEN":
				ok++
			case "RESTORED":
				ok++
				restored++
			case "STALE_BACKUP":
				stale++
			case "MISSING_BACKUP":
				unbacked++
			case "MISSING_SOURCE":
				recoverable++
			case "LOST":
				lost++
			}
		}
	}
	protection := "  " + styleOK.Render(fmt.Sprintf("● %d ok", ok)) +
		styleStale.Render(fmt.Sprintf("   ~ %d stale", stale)) +
		styleUnbacked.Render(fmt.Sprintf("   ! %d unbacked", unbacked)) +
		styleRecover.Render(fmt.Sprintf("   ✝ %d recoverable", recoverable)) +
		styleDim.Render(fmt.Sprintf("   ✕ %d lost", lost))
	if restored > 0 {
		protection += styleRecover.Render(fmt.Sprintf("   ✚ %d restored", restored))
	}
	b.WriteString(styleDim.Render("  PROTECTION") + "\n" + protection + "\n")
	restores, restoredIDs, lastRestore := 0, map[string]bool{}, time.Time{}
	for _, entry := range m.activity {
		if entry.Action == "restore" {
			restores++
			restoredIDs[entry.SessionID] = true
			if entry.Time.After(lastRestore) {
				lastRestore = entry.Time
			}
		}
	}
	if restores > 0 {
		b.WriteString(styleDim.Render(fmt.Sprintf(
			"  %d restore(s) across %d session(s) all-time · last %s · press a for the activity log",
			restores, len(restoredIDs), ago(lastRestore))) + "\n")
	}
	b.WriteString("\n")

	if m.stats == nil {
		b.WriteString(styleDim.Render("  no stats available (claude stats cache not found)") + "\n")
		return
	}

	b.WriteString(styleDim.Render(fmt.Sprintf("  %-28s %10s %10s %12s %12s %10s",
		"MODEL", "INPUT", "OUTPUT", "CACHE READ", "CACHE WRITE", "COST")) + "\n")
	var total ModelStats
	for _, model := range m.stats.Models {
		b.WriteString(fmt.Sprintf("  %-28s %10s %10s %12s %12s %10s\n",
			truncate(model.Model, 28), humanTokens(model.Input), humanTokens(model.Output),
			humanTokens(model.CacheRead), humanTokens(model.CacheWrite),
			fmt.Sprintf("$%.2f", model.CostUSD)))
		total.Input += model.Input
		total.Output += model.Output
		total.CacheRead += model.CacheRead
		total.CacheWrite += model.CacheWrite
		total.CostUSD += model.CostUSD
	}
	b.WriteString(styleHeader.Render(fmt.Sprintf("  %-28s %10s %10s %12s %12s %10s",
		"total", humanTokens(total.Input), humanTokens(total.Output),
		humanTokens(total.CacheRead), humanTokens(total.CacheWrite),
		fmt.Sprintf("$%.2f", total.CostUSD))) + "\n")

	if len(m.stats.Daily) > 0 {
		b.WriteString("\n" + styleDim.Render(fmt.Sprintf("  %-12s %10s %10s %11s",
			"DAY", "MESSAGES", "SESSIONS", "TOOL CALLS")) + "\n")
		days := m.stats.Daily
		if len(days) > 10 {
			days = days[:10]
		}
		for _, day := range days {
			b.WriteString(fmt.Sprintf("  %-12s %10d %10d %11d\n",
				day.Date, day.Messages, day.Sessions, day.ToolCalls))
		}
	}
	b.WriteString("\n" + styleDim.Render(fmt.Sprintf(
		"  %d sessions all-time · source: claude stats cache, computed %s",
		m.stats.TotalSessions, m.stats.LastComputed)) + "\n")
}

// transplantView is the two-stage transplant page: target input, then a
// plan preview that applies on enter.
func (m model) transplantView() string {
	var b strings.Builder
	mode := "move"
	if m.tpCopy {
		mode = "copy"
	}
	b.WriteString(styleHeader.Render("Session Explorer ▸ transplant") +
		styleDim.Render("  "+m.tpSource+" ") + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n\n")

	width := max(min(m.width, 110), 40)
	inner := width - 6
	modeLine := " mode: " + styleBold.Render(mode) + styleDim.Render("  (tab toggles move/copy)")
	if m.tpCopy {
		modeLine += styleDim.Render("  · copies mint a fresh session id")
	}
	b.WriteString(modeLine + "\n\n")
	b.WriteString(styleDim.Render(" target directory") + "\n")
	prompt := m.tpInput
	if m.tpPlan == nil {
		prompt += "▌"
	}
	b.WriteString(detailBox(width).Render(styleActive.Render("❯ ")+truncate(prompt, inner)) + "\n")

	help := "enter plan · tab mode · esc close"
	if m.tpPlan != nil {
		plan := m.tpPlan
		var lines []string
		lines = append(lines, styleBold.Render(fmt.Sprintf("%d session(s)", len(plan.Sessions)))+
			styleDim.Render("  "+tildePath(plan.SourcePath)+" → "+tildePath(plan.TargetPath)))
		if plan.CreatesDir {
			lines = append(lines, styleStale.Render("will create "+tildePath(plan.TargetPath)))
		}
		for i, session := range plan.Sessions {
			if i == 4 && len(plan.Sessions) > 5 {
				lines = append(lines, styleDim.Render(fmt.Sprintf("  … and %d more", len(plan.Sessions)-i)))
				break
			}
			line := "  " + session.ID
			if session.NewID != "" {
				line += styleDim.Render(" → " + session.NewID)
			}
			lines = append(lines, line)
		}
		switch plan.MemoryAction {
		case "none":
			lines = append(lines, styleDim.Render("memory: none at source"))
		case "keep-both":
			lines = append(lines, styleStale.Render("memory: target already has memory — incoming lands beside it"))
		case "replace":
			lines = append(lines, styleUnbacked.Render("memory: REPLACES target memory (safety copy kept)"))
		default:
			lines = append(lines, styleDim.Render("memory: "+plan.MemoryAction+"s with the sessions"))
		}
		b.WriteString("\n" + styleDim.Render(" plan") + "\n")
		b.WriteString(detailBox(width).Render(strings.Join(lines, "\n")) + "\n")
		help = "enter " + mode + " · esc back · tab mode"
	}
	if m.tpBusy {
		help = "transplanting… (source synced to backup first)"
	}
	return m.pinBottomBare(b.String(), help)
}

// askView is the ai find page: describe the session in free text, enter
// asks the configured backend.
func (m model) askView() string {
	var b strings.Builder
	b.WriteString(styleHeader.Render("Session Explorer ▸ ai find") + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n\n")

	b.WriteString(styleDim.Render(" describe the session you're looking for — project names, topics,"+
		" anything you remember") + "\n")
	width := max(min(m.width, 110), 40)
	inner := width - 6
	prompt := m.askInput + "▌"
	b.WriteString(detailBox(width).Render(styleActive.Render("❯ ")+
		strings.Join(wrapPreserve(prompt, inner, 8), "\n  ")) + "\n")
	if len(m.askModels) > 0 {
		selector := " model  " + styleDim.Render("‹ ") +
			styleBold.Render(m.askModels[m.askModel].Label()) + styleDim.Render(" ›")
		if len(m.askModels) > 1 {
			selector += styleDim.Render(fmt.Sprintf("   ←/→ change (%d available)", len(m.askModels)))
		}
		b.WriteString(selector + "\n")
	}
	b.WriteString(styleDim.Render(" matches are grounded in your transcripts and ranked with a short"+
		" reason each") + "\n")
	if m.semanticCount > 0 {
		b.WriteString(styleOK.Render(fmt.Sprintf(" ◆ semantic search on — %d sessions via %s (ctrl+b refreshes)",
			m.semanticCount, shortModel(m.semanticModel))) + "\n")
	} else {
		b.WriteString(styleDim.Render(" ◇ semantic search off — ctrl+b builds a local index to search by meaning") + "\n")
	}
	if m.hitsBusy {
		b.WriteString("\n " + styleStale.Render(m.spinGlyph()+" asking "+
			m.askModels[m.askModel].Label()+" about \""+truncate(strings.TrimSpace(m.askInput), 48)+"\" …") + "\n")
		return m.pinBottomBare(b.String(), "working — results open when ready · esc hides this page")
	}
	if len(m.askHistory) > 0 {
		b.WriteString("\n" + styleDim.Render(" recent searches") + "\n")
		shown := min(len(m.askHistory), 6)
		for i := 0; i < shown; i++ {
			entry := m.askHistory[i]
			line := truncate(entry.Query, inner-24)
			meta := "  · " + ago(entry.At)
			if len(entry.Results) > 0 {
				meta += fmt.Sprintf(" · %d saved", len(entry.Results))
			}
			if i == m.askHistSel {
				b.WriteString(styleCursor.Render(" ❯ "+line) + styleDim.Render(meta) + "\n")
			} else {
				b.WriteString(styleDim.Render("   "+line+meta) + "\n")
			}
		}
		if len(m.askHistory) > shown {
			b.WriteString(styleDim.Render(fmt.Sprintf("   … %d more (↑ to reach)", len(m.askHistory)-shown)) + "\n")
		}
	}
	help := "enter ask · ↓ recent searches · ←/→ model · esc close"
	if m.askHistSel >= 0 && len(m.askHistory[m.askHistSel].Results) > 0 {
		help = "enter saved results (instant) · ↑ back to your text · esc close"
	}
	return m.pinBottomBare(b.String(), help)
}

// filterView is the f facet page: grouped checkboxes over what exists
// under the current root.
func (m model) filterView() string {
	var b strings.Builder
	summary := m.filterSummary()
	if summary != "" {
		summary = "  " + styleActive.Render(summary) + " "
	}
	b.WriteString(styleHeader.Render("Session Explorer ▸ filters") + styleDim.Render(summary) + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")

	for i, item := range m.filterItems {
		if item.kind == "header" {
			b.WriteString("\n" + styleDim.Render("  "+item.label) + "\n")
			continue
		}
		mark := "[ ]"
		if m.filterItemChecked(item) {
			mark = "[x]"
		}
		line := fmt.Sprintf("  %s %s", mark, item.label)
		if i == m.filterCursor {
			b.WriteString(styleCursor.Render(fmt.Sprintf("%-*s", min(m.width, 60), line)) + "\n")
		} else if m.filterItemChecked(item) {
			b.WriteString(styleActive.Render(line) + "\n")
		} else {
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n" + styleDim.Render("  empty categories don't constrain; MODIFIED is single-choice") + "\n")
	help := "↑/↓ move · space toggle · c clear · f/esc apply"
	if m.multiHome() {
		help = "↑/↓ move · space toggle · c clear · D save accounts as default · f/esc apply"
	}
	return m.pinBottomBare(b.String(), help)
}

// hitsView lists content-search results ranked by hit count; the
// selected row's best matching line shows above the footer.
func (m model) hitsView() string {
	var b strings.Builder
	heading := "Session Explorer ▸ transcript hits"
	note := fmt.Sprintf("  /%s · %d session(s) ", m.hitsQuery, len(m.hits))
	if m.hitsMode == "ask" {
		heading = "Session Explorer ▸ ai find"
		note = fmt.Sprintf("  \"%s\" · %d match(es) via %s ", m.hitsQuery, len(m.hits), m.hitsNote)
		if m.hitsRetrieval == semanticUnavailable {
			note += styleStale.Render("· keyword only: semantic index unusable, Ollama isn't running (brew services start ollama) ")
		} else if m.hitsRetrieval != "" {
			note += styleDim.Render("· semantic (" + m.hitsRetrieval + ") ")
		} else {
			// Keyword-only grounding misses sessions described in other
			// words; say so, and how to add meaning-based matching.
			note += styleDim.Render("· keyword only (ctrl+b builds the semantic index) ")
		}
		if !m.hitsCached.IsZero() {
			note += styleStale.Render(fmt.Sprintf("· saved %s ago ", ago(m.hitsCached)))
		}
	}
	b.WriteString(styleHeader.Render(heading) + styleDim.Render(note) + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")

	if len(m.hits) == 0 {
		empty := "  no transcript matches for /" + m.hitsQuery
		if m.hitsMode == "ask" {
			empty = "  the model found no likely sessions for that description"
		}
		b.WriteString(styleDim.Render(empty) + "\n")
		return m.pinBottomBare(b.String(), "esc back · / new search · ctrl+c quit")
	}

	if m.hitsMode == "ask" {
		b.WriteString(styleDim.Render(fmt.Sprintf("  %4s %6s  %-11s %-*s %-7s %s%-9s %s",
			"RANK", "HITS", "STATE", m.titleWidth(), "TITLE", "AGENT", m.accountHeader(), "MODIFIED", "IN")) + "\n")
	} else {
		b.WriteString(styleDim.Render(fmt.Sprintf("  %6s  %-11s %-*s %-7s %s%-9s %s",
			"HITS", "STATE", m.titleWidth(), "TITLE", "AGENT", m.accountHeader(), "MODIFIED", "IN")) + "\n")
	}
	end := min(len(m.hits), m.hOffset+m.pageSize())
	for i := m.hOffset; i < end; i++ {
		b.WriteString(m.hitRow(m.hits[i], i, i == m.hCursor) + "\n")
	}
	if m.hCursor < len(m.hits) {
		if snippet := m.hits[m.hCursor].Snippet; snippet != "" {
			prefix := "❯ "
			if m.hitsMode == "ask" {
				prefix = "why: "
			}
			b.WriteString("\n " + styleDim.Render(prefix+truncate(snippet, m.width-4-len(prefix))) + "\n")
		}
	}
	help := "↑/↓ move · enter open · esc back · / new search"
	if m.hitsMode == "ask" && !m.hitsCached.IsZero() {
		help = "↑/↓ move · enter open · ctrl+g re-ask the model · esc back"
	}
	return m.pinBottomBare(b.String(), help)
}

func (m model) hitRow(hit Hit, index int, active bool) string {
	title := hit.Session.CustomName
	if title == "" {
		title = hit.Session.Title
	}
	if title == "" {
		title = hit.Session.ID
	}
	in := tildePath(hit.Session.ProjectPath)
	stateLabel, stateStyle := sessionStateFor(hit.Session)
	lead := fmt.Sprintf("%6d", hit.Count)
	if m.hitsMode == "ask" {
		hitsCell := "-"
		if hit.Count > 0 {
			hitsCell = fmt.Sprintf("%d", hit.Count)
		}
		lead = fmt.Sprintf("%4d %6s", index+1, hitsCell)
	}
	row := fmt.Sprintf("  %s  %s %-*s %-7s %s%-9s %s",
		lead, styleUnless(active, stateStyle, stateLabel),
		m.titleWidth(), truncate(title, m.titleWidth()),
		hit.Session.Target, m.accountCell(hit.Session, active),
		ago(hit.Session.Modified),
		styleUnless(active, styleDim, truncate(in, max(10, m.width-m.titleWidth()-44))))
	if active {
		return styleCursor.Render(fmt.Sprintf("%-*s", m.width, row))
	}
	return row
}

// activityBody lists the audit log — every action the tool has taken on
// the user's behalf — newest first.
func (m model) activityBody(b *strings.Builder) {
	if len(m.activity) == 0 {
		b.WriteString(styleDim.Render("  no recorded actions yet — restores and repairs will appear here") + "\n")
		return
	}

	b.WriteString(styleDim.Render(fmt.Sprintf("  %-17s %-9s %-7s %-37s %s",
		"WHEN", "ACTION", "AGENT", "SESSION", "DETAIL")) + "\n")
	end := min(len(m.activity), m.actOffset+m.pageSize())
	for _, entry := range m.activity[m.actOffset:end] {
		style := styleDim
		if entry.Action == "restore" {
			style = styleRecover
		}
		detail := tildePath(entry.To)
		if entry.Overwrote {
			detail += " · overwrote, safety copy kept"
		}
		b.WriteString(fmt.Sprintf("  %-17s %s %-7s %-37s %s\n",
			entry.Time.Format("2006-01-02 15:04"),
			style.Render(fmt.Sprintf("%-9s", entry.Action)),
			entry.Target,
			truncate(entry.SessionID, 37),
			styleDim.Render(truncate(detail, max(10, m.width-78)))))
	}
	b.WriteString(styleDim.Render(fmt.Sprintf("\n  %d action(s) recorded · %s",
		len(m.activity), tildePath(filepath.Join(m.cfg.BackupRoot, "audit.log")))) + "\n")
}

// keysBody is the full key reference; the footer stays minimal because
// everything beyond basic navigation lives here.
func (m model) keysBody(b *strings.Builder) {
	section := func(title string) {
		b.WriteString("\n" + styleDim.Render("  "+title) + "\n")
	}
	key := func(keys string, what string) {
		b.WriteString("  " + styleBold.Render(fmt.Sprintf("%-14s", keys)) + what + "\n")
	}
	section("NAVIGATE")
	key("↑/↓ · j/k", "move (mouse wheel scrolls)")
	key("enter", "open folder / session details")
	key("← · esc", "back — leave pane, then go up a folder")
	key("tab", "switch between folders and sessions")
	key("ctrl+a", "all sessions beneath this folder")
	key("ctrl+e", "expand / collapse the whole folder tree in place")
	key("/", "filter the current pane — folder tree or session list")
	key("f", "facet filters: state · agent · model · modified window")
	key("ctrl+s", "search transcripts for the query, ranked by hit count")
	key("ctrl+g", "ai find page: describe a session, enter asks a local model")
	key("g · G", "jump to top / bottom")
	section("SESSIONS")
	key("i", "session details (overview · usage · transcript)")
	key("o", "open: jump to an ▶ open session; resume a closed one here or in a new window")
	key("r", "restore a ✝ recover session · rescue a ✕ lost one (rebuild/export)")
	key("t", "transplant: move/copy a session or project to another dir")
	key("x", "show or hide ✕ lost sessions")
	key("w", "groups: named session sets; open one to browse it scoped (/, tab, o all work)")
	key("v · space", "multi-select mode; space toggles, then + adds all selected to a group")
	key("+ · -", "add / remove the highlighted session (in a group)")
	key("e · z", "in a group: archive a session · show/hide archived")
	section("GLOBAL")
	key("m", "this menu · s and a jump straight to stats / activity")
	key("ctrl+r", "rescan now (automatic every 5s)")
	key("q · ctrl+c", "quit")
}

// humanTokens renders token counts compactly (1.2k, 3.4M, 1.1B).
func humanTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// pinBottomBare pads the content so a separator and the key help hug the
// window bottom — no path or legend, for views that are not file lists.
func (m model) pinBottomBare(content string, help string) string {
	footer := []string{
		styleFooter.Render(strings.Repeat("─", max(m.width, 10))),
		styleFooter.Render(" " + help),
	}
	if m.notice != "" {
		// Failure and cancellation notices must be visible on every
		// page — swallowing them here made rescue errors read as the
		// tool silently doing nothing.
		style := styleOK
		if m.noticeErr {
			style = styleUnbacked
		}
		footer = append([]string{style.Render(" " + truncate(m.notice, max(m.width-2, 20)))}, footer...)
	}
	used := strings.Count(content, "\n")
	if pad := m.height - used - len(footer); pad > 0 {
		content += strings.Repeat("\n", pad)
	}
	return content + strings.Join(footer, "\n")
}

// pinBottom pads the content so the footer block hugs the window bottom:
// path (left) with the activity legend (right), a separator, then key help
// on the very last line.
func (m model) pinBottom(content string, help string) string {
	legend := styleOK.Render("●") + styleDim.Render(" <1h  ") +
		styleStale.Render("●") + styleDim.Render(" today  ") + styleDim.Render("○ older  ") +
		styleActive.Render("▶") + styleDim.Render(" open now ")
	pathLine := styleDim.Render(" " + truncate(m.root, m.width-lipgloss.Width(legend)-3))
	if pad := m.width - lipgloss.Width(pathLine) - lipgloss.Width(legend); pad > 0 {
		pathLine += strings.Repeat(" ", pad)
	}
	helpLine := styleFooter.Render(" " + help)
	if build := buildVersion(); build != "" {
		revision := styleDim.Render("version: " + build + " ")
		if pad := m.width - lipgloss.Width(helpLine) - lipgloss.Width(revision); pad > 0 {
			helpLine += strings.Repeat(" ", pad)
		}
		helpLine += revision
	}
	footer := []string{
		pathLine + legend,
		styleFooter.Render(strings.Repeat("─", max(m.width, 10))),
		helpLine,
	}
	used := strings.Count(content, "\n")
	if pad := m.height - used - len(footer); pad > 0 {
		content += strings.Repeat("\n", pad)
	}
	return content + strings.Join(footer, "\n")
}

// tabBar renders the pane switcher; the active pane is highlighted. The all
// pane has no segment — the "sessions beneath" count highlights instead.
func (m model) tabBar() string {
	segment := func(label string, active bool) string {
		if active {
			return styleCursor.Render(label)
		}
		return styleDim.Render(label)
	}
	return segment(fmt.Sprintf(" Folders %d ", len(m.folders)), !m.showSessions && !m.showAll) +
		segment(fmt.Sprintf(" Sessions %d ", m.sessionCount()), m.showSessions && !m.showAll)
}

// allSessionRow is a session row whose trailing column shows where the
// session lives relative to the current root.
func (m model) allSessionRow(session Session, active bool) string {
	state, style := sessionStateFor(session)
	gold := session.LiveStatus != "" && !active
	plain := active || gold
	live := " "
	if session.LiveStatus != "" {
		live = styleUnless(plain, styleActive, "▶")
	}
	row := fmt.Sprintf("%s%s%s  %s %-7s %s%-12s %8s  %-8s %s",
		m.selectBox(session, plain), live, styleUnless(plain, style, state), sessionTitle(session, m.titleWidth(), plain), session.Target, m.accountCell(session, plain),
		truncate(displayModel(session.LastModel), 12), human.Bytes(session.Size), ago(session.Modified),
		styleUnless(plain, styleDim, truncate(m.relOfRoot(session), 30)))
	if active {
		return styleCursor.Render(fmt.Sprintf("%-*s", m.width, row))
	}
	if gold {
		return styleActive.Render(row)
	}
	return row
}

// detailView is the tabbed inspector for one session (i to open/close).
func (m model) detailView() string {
	session := *m.detail

	name := session.CustomName
	if name == "" {
		name = truncate(session.Title, 60)
	}
	if name == "" {
		name = session.ID
	}

	tab := func(label string, index int) string {
		if m.detailTab == index {
			return styleCursor.Render(" " + label + " ")
		}
		return styleDim.Render(" " + label + " ")
	}
	middle := "Usage"
	if session.State == "LOST" {
		middle = "Recovery"
	}
	left := styleHeader.Render("▸ " + name)
	right := tab("Overview", 0) + tab(middle, 1) + tab("Transcript", 2)
	if pad := m.width - lipgloss.Width(left) - lipgloss.Width(right); pad > 0 {
		left += strings.Repeat(" ", pad)
	}

	var b strings.Builder
	b.WriteString(left + right + "\n")
	b.WriteString(styleFooter.Render(strings.Repeat("─", max(m.width, 10))) + "\n")

	switch m.detailTab {
	case 1:
		if session.State == "LOST" {
			m.recoveryTab(&b, session)
			return m.pinBottomBare(b.String(), "o resume rebuild · r rescue · tab switch · i/esc close")
		}
		m.usageTab(&b)
		return m.pinBottomBare(b.String(), "o open · r rescue · tab switch · i/esc close")
	case 2:
		m.renderTail(&b, max(4, m.height-6))
		return m.pinBottomBare(b.String(), "↑/↓ scroll · g/G start/end · o open · r rescue · tab switch · i/esc close")
	}
	m.overviewTab(&b, session)
	return m.pinBottomBare(b.String(), "o open · r rescue · tab switch · i/esc close")
}

func (m model) overviewTab(b *strings.Builder, session Session) {
	data := m.detailData
	width := max(min(m.width-2, 110), 40)
	inner := width - 4

	state, style := sessionStateFor(session)
	liveNote := ""
	if session.LiveStatus != "" {
		liveNote = styleActive.Render("  ▶ open now (" + session.LiveStatus + ")")
	}
	kv := func(key string, value string) {
		b.WriteString(styleDim.Render(fmt.Sprintf(" %-10s", key)) + value + "\n")
	}
	kv("state", strings.TrimSpace(style.Render(state))+liveNote)
	kv("agent", session.Target)
	if m.multiHome() {
		kv("account", homeOf(session)+"  "+tildePath(sessionHome(session).Dir))
	}
	kv("session", session.ID)
	if session.RebuiltFrom != "" {
		kv("rebuilt", "from "+styleRecover.Render("✕ "+session.RebuiltFrom[:8]+"…")+
			styleDim.Render("  — a reconstruction; the original stays marked lost"))
	}
	if len(session.RebuiltAs) > 0 {
		kv("rebuilds", fmt.Sprintf("%d resumable reconstruction(s) — see the Recovery tab", len(session.RebuiltAs)))
	}
	project := session.ProjectPath
	if project == "" {
		project = m.root
	}
	projectNote := ""
	if _, statErr := os.Stat(project); statErr != nil && filepath.IsAbs(project) {
		projectNote = styleStale.Render("  ⌂! directory missing — t transplants it elsewhere")
	}
	kv("project", tildePath(project)+projectNote)
	stamp := human.Bytes(session.Size)
	if !data.Created.IsZero() {
		stamp += styleDim.Render("  ·  started ") + ago(data.Created)
	}
	stamp += styleDim.Render("  ·  modified ") + ago(session.Modified)
	if session.BackupModified.IsZero() {
		stamp += styleDim.Render("  ·  backup ") + styleUnbacked.Render("never")
	} else {
		stamp += styleDim.Render("  ·  backup ") + ago(session.BackupModified)
	}
	kv("size", stamp)
	if data.Messages > 0 {
		messages := fmt.Sprintf("%d", data.Messages)
		if len(data.Models) > 0 {
			messages += styleDim.Render("  ·  " + strings.Join(data.Models, ", "))
		}
		kv("messages", messages)
	}
	if data.Compactions > 0 {
		note := fmt.Sprintf("%d", data.Compactions)
		if data.LastCompact != "" {
			extra := data.LastCompact
			if data.LastCompactPre > 0 {
				extra += " @ " + humanTokens(data.LastCompactPre) + " tokens"
			}
			note += styleDim.Render("  ·  last " + extra)
		}
		kv("compactions", note)
	}
	if !session.RestoredAt.IsZero() {
		kv("restored", styleRecover.Render("✚ ")+session.RestoredAt.Format("2006-01-02 15:04")+
			styleDim.Render("  ·  from backup ("+ago(session.RestoredAt)+")"))
	}
	if session.RebuiltFrom != "" {
		kv("rebuilt", styleRecover.Render("⟳ ")+styleDim.Render("reconstructed from lost session ")+session.RebuiltFrom)
	}
	kvPath := func(key string, path string) {
		if path == "" {
			return
		}
		lines := chunk(tildePath(path), m.width-13)
		kv(key, lines[0])
		for _, line := range lines[1:] {
			b.WriteString(strings.Repeat(" ", 11) + line + "\n")
		}
	}
	kvPath("source", session.SourcePath)
	kvPath("backup", session.BackupPath)

	first := data.FirstPrompt
	if first == "" {
		first = session.Title
	}
	if first != "" {
		// Same highlighted bar the transcript tab uses for user input.
		var lines []string
		for i, line := range wrapPreserve(first, inner-4, 6) {
			prefix := "  "
			if i == 0 {
				prefix = "❯ "
			}
			lines = append(lines, styleUserMsg.Render(fmt.Sprintf(" %s%-*s ", prefix, inner-4, line)))
		}
		b.WriteString("\n" + styleDim.Render(" initial prompt") + "\n")
		b.WriteString(detailBox(width).Render(strings.Join(lines, "\n")) + "\n")
	}
}

// usageTab mirrors the agent's own usage panel: per-model tokens and an
// offline cost estimate from the local pricing table.
func (m model) usageTab(b *strings.Builder) {
	data := m.detailData
	if data.Tokens.Zero() {
		b.WriteString(styleDim.Render("  no usage data in this transcript") + "\n")
		return
	}

	b.WriteString("\n" + styleDim.Render(fmt.Sprintf("  %-28s %10s %10s %12s %12s %10s",
		"MODEL", "INPUT", "OUTPUT", "CACHE READ", "CACHE WRITE", "COST")) + "\n")

	var totalCost float64
	costKnown := true
	for _, model := range data.Models {
		usage := data.PerModel[model]
		costText := styleDim.Render("         —")
		if cost, ok := costUSD(model, usage); ok {
			costText = fmt.Sprintf("%10s", fmt.Sprintf("$%.2f", cost))
			totalCost += cost
		} else {
			costKnown = false
		}
		b.WriteString(fmt.Sprintf("  %-28s %10s %10s %12s %12s %s\n",
			truncate(model, 28), humanTokens(usage.Input), humanTokens(usage.Output),
			humanTokens(usage.CacheRead), humanTokens(usage.CacheWrite), costText))
	}

	total := data.Tokens
	totalText := fmt.Sprintf("$%.2f", totalCost)
	if !costKnown {
		totalText += "+"
	}
	b.WriteString(styleHeader.Render(fmt.Sprintf("  %-28s %10s %10s %12s %12s %10s",
		"total", humanTokens(total.Input), humanTokens(total.Output),
		humanTokens(total.CacheRead), humanTokens(total.CacheWrite), totalText)) + "\n")

	b.WriteString("\n" + styleDim.Render("  cost estimated locally from published per-token prices"+
		" (cache read 0.1×, cache write 1.25× input rate); no external calls") + "\n")
	if data.Messages > 0 {
		b.WriteString(styleDim.Render(fmt.Sprintf("  %d messages in transcript", data.Messages)) + "\n")
	}
}

// recoveryTab is the lost-session dossier: what survives, every
// reconstruction built from it, the export artifact, and the audit
// trail — the map from a dead transcript to its living descendants.
func (m model) recoveryTab(b *strings.Builder, session Session) {
	kv := func(key string, value string) {
		b.WriteString(styleDim.Render(fmt.Sprintf(" %-10s", key)) + value + "\n")
	}
	b.WriteString(styleDim.Render(" the transcript is gone from live and backup; this record is permanent —") + "\n")
	b.WriteString(styleDim.Render(" only the prompts survive (Transcript tab). Rescue actions: r") + "\n\n")

	if len(session.RebuiltAs) == 0 {
		kv("rebuilds", styleDim.Render("none yet — r offers Rebuild, Rebuild with AI, and Export"))
	}
	for i, id := range session.RebuiltAs {
		label := "rebuilds"
		if i > 0 {
			label = ""
		}
		line := styleRecover.Render("⟳ "+id[:8]+"…") + styleDim.Render("  gone from scan")
		if rebuilt := m.sessionByID(id); rebuilt != nil {
			stateLabel, stateStyle := sessionStateFor(*rebuilt)
			line = styleRecover.Render("⟳ "+id[:8]+"…") + "  " + stateStyle.Render(strings.TrimSpace(stateLabel)) +
				styleDim.Render("  "+ago(rebuilt.Modified)+"  "+truncate(tildePath(rebuilt.ProjectPath), 48))
		}
		kv(label, line)
	}

	exportPath := filepath.Join(m.cfg.BackupRoot, "exports", session.ID+".md")
	if info, err := os.Stat(exportPath); err == nil {
		kv("export", tildePath(exportPath)+styleDim.Render("  ("+ago(info.ModTime())+" ago)"))
	} else {
		kv("export", styleDim.Render("no prompt export yet — r → Export prompts"))
	}

	var trail []audit.Entry
	for _, entry := range audit.Read(m.cfg.BackupRoot) {
		if entry.SessionID == session.ID || entry.From == session.ID {
			trail = append(trail, entry)
		}
	}
	if len(trail) > 0 {
		b.WriteString("\n" + styleDim.Render(" history") + "\n")
		if len(trail) > 6 {
			trail = trail[len(trail)-6:]
		}
		for _, entry := range trail {
			line := fmt.Sprintf("   %s  %-14s %s", entry.Time.Format("2006-01-02 15:04"), entry.Action, entry.SessionID[:8]+"…")
			if entry.Detail != "" {
				line += styleDim.Render("  " + entry.Detail)
			}
			b.WriteString(line + "\n")
		}
	}
}

// rescueButtons lists the actions available for a lost session: claude
// sessions can be rebuilt into a resumable transcript; codex history can
// currently only be exported.
func (m model) rescueButtons(session Session) []string {
	if session.Target != "claude" {
		return []string{"Export prompts", "Cancel"}
	}
	if len(m.validRebuilds(session)) > 0 {
		return []string{"Resume", "Rebuild…", "Export prompts", "Cancel"}
	}
	return []string{"Rebuild…", "Export prompts", "Cancel"}
}

// rescueDefaultSel: Resume is the default when a reconstruction already
// exists — it only opens the resume dialog, so a reflexive enter is
// safe. Otherwise the usual Cancel default.
func (m model) rescueDefaultSel(session Session) int {
	buttons := m.rescueButtons(session)
	if buttons[0] == "Resume" {
		return 0
	}
	return len(buttons) - 1
}

// rescueHowButtons is the dialog's second page.
func rescueHowButtons() []string {
	return []string{"Rebuild", "Rebuild with AI", "Back"}
}

// rescueAIModels lists model choices for intelligent rebuilds, opus
// first — synthesis deserves a capable model.
func rescueAIModels(cfg config.Assist) []assist.ModelOption {
	options := assistModels(cfg)
	for i, option := range options {
		if option.Backend == "claude" && option.Model == "opus" {
			head := append([]assist.ModelOption{option}, options[:i]...)
			return append(head, options[i+1:]...)
		}
	}
	return options
}

// dialog renders a centered modal: title, body, and a button row driven
// by arrow keys, defaulting to the last (safe) button.
func (m model) dialog(title string, body []string, labels ...string) string {
	button := func(label string, active bool) string {
		if active {
			return styleCursor.Render("  " + label + "  ")
		}
		return styleDim.Render("  " + label + "  ")
	}
	parts := make([]string, 0, len(labels))
	for i, label := range labels {
		parts = append(parts, button(label, m.confirmSel == i))
	}
	buttons := strings.Join(parts, "   ")

	inner := 76
	var lines []string
	lines = append(lines, lipgloss.PlaceHorizontal(inner, lipgloss.Center, styleBold.Render(title)), "")
	lines = append(lines, body...)
	lines = append(lines, "", lipgloss.PlaceHorizontal(inner, lipgloss.Center, buttons), "",
		lipgloss.PlaceHorizontal(inner, lipgloss.Center,
			styleDim.Render("←/→ choose · enter confirm · esc cancel")))

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.AdaptiveColor{Light: "#5A56E0", Dark: "#7D79F6"}).
		Padding(1, 2).
		Width(min(inner+4, m.width-2)).
		Render(strings.Join(lines, "\n"))
	return lipgloss.Place(max(m.width, 20), max(m.height, 10), lipgloss.Center, lipgloss.Center, box)
}

// inputDialog is the dialog frame around a free-text stage: no buttons,
// custom key help.
func (m model) inputDialog(title string, body []string, help string) string {
	inner := 76
	var lines []string
	lines = append(lines, lipgloss.PlaceHorizontal(inner, lipgloss.Center, styleBold.Render(title)), "")
	lines = append(lines, body...)
	lines = append(lines, "", lipgloss.PlaceHorizontal(inner, lipgloss.Center, styleDim.Render(help)))
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.AdaptiveColor{Light: "#5A56E0", Dark: "#7D79F6"}).
		Padding(1, 2).
		Width(min(inner+4, m.width-2)).
		Render(strings.Join(lines, "\n"))
	return lipgloss.Place(max(m.width, 20), max(m.height, 10), lipgloss.Center, lipgloss.Center, box)
}

// openRescuePicker enters the destination stage for a chosen rescue action.
func (m model) openRescuePicker(session Session, action string) model {
	m.rescueDest, m.rescueAction = &session, action
	m.rescueInput = rescueDefaultDir(m.cfg, session, action)
	m.rescueCursor = 0
	m.rescueNaming, m.rescueName = false, ""
	m.rescueMode, m.rescueFilter = "", ""
	return m
}

// openBulkPicker enters the shared destination picker for a bulk rescue:
// one directory, chosen once, that every session rebuilds into. The
// picker is driven by a representative session (for the default dir and
// title) while bulkTargets marks it as bulk.
func (m model) openBulkPicker(bulk bulkRescue, action string) model {
	m.confirmBulk = nil
	m.bulkTargets = bulk.lost
	rep := bulk.lost[0]
	m.rescueDest, m.rescueAction = &rep, action
	m.rescueInput = tildePath(bulk.path) // default: the folder itself; navigate or + new folder
	m.rescueCursor = 0
	m.rescueNaming, m.rescueName = false, ""
	m.rescueMode, m.rescueFilter = "", ""
	return m
}

// runBulkRescue runs the picked action over every target. Mechanical
// rebuild and export fire the parallel runner immediately; AI first
// needs a model, so it opens the model stage.
func (m model) runBulkRescue(dir string) (model, tea.Cmd) {
	if m.rescueAction == "rebuild-ai" {
		rep := m.bulkTargets[0]
		m.rescueAI = &rep
		m.rescueDir = dir
		m.rescueModel = 0
		m.confirmSel = 1 // Cancel default in the model stage
		return m, nil
	}
	return m.fireBulk(assist.ModelOption{}, dir)
}

// fireBulk launches the bounded parallel rescue.
func (m model) fireBulk(option assist.ModelOption, dir string) (model, tea.Cmd) {
	targets, action, cfg := m.bulkTargets, m.rescueAction, m.cfg
	m.bulkTargets = nil
	m.bulkBusy = true
	return m, tea.Batch(spin(), func() tea.Msg {
		return runBulkParallel(cfg, targets, action, option, dir)
	})
}

// runBulkParallel rescues every target concurrently, bounded so AI
// rebuilds do not spawn a subprocess per session all at once. Each unit
// writes its own file and audit line (both concurrency-safe); one
// backup sync runs after the fan-in.
func runBulkParallel(cfg config.Config, targets []Session, action string, option assist.ModelOption, dir string) bulkDoneMsg {
	limit := 8
	if action == "rebuild-ai" {
		limit = 4
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	res := bulkDoneMsg{action: action}
	for _, target := range targets {
		if action != "export" && target.Target != "claude" {
			res.skipped++ // rebuild is claude-only
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(t Session) {
			defer wg.Done()
			defer func() { <-sem }()
			var err error
			switch action {
			case "export":
				_, err = rescueExport(cfg, t.Target, t.ID, t.Title, dir)
			case "rebuild":
				_, _, err = rescueReconstruct(cfg, t.ID, t.Title, dir)
			case "rebuild-ai":
				_, _, err = rescueReconstructAI(cfg, option, t.ID, t.Title, dir)
			}
			mu.Lock()
			if err != nil {
				res.failed++
			} else {
				res.ok++
			}
			mu.Unlock()
		}(target)
	}
	wg.Wait()
	_, _ = backup.Execute(cfg, backup.Options{SyncOnly: true, AllowUnencrypted: true})
	return res
}

// rescueSubdirs lists the picker's directory rows, narrowed by the
// active / filter.
func (m model) rescueSubdirs() []string {
	subdirs := subdirsOf(expandTilde(m.rescueInput))
	if m.rescueMode != "filter" || m.rescueFilter == "" {
		return subdirs
	}
	needle := strings.ToLower(m.rescueFilter)
	var out []string
	for _, name := range subdirs {
		if strings.Contains(strings.ToLower(name), needle) {
			out = append(out, name)
		}
	}
	return out
}

// runRescue executes the chosen rescue action into dir (created if needed).
func (m model) runRescue(session Session, dir string) (model, tea.Cmd) {
	switch m.rescueAction {
	case "export":
		path, err := rescueExport(m.cfg, session.Target, session.ID, session.Title, dir)
		if err != nil {
			audit.Append(m.cfg.BackupRoot, []audit.Entry{{
				Time: time.Now(), Action: "rescue-failed", Target: session.Target,
				SessionID: session.ID, Detail: "export: " + err.Error(),
			}})
			m.notice, m.noticeErr = "export failed: "+err.Error(), true
			break
		}
		m.notice = "prompt history exported → " + tildePath(path)
	case "rebuild":
		newID, path, err := rescueReconstruct(m.cfg, session.ID, session.Title, dir)
		if err != nil {
			audit.Append(m.cfg.BackupRoot, []audit.Entry{{
				Time: time.Now(), Action: "rescue-failed", Target: "claude",
				SessionID: session.ID, Detail: "rebuild: " + err.Error(),
			}})
			m.notice, m.noticeErr = "rebuild failed: "+err.Error(), true
			break
		}
		m = m.offerRebuiltResume(session, newID, path, dir)
		m.scanning = true
		cfg := m.cfg
		return m, func() tea.Msg {
			_, _ = backup.Execute(cfg, backup.Options{SyncOnly: true, AllowUnencrypted: true})
			return rescanMsg(ScanNamed(cfg))
		}
	case "rebuild-ai":
		m.rescueAI = &session
		m.rescueDir = dir
		m.rescueModel = 0
		m.confirmSel = 1 // Cancel default in the AI stage too
	}
	return m, nil
}

// offerRebuiltResume opens the resume dialog for a freshly rebuilt
// session — same choices as the o key, with a rebuild-complete heading.
func (m model) offerRebuiltResume(original Session, newID string, path string, dir string) model {
	rebuilt := Session{
		Target:      "claude",
		Home:        original.Home,
		ID:          newID,
		Title:       original.Title,
		State:       "REBUILT",
		ProjectPath: dir,
		SourcePath:  path,
		RebuiltFrom: original.ID,
	}
	m.confirmResume = &rebuilt
	m.resumeHeading = "Rebuilt as " + newID[:8] + "… — resume it?"
	m.confirmSel = 2 // Later is the reflex-safe default
	m.notice = "rebuilt as " + newID[:8] + "… — the original stays marked lost"
	m.noticeErr = false
	return m
}

// subdirsOf lists the visible subdirectories of path, sorted; empty when
// the path does not exist yet.
func subdirsOf(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			out = append(out, entry.Name())
		}
	}
	return out
}

// pickerUp steps the picker up one level, stopping at the filesystem root.
func pickerUp(display string) string {
	expanded := expandTilde(strings.TrimSpace(display))
	parent := filepath.Dir(expanded)
	if parent == expanded || parent == "" {
		return display
	}
	return tildePath(parent)
}

// rescueDefaultDir proposes where a rescue action writes: exports prefer
// the session's project directory when it still exists (falling back to
// exports/ under the backup root); rebuilds propose the original project
// directory, existing or not — it is recreated on confirm.
func rescueDefaultDir(cfg config.Config, session Session, action string) string {
	if action == "export" {
		if session.ProjectPath != "" && dirIsPresent(session.ProjectPath) {
			return tildePath(session.ProjectPath)
		}
		return tildePath(filepath.Join(cfg.BackupRoot, "exports"))
	}
	return tildePath(session.ProjectPath)
}

// expandTilde resolves a leading ~ to the home directory.
func expandTilde(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

func dirIsPresent(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// detailBox is the rounded frame used by the inspector's sections.
func detailBox(width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.AdaptiveColor{Light: "#BBBBBB", Dark: "#555555"}).
		Padding(0, 1).
		Width(width - 2)
}

// wrapPreserve word-wraps text while keeping its newline structure.
func wrapPreserve(text string, width int, maxLines int) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
		} else {
			out = append(out, wrapText(line, width, 1000)...)
		}
		if len(out) > maxLines {
			return append(out[:maxLines], styleDim.Render("… (scroll the tail for the full transcript)"))
		}
	}
	return out
}

// renderTail writes a scrollable window over the rendered transcript tail.
func (m model) renderTail(b *strings.Builder, page int) {
	if len(m.tailLines) == 0 {
		b.WriteString(styleDim.Render("  no messages extracted") + "\n")
		return
	}
	start := max(0, len(m.tailLines)-page-m.tailOffset)
	end := min(len(m.tailLines), start+page)
	if start > 0 {
		b.WriteString(styleDim.Render(fmt.Sprintf(" ↑ %d earlier lines", start)) + "\n")
	}
	for _, line := range m.tailLines[start:end] {
		b.WriteString(line + "\n")
	}
}

func (m *model) buildTailLines() {
	m.tailWidth = m.width
	width := max(min(m.width-6, 110), 40)
	style := styles.DarkStyleConfig
	margin := uint(0)
	style.Document.Margin = &margin
	style.Document.BlockPrefix = ""
	style.Document.BlockSuffix = ""
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(style),
		glamour.WithWordWrap(width),
	)

	var lines []string
	if hidden := m.detailData.TranscriptTotal - len(m.detailData.Transcript); hidden > 0 {
		lines = append(lines, styleDim.Render(fmt.Sprintf(
			"── %d earlier message(s) — keep scrolling up to load ──", hidden)), "")
	} else if len(m.detailData.Transcript) > 0 {
		lines = append(lines, styleDim.Render("── session start ──"), "")
	}
	for _, msg := range m.detailData.Transcript {
		if msg.Role == "compact" {
			lines = append(lines, "", styleDim.Render("── conversation compacted ("+msg.Text+") ──"), "")
			continue
		}
		if msg.Role == "summary" {
			for i, line := range wrapPreserve(msg.Text, width-2, 12) {
				prefix := "  "
				if i == 0 {
					prefix = styleDim.Render("⧉ ")
				}
				lines = append(lines, prefix+styleDim.Render(line))
			}
			lines = append(lines, "")
			continue
		}
		if msg.Role == "result" {
			lines = append(lines, styleDim.Render("    ⎿ "+truncate(msg.Text, max(20, width-8))))
			continue
		}
		if msg.Role == "tool" {
			name, detail, hasDetail := strings.Cut(msg.Text, ": ")
			line := "  " + styleOK.Render("●") + " " + styleBold.Render(name)
			if hasDetail {
				line += styleDim.Render("(" + truncate(detail, width-len(name)-8) + ")")
			}
			lines = append(lines, line)
			continue
		}
		if msg.Role == "user" {
			// Full-width highlighted bar, like the agent's own prompt echo.
			for i, line := range wrapPreserve(msg.Text, width-4, 400) {
				prefix := "  "
				if i == 0 {
					prefix = "❯ "
				}
				lines = append(lines, styleUserMsg.Render(fmt.Sprintf(" %s%-*s ", prefix, width-4, line)))
			}
			lines = append(lines, "")
			continue
		}
		rendered := msg.Text
		if err == nil {
			if out, renderErr := renderer.Render(msg.Text); renderErr == nil {
				rendered = out
			}
		}
		first := true
		for _, line := range strings.Split(strings.Trim(rendered, "\n"), "\n") {
			if first && strings.TrimSpace(line) != "" {
				lines = append(lines, "● "+line)
				first = false
			} else {
				lines = append(lines, "  "+line)
			}
		}
		lines = append(lines, "")
	}
	m.tailLines = lines
	m.tailOffset = 0
}

// tildePath abbreviates the home directory for display.
func tildePath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if rest, ok := strings.CutPrefix(path, home); ok {
		return "~" + rest
	}
	return path
}

// chunk hard-wraps an unbroken string (like a path) into width-sized pieces.
func chunk(s string, width int) []string {
	if width < 10 {
		width = 10
	}
	var out []string
	for len(s) > width {
		out = append(out, s[:width])
		s = s[width:]
	}
	return append(out, s)
}

// wrapText breaks text into at most maxLines lines of the given width,
// ellipsizing the remainder.
func wrapText(text string, width int, maxLines int) []string {
	if width < 10 {
		width = 10
	}
	words := strings.Fields(text)
	var lines []string
	current := ""
	for _, word := range words {
		if current != "" && len(current)+1+len(word) > width {
			lines = append(lines, current)
			if len(lines) == maxLines {
				lines[maxLines-1] = truncate(lines[maxLines-1]+" …", width)
				return lines
			}
			current = word
			continue
		}
		if current == "" {
			current = word
		} else {
			current += " " + word
		}
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}

func (m model) relOfRoot(session Session) string {
	if rel, ok := strings.CutPrefix(session.ProjectPath, m.root+string(os.PathSeparator)); ok {
		return rel
	}
	return "."
}

// styleUnless returns text styled normally, or plain when the row is
// selected — nested colors would break the full-row cursor highlight.
func styleUnless(active bool, style lipgloss.Style, text string) string {
	if active {
		return text
	}
	return style.Render(text)
}

func (m model) folderRow(folder Folder, active bool) string {
	// A folder holding open sessions renders whole-row gold; the cursor
	// highlight still wins when selected.
	gold := folder.Open > 0 && !active
	plain := active || gold
	glyph, glyphStyle := activityGlyph(folder.Latest)
	if folder.Open > 0 {
		// Open now supersedes mtime age — an idle-but-open folder showing
		// the "older" dot would contradict its ▶ badge.
		glyph, glyphStyle = "▶", styleActive
	}
	indent := strings.Repeat("  ", folder.Depth)
	name := indent + truncate(folder.Name, m.nameWidth()-1-len(indent)) + "/"
	if folder.Pseudo {
		name = indent + truncate(folder.Name, m.nameWidth()-len(indent))
	}

	// Severity badges keep their own colors even inside gold rows — a
	// lost or unbacked count must never read as "live". Only the cursor
	// highlight flattens them.
	health := ""
	if folder.Open > 0 {
		health += styleUnless(active, styleActive, fmt.Sprintf(" ▶%d", folder.Open))
	}
	if folder.Stale > 0 {
		health += styleUnless(active, styleStale, fmt.Sprintf(" ~%d", folder.Stale))
	}
	if folder.Unbacked > 0 {
		health += styleUnless(active, styleUnbacked, fmt.Sprintf(" !%d", folder.Unbacked))
	}
	if folder.RecoverOnly > 0 {
		health += styleUnless(active, styleRecover, fmt.Sprintf(" ✝%d", folder.RecoverOnly))
	}
	if folder.Lost > 0 {
		health += styleUnless(active, styleDim, fmt.Sprintf(" ✕%d", folder.Lost))
	}
	if health == "" {
		health = styleUnless(active, styleOK, " ok")
	}
	if folder.HomeGone {
		health += styleUnless(active, styleStale, " ⌂!")
	}
	health += m.ownerBadge(folder, active)

	row := fmt.Sprintf(" %s %-*s  %8d  %8s  %-9s%s",
		styleUnless(plain, glyphStyle, glyph), m.nameWidth(), name, folder.Sessions, human.Bytes(folder.SizeBytes), ago(folder.Latest), health)
	if active {
		return styleCursor.Render(fmt.Sprintf("%-*s", m.width, row))
	}
	if gold {
		return styleActive.Render(row)
	}
	return row
}

// selectBox renders the multi-select checkbox shown before each session
// row while in select mode: [x] checked, [ ] unchecked. Empty otherwise.
func (m model) selectBox(session Session, plain bool) string {
	if !m.selectMode {
		return ""
	}
	if m.selected[session.ID] {
		return styleUnless(plain, styleOK, "[x] ")
	}
	return styleUnless(plain, styleDim, "[ ] ")
}

func (m model) sessionRow(session Session, active bool) string {
	state, style := sessionStateFor(session)
	// Open sessions render the entire row in gold so live work stands
	// out; the cursor highlight still takes precedence when selected.
	gold := session.LiveStatus != "" && !active
	plain := active || gold
	live := " "
	if session.LiveStatus != "" {
		live = styleUnless(plain, styleActive, "▶")
	}
	size := human.Bytes(session.Size)
	if session.State == "LOST" {
		size = fmt.Sprintf("%dp", session.Prompts)
	}
	archived := ""
	if m.groupOpen != nil && isArchived(*m.groupOpen, session.ID) {
		archived = styleUnless(plain, styleDim, "  · archived")
	}
	row := fmt.Sprintf("%s%s%s  %s %-7s %s%-12s %8s  %s%s",
		m.selectBox(session, plain), live, styleUnless(plain, style, state), sessionTitle(session, m.titleWidth(), plain), session.Target, m.accountCell(session, plain),
		truncate(displayModel(session.LastModel), 12), size, ago(session.Modified), archived)
	if active {
		return styleCursor.Render(fmt.Sprintf("%-*s", m.width, row))
	}
	if gold {
		return styleActive.Render(row)
	}
	return row
}

// sessionTitle renders the display title in a fixed-width cell: custom names
// bright, first-prompt fallback dim, plain when the row is selected.
func sessionTitle(session Session, width int, active bool) string {
	switch {
	case session.CustomName != "":
		return fmt.Sprintf("%-*s", width, truncate(session.CustomName, width))
	case session.Title != "":
		return styleUnless(active, styleDim, fmt.Sprintf("%-*s", width, truncate(session.Title, width)))
	default:
		return styleUnless(active, styleDim, fmt.Sprintf("%-*s", width, "(not set)"))
	}
}

// sessionStateFor renders a session's state cell, marking lost sessions
// that already have a reconstruction as rescued.
func sessionStateFor(session Session) (string, lipgloss.Style) {
	if session.State == "LOST" && len(session.RebuiltAs) > 0 {
		return "✕ rescued  ", styleRecover
	}
	return sessionState(session.State)
}

func sessionState(state string) (string, lipgloss.Style) {
	switch state {
	case "OK":
		return "● ok       ", styleOK
	case "ACTIVE":
		return "● active   ", styleActive
	case "OPEN":
		return "● open     ", styleActive
	case "STALE_BACKUP":
		return "~ stale    ", styleStale
	case "MISSING_BACKUP":
		return "! unbacked ", styleUnbacked
	case "RESTORED":
		return "✚ restored ", styleRecover
	case "REBUILT":
		return "⟳ rebuilt  ", styleRecover
	case "LOST":
		return "✕ lost     ", styleDim
	default:
		return "✝ recover  ", styleRecover
	}
}

func activityGlyph(t time.Time) (string, lipgloss.Style) {
	switch since := time.Since(t); {
	case since < time.Hour:
		return "●", styleOK
	case since < 24*time.Hour:
		return "●", styleStale
	default:
		return "○", styleDim
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

// ago renders a compact relative age; the columns' meaning makes the "ago"
// implicit, and it never falls back to absolute dates.
func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	since := time.Since(t)
	switch {
	case since < time.Minute:
		return "now"
	case since < time.Hour:
		return fmt.Sprintf("%dm", int(since.Minutes()))
	case since < 24*time.Hour:
		return fmt.Sprintf("%dh", int(since.Hours()))
	case since < 60*24*time.Hour:
		return fmt.Sprintf("%dd", int(since.Hours()/24))
	case since < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(since.Hours()/24/30))
	default:
		return fmt.Sprintf("%dy", int(since.Hours()/24/365))
	}
}
