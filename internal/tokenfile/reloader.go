package tokenfile

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Defaults of the Reloader's timings.
const (
	DefaultReloadEvery      = time.Second
	DefaultFullRebuildEvery = 30 * time.Second
	DefaultDirErrGrace      = 60 * time.Second
)

// Options configure a Reloader. Every field is optional.
type Options struct {
	Now              func() time.Time // the clock (default time.Now)
	ReloadEvery      time.Duration    // at most one check pass per this (default 1s)
	FullRebuildEvery time.Duration    // rebuild even when nothing changed (default 30s)
	DirErrGrace      time.Duration    // last good set kept this long after a directory error (default 60s)
	Logf             func(string)     // one call per state-change line; never holds a token value
}

type phase int

const (
	phaseHealthy     phase = iota
	phaseGrace             // directory unreadable: last good set, restrictive grants
	phaseDefaultOnly       // directory unreadable past the grace, or at startup
	phaseNoDefault         // default file unloadable past the grace: no valid token
)

// Reloader publishes the current Store, rebuilt when the files change.
type Reloader struct {
	defaultFile, dir   string
	now                func() time.Time
	every, full, grace time.Duration
	logf               func(string)

	cur       atomic.Pointer[Store]
	lastCheck atomic.Int64 // unix nanos of the last check pass; Current() reads cur within ReloadEvery of it
	rebuilds  atomic.Int64

	mu          sync.Mutex // serializes check passes
	sig         string
	lastFull    time.Time
	phase       phase
	failedSince time.Time
	lastState   string
}

// NewReloader builds the first snapshot. It fails when the default token
// file does not load. An absent directory is the normal single-token state
// and is watched all the same, so one created later is picked up.
func NewReloader(defaultFile, dir string, o Options) (*Reloader, error) {
	r := &Reloader{defaultFile: defaultFile, dir: dir, now: o.Now, every: o.ReloadEvery, full: o.FullRebuildEvery, grace: o.DirErrGrace, logf: o.Logf}
	if r.now == nil {
		r.now = time.Now
	}
	if r.every <= 0 {
		r.every = DefaultReloadEvery
	}
	if r.full <= 0 {
		r.full = DefaultFullRebuildEvery
	}
	if r.grace <= 0 {
		r.grace = DefaultDirErrGrace
	}
	now := r.now()
	sig, _ := signature(defaultFile, dir)
	s, derr, err := build(defaultFile, dir)
	if err != nil {
		return nil, err
	}
	r.cur.Store(s)
	r.rebuilds.Add(1)
	r.lastFull = now
	r.lastCheck.Store(now.UnixNano())
	if derr != nil {
		r.phase, r.failedSince = phaseDefaultOnly, now
	} else {
		r.sig = sig
	}
	r.noteState(s)
	return r, nil
}

// Current returns the latest snapshot. It runs at most one check pass per
// ReloadEvery; concurrent callers share one pass.
func (r *Reloader) Current() *Store {
	if r.fresh(r.now()) {
		return r.cur.Load()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.fresh(now) {
		return r.cur.Load()
	}
	r.lastCheck.Store(now.UnixNano())
	r.pass(now)
	return r.cur.Load()
}

// fresh reports whether the last check pass is recent enough to skip one. A
// clock that stepped backwards past the last pass is never fresh, so a
// backward step cannot stall reloads, revocation or the grace expiry.
func (r *Reloader) fresh(now time.Time) bool {
	n, last := now.UnixNano(), r.lastCheck.Load()
	return n >= last && n-last < int64(r.every)
}

// Rebuilds is how many snapshots have been built (tests count passes).
func (r *Reloader) Rebuilds() int64 { return r.rebuilds.Load() }

func (r *Reloader) pass(now time.Time) {
	sig, derr := signature(r.defaultFile, r.dir)
	if derr != nil {
		r.failDir(now, derr)
		return
	}
	force := r.phase != phaseHealthy || now.Before(r.lastFull)
	if !force && sig == r.sig && now.Sub(r.lastFull) < r.full {
		return
	}
	s, derr, err := build(r.defaultFile, r.dir)
	if err != nil {
		r.failDefault(now, err)
		return
	}
	if derr != nil {
		r.failDir(now, derr)
		return
	}
	r.phase, r.failedSince = phaseHealthy, time.Time{}
	r.sig, r.lastFull = sig, now
	r.cur.Store(s)
	r.rebuilds.Add(1)
	r.noteState(s)
}

// failDir applies the directory-level failure rule: the last good set with
// restrictive grants for the grace from the first failed pass, then the
// default alone.
func (r *Reloader) failDir(now time.Time, derr error) {
	r.sig = ""
	if r.failedSince.IsZero() {
		r.failedSince = now
	}
	last := r.cur.Load()
	switch {
	case now.Sub(r.failedSince) < r.grace:
		if r.phase == phaseHealthy {
			r.phase = phaseGrace
			s := last.restricted(derr.Error() + " (keeping the last good tokens with restrictive grants)")
			r.cur.Store(s)
			r.noteState(s)
		}
	case r.phase != phaseDefaultOnly:
		r.phase = phaseDefaultOnly
		s, _, err := build(r.defaultFile, "")
		if err != nil {
			// The default file is bad too: keep the default entry as last
			// loaded, as failDefault does, rather than lock the host out.
			var keep []Entry
			for _, e := range last.entries {
				if e.Name == DefaultName {
					keep = append(keep, e)
				}
			}
			s = newStore(keep)
		}
		// The directory cannot be read, so whether a .local file still holds
		// default's value is unknown: a restriction once seen stays.
		if last.defaultLocalOnly() {
			s.restrictDefault()
		}
		s.dirErr = derr.Error() + " (default token only)"
		r.cur.Store(s)
		r.noteState(s)
	}
	r.restrictHeld()
}

// restrictHeld makes every entry of the published set local-only whose value a
// .local file holds now. A set kept over a failure is not rebuilt, and nothing
// in a directory that cannot be trusted grants, but it may still restrict, as
// build has it: a .local file that appeared with the fault, or since, must
// count without a restart.
func (r *Reloader) restrictHeld() {
	cur := r.cur.Load()
	held := restrictedValues(r.dir)
	var names []string
	for _, e := range cur.entries {
		if !e.LocalOnly && held[e.Token] != "" {
			names = append(names, e.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	s := cur.restricted(cur.dirErr)
	for _, name := range names {
		s.restrict(name)
	}
	r.cur.Store(s)
	r.noteState(s)
}

// failDefault applies the same rule to a default file that stops loading:
// the last good set with restrictive grants for the grace, then the default
// entry as last loaded and no named token. Never the last set indefinitely,
// so a revoke made meanwhile cannot stay valid, and never nothing at all: a
// single-token server holds its token in memory today, so a file that goes
// bad after startup must not lock the host out.
func (r *Reloader) failDefault(now time.Time, err error) {
	r.sig = ""
	if r.failedSince.IsZero() {
		r.failedSince = now
	}
	msg := "default token file: " + errText(err)
	switch {
	case now.Sub(r.failedSince) < r.grace:
		if r.phase == phaseHealthy {
			r.phase = phaseGrace
			s := r.cur.Load().restricted(msg + " (keeping the last good tokens with restrictive grants)")
			r.cur.Store(s)
			r.noteState(s)
		}
	case r.phase != phaseNoDefault:
		r.phase = phaseNoDefault
		var keep []Entry
		for _, e := range r.cur.Load().entries {
			if e.Name == DefaultName {
				keep = append(keep, e)
			}
		}
		s := newStore(keep)
		s.dirErr = msg + " (default token as last loaded, named tokens off)"
		r.cur.Store(s)
		r.noteState(s)
	}
	r.restrictHeld()
}

func (r *Reloader) noteState(s *Store) {
	lines := s.Notes()
	key := strings.Join(lines, "\n")
	if key == r.lastState {
		return
	}
	prev := r.lastState
	r.lastState = key
	if r.logf == nil {
		return
	}
	if key == "" && prev != "" {
		r.logf("token store healthy again")
		return
	}
	for _, l := range lines {
		r.logf(l)
	}
}

func errText(err error) string { return reason(err) }

// signature fingerprints the files the store depends on: os.Lstat and os.Stat of the
// default file, the directory, index.toml and every listed entry (inode,
// mtime, size, mode, owner) plus the sorted listing. A directory that is
// absent signs as "absent"; one that cannot be inspected or listed is the
// returned error.
func signature(defaultFile, dir string) (string, error) {
	var b strings.Builder
	b.WriteString(statSig(defaultFile) + "+" + followSig(defaultFile))
	if dir == "" {
		return b.String(), nil
	}
	di, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			b.WriteString("|dir:absent")
			return b.String(), nil
		}
		return "", fmt.Errorf("token directory %s: %s", dir, reason(err))
	}
	if !di.IsDir() {
		return "", fmt.Errorf("token directory %s is not a directory", dir)
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("token directory %s: %s", dir, reason(err))
	}
	b.WriteString("|dir:" + infoSig(di))
	for _, de := range des {
		b.WriteString("|" + de.Name() + ":" + statSig(dir+string(os.PathSeparator)+de.Name()))
	}
	return b.String(), nil
}

// followSig is statSig through symlinks, as Load reads the default file.
func followSig(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "absent"
		}
		return "err:" + reason(err)
	}
	return infoSig(fi)
}

func statSig(path string) string {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "absent"
		}
		return "err:" + reason(err)
	}
	return infoSig(fi)
}

func infoSig(fi os.FileInfo) string {
	var ino uint64
	var uid uint32
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino, uid = uint64(st.Ino), st.Uid
	}
	return fmt.Sprintf("%d,%d,%d,%o,%d", ino, fi.ModTime().UnixNano(), fi.Size(), fi.Mode(), uid)
}
