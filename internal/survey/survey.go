// Package survey records and queries post-session verdicts (did the
// agent×model combo work, how fast, how good) so users can see
// accumulated stats before launching and after each session.
package survey

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ohanaverse/wt/internal/config"
)

// retentionWindow is the longest stats window (30 days). Record prunes
// events older than this on every write, mirroring internal/usage.
const retentionWindow = 30 * 24 * time.Hour

// Event is one line in the survey JSONL file. Exactly one of three shapes
// is populated: Skipped (skip pressed, no verdict), Worked == false (did
// not work, no ratings), or Worked == true with Speed/Quality independently
// optional. Worked is a pointer so json omitempty can distinguish "false"
// (must be written) from "absent" (a skip event).
type Event struct {
	Agent     string    `json:"agent"`
	ModelID   string    `json:"model_id"`
	Timestamp time.Time `json:"timestamp"`
	Skipped   bool      `json:"skipped,omitempty"`
	Worked    *bool     `json:"worked,omitempty"`
	Speed     *int      `json:"speed,omitempty"`
	Quality   *int      `json:"quality,omitempty"`
	Task      string    `json:"task,omitempty"`
}

func boolPtr(b bool) *bool { return &b }
func intPtr(i int) *int    { return &i }

// Store is an interface for recording and querying survey events.
type Store interface {
	Record(Event) error
	Events() []Event
}

// StoreImpl reads and appends to the survey history file.
type StoreImpl struct {
	dir string
}

func NewStore() *StoreImpl {
	return NewStoreAt(config.Dir())
}

func NewStoreAt(dir string) *StoreImpl {
	return &StoreImpl{dir: dir}
}

func (s *StoreImpl) path() string {
	return filepath.Join(s.dir, "survey.jsonl")
}

// now is overridable for tests.
var now = time.Now

// Record appends one survey event atomically, always stamping Timestamp
// with now() (any caller-supplied Timestamp is overwritten — Record's job
// is to timestamp "now", mirroring internal/usage.Record). It first drops
// any existing events older than retentionWindow.
//
// config.AppendHistory guards the read-prune-write with an flock on
// survey.jsonl.lock.
func (s *StoreImpl) Record(e Event) error {
	e.Timestamp = now().UTC()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	var asOf time.Time
	return config.AppendHistory(s.path(), line, func(line []byte) bool {
		if asOf.IsZero() {
			asOf = now().UTC() // read once, inside the lock
		}
		var ev Event
		return json.Unmarshal(line, &ev) == nil && asOf.Sub(ev.Timestamp.UTC()) < retentionWindow
	})
}

// Events returns every event in the store, best-effort: a missing file
// returns nil, and malformed lines are skipped rather than aborting the
// scan (mirroring internal/usage.Counts).
func (s *StoreImpl) Events() []Event {
	f, err := os.Open(s.path())
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []Event
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var ev Event
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out
}
