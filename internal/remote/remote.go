// Package remote records how pushing a backup repo to its configured git
// remote went, so doctor can say when the off-machine copy last caught up
// and flag one that has fallen behind.
package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// State is the push record for one backup repo. It lives in the repo's
// .git directory: local bookkeeping, never committed or pushed.
type State struct {
	URL string `json:"url"`
	// LastAttempt is when a push last ran; LastError its failure, empty
	// when it succeeded.
	LastAttempt time.Time `json:"last_attempt"`
	LastError   string    `json:"last_error,omitempty"`
	// LastSuccess is when a push last succeeded, and Head the commit it
	// delivered.
	LastSuccess time.Time `json:"last_success,omitempty"`
	Head        string    `json:"head,omitempty"`
}

func statePath(repo string) string {
	return filepath.Join(repo, ".git", "session-protect-push.json")
}

// Load returns the repo's push record; ok is false when no push has run.
func Load(repo string) (State, bool) {
	data, err := os.ReadFile(statePath(repo))
	if err != nil {
		return State{}, false
	}
	var state State
	if json.Unmarshal(data, &state) != nil {
		return State{}, false
	}
	return state, true
}

// Record notes a push attempt. Best effort: without the record doctor only
// loses the history of attempts, never the backup itself.
func Record(repo string, url string, head string, pushErr error) {
	state, _ := Load(repo)
	if state.URL != url {
		state = State{URL: url} // a new remote's history starts over
	}
	state.LastAttempt = time.Now()
	state.LastError = ""
	if pushErr != nil {
		state.LastError = pushErr.Error()
	} else {
		state.LastSuccess = state.LastAttempt
		state.Head = head
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(statePath(repo), data, 0o600)
}
