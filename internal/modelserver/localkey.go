// The local key's upkeep: local-only requests are forwarded with a second
// LiteLLM key that stores no prompts. It is checked at the start and then on a
// period; between a check that fails and one that passes there is no key, and
// those requests are refused, so such a check is repeated sooner.
package modelserver

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/ohanaverse/wt/internal/tokenfile"
)

const (
	// localKeyEvery is how often the local key is checked.
	localKeyEvery = time.Minute
	// localKeyRetry is how soon a check follows one that left no key: the
	// proxy may only be starting, and requests are refused meanwhile. It is
	// the Retry-After the gateway answers them with.
	localKeyRetry = 5 * time.Second
	// localKeyTimeout bounds one check.
	localKeyTimeout = 10 * time.Second
	// localKeySlack is what a pass outlives the period and one check by, so
	// that a check on time never leaves a gap.
	localKeySlack = 5 * time.Second
)

// passedKey is a key that passed, dated when its check began: what the check
// read is no older than that.
type passedKey struct {
	key   string
	began time.Time
}

// keyResult is what one run of Options.LocalKey answered.
type keyResult struct {
	key string
	err error
}

// errKeyCheckStuck is why there is no key while a check has not answered.
var errKeyCheckStuck = errors.New("the check of the local key did not answer in time")

// localKey is the key that passed the last check; false when it did not, or
// when that pass is older than the period, a check's timeout and the slack (75
// seconds), whatever became of the polling.
func (s *Server) localKey() (string, bool) {
	k := s.checkedKey.Load()
	if k == nil || time.Since(k.began) > s.localKeyEvery+s.localKeyTimeout+localKeySlack {
		return "", false
	}
	return k.key, true
}

// checkLocalKey runs Options.LocalKey once and keeps the key or drops it. It
// logs why when the reason changes, not on every poll, and says nothing of a
// failure while no local-only token exists: no request is refused then. A
// check ended by ctx changes nothing.
func (s *Server) checkLocalKey(ctx context.Context) {
	if s.o.LocalKey == nil {
		return
	}
	began := time.Now()
	r := s.runKeyCheck(ctx)
	if ctx.Err() != nil {
		return
	}
	err := r.err
	switch {
	case err != nil:
	case r.key == "":
		err = errors.New("there is no local key")
	case r.key == s.o.UpstreamKey:
		err = errors.New("the local key is the proxy's main key")
	}
	l := s.o.ErrorLog
	if l == nil {
		l = log.Default()
	}
	if err != nil {
		s.checkedKey.Store(nil)
		if why := err.Error(); why != s.keyLogged && s.hasLocalToken() {
			l.Printf("local-only requests are refused: %s", why)
			s.keyLogged = why
		}
		return
	}
	s.checkedKey.Store(&passedKey{key: r.key, began: began})
	if s.keyLogged != "" {
		l.Print("the local key passes its check again; local-only requests are served")
	}
	s.keyLogged = ""
}

// runKeyCheck calls Options.LocalKey and waits no longer than the timeout,
// whether or not the call heeds its context (a file lock does not). A call
// left behind is the only one out until it returns, and its answer is thrown
// away.
func (s *Server) runKeyCheck(ctx context.Context) keyResult {
	if s.keyPending != nil {
		select {
		case <-s.keyPending:
			s.keyPending = nil
		default:
			return keyResult{err: errKeyCheckStuck}
		}
	}
	cctx, cancel := context.WithTimeout(ctx, s.localKeyTimeout)
	defer cancel()
	out := make(chan keyResult, 1)
	go func() {
		key, err := s.o.LocalKey(cctx)
		out <- keyResult{key, err}
	}()
	select {
	case r := <-out:
		return r
	case <-cctx.Done():
		s.keyPending = out
		return keyResult{err: errKeyCheckStuck}
	}
}

// hasLocalToken reports whether any current token is local-only.
func (s *Server) hasLocalToken() bool {
	st := s.o.Tokens.Current()
	return st != nil && slices.ContainsFunc(st.Entries(), func(e tokenfile.Entry) bool { return e.LocalOnly })
}

// watchLocalKey checks the local key now and every localKeyEvery until ctx
// ends, and localKeyRetry after a check that left no key.
func (s *Server) watchLocalKey(ctx context.Context) {
	if s.o.LocalKey == nil {
		return
	}
	tick := time.NewTicker(s.localKeyEvery)
	defer tick.Stop()
	for {
		s.checkLocalKey(ctx)
		// The ticker stays beside the retry, so checks that pass never start
		// further apart than the period a pass is good for.
		var retry <-chan time.Time
		if s.checkedKey.Load() == nil {
			retry = time.After(s.localKeyRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-retry:
		}
	}
}
