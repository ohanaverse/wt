package modelserver

import (
	"context"
	"errors"
	"log"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/tokenfile"
)

// keyServer is a Server whose local key check answers from *key and *err,
// logging to out. It holds one local-only token.
func keyServer(t *testing.T, key *string, err *error, out *syncBuffer) *Server {
	t.Helper()
	s, nerr := NewServer(Options{
		Listen: "127.0.0.1:0", IdleGrace: time.Hour,
		Tokens:      tokenfile.StaticSource(tokenfile.NewStaticStore(tokenfile.Entry{Name: "laptop", Token: "local-tok", LocalOnly: true})),
		UpstreamKey: "upstream-key", ErrorLog: log.New(out, "", 0),
		LocalKey: func(context.Context) (string, error) { return *key, *err },
	}, (&fakeLife{}).deps(serverCfg()))
	if nerr != nil {
		t.Fatal(nerr)
	}
	return s
}

func wantKey(t *testing.T, s *Server, want string) {
	t.Helper()
	if key, ok := s.localKey(); key != want || ok != (want != "") {
		t.Fatalf("localKey() = %q, %v; want %q", key, ok, want)
	}
}

// TestLocalKeyFollowsTheCheck pins that there is no key before the first
// check, that a check that starts failing takes it away until one succeeds
// again, and that the log says why once per change, not once per poll.
func TestLocalKeyFollowsTheCheck(t *testing.T) {
	key, err := "local-key", error(nil)
	var out syncBuffer
	s := keyServer(t, &key, &err, &out)
	wantKey(t, s, "")
	s.checkLocalKey(t.Context())
	s.checkLocalKey(t.Context())
	wantKey(t, s, "local-key")
	if out.String() != "" {
		t.Errorf("logged %q for a key that passes", out.String())
	}
	err = errors.New("the proxy is down")
	s.checkLocalKey(t.Context())
	s.checkLocalKey(t.Context())
	wantKey(t, s, "")
	const refused = "local-only requests are refused: the proxy is down\n"
	if out.String() != refused {
		t.Errorf("log = %q, want %q once", out.String(), refused)
	}
	err = nil
	s.checkLocalKey(t.Context())
	s.checkLocalKey(t.Context())
	wantKey(t, s, "local-key")
	if want := refused + "the local key passes its check again; local-only requests are served\n"; out.String() != want {
		t.Errorf("log = %q, want %q", out.String(), want)
	}
}

// TestLocalKeyLogsANewReason pins that the log names the current cause: a
// reason that changes while the key still fails is logged, and after a pass an
// old reason is logged anew.
func TestLocalKeyLogsANewReason(t *testing.T) {
	key, err := "local-key", errors.New("connection refused")
	var out syncBuffer
	s := keyServer(t, &key, &err, &out)
	s.checkLocalKey(t.Context())
	err = errors.New("it is blocked")
	s.checkLocalKey(t.Context())
	s.checkLocalKey(t.Context())
	const refused, blocked = "local-only requests are refused: connection refused\n", "local-only requests are refused: it is blocked\n"
	if want := refused + blocked; out.String() != want {
		t.Errorf("log = %q, want %q", out.String(), want)
	}
	err = nil
	s.checkLocalKey(t.Context())
	err = errors.New("it is blocked")
	s.checkLocalKey(t.Context())
	if want := refused + blocked + "the local key passes its check again; local-only requests are served\n" + blocked; out.String() != want {
		t.Errorf("log = %q, want %q", out.String(), want)
	}
}

// TestLocalKeyStuckCheck pins that a check that ignores its context (a file
// lock held elsewhere) still takes the key away at the timeout, is not
// started again while it is out, and has its late answer thrown away.
func TestLocalKeyStuckCheck(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	var out syncBuffer
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", IdleGrace: time.Hour, ErrorLog: log.New(&out, "", 0),
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(tokenfile.Entry{Name: "laptop", Token: "local-tok", LocalOnly: true})),
		LocalKey: func(context.Context) (string, error) {
			switch calls.Add(1) {
			case 1:
				return "local-key", nil
			case 2:
				<-release
				return "late-key", nil
			}
			return "", errors.New("it is blocked")
		},
	}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	s.localKeyTimeout = 20 * time.Millisecond
	s.checkLocalKey(t.Context())
	wantKey(t, s, "local-key")
	check := func() {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); s.checkLocalKey(t.Context()) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			close(release)
			<-done
			t.Fatal("the check did not end at its timeout")
		}
	}
	check()
	wantKey(t, s, "")
	check()
	if n := calls.Load(); n != 2 {
		t.Errorf("%d calls with one out, want 2", n)
	}
	const stuck = "local-only requests are refused: the check of the local key did not answer in time\n"
	if out.String() != stuck {
		t.Errorf("log = %q, want %q once", out.String(), stuck)
	}
	close(release)
	// The late pass is never taken; the next check is a new call.
	for deadline := time.Now().Add(5 * time.Second); calls.Load() == 2; {
		check()
		wantKey(t, s, "")
		if time.Now().After(deadline) {
			t.Fatal("no new check after the stuck one returned")
		}
	}
	wantKey(t, s, "")
}

// TestLocalKeyStuckCheckDoesNotHoldShutdown pins that Serve returns while a
// check that ignores its context is still out.
func TestLocalKeyStuckCheckDoesNotHoldShutdown(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour,
		LocalKey: func(context.Context) (string, error) {
			close(entered)
			<-release
			return "local-key", nil
		},
	}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, nil) }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

// TestLocalKeyPassExpires pins that a pass is good for the period, the
// timeout and a little slack from when its check began, and no longer, so no
// fault of the polling keeps a key in use.
func TestLocalKeyPassExpires(t *testing.T) {
	key, err := "local-key", error(nil)
	var out syncBuffer
	s := keyServer(t, &key, &err, &out)
	s.checkLocalKey(t.Context())
	began := s.checkedKey.Load().began
	if age := time.Since(began); age < 0 || age > time.Minute {
		t.Fatalf("the pass is dated %s ago", age)
	}
	s.checkedKey.Store(&passedKey{key: key, began: time.Now().Add(-74 * time.Second)})
	wantKey(t, s, "local-key")
	s.checkedKey.Store(&passedKey{key: key, began: time.Now().Add(-76 * time.Second)})
	wantKey(t, s, "")
}

// TestLocalKeyNeverIsTheMainKey pins that a key equal to the proxy's main key,
// or an empty one, is refused whatever the check says.
func TestLocalKeyNeverIsTheMainKey(t *testing.T) {
	for _, k := range []string{"upstream-key", ""} {
		key, err := k, error(nil)
		var out syncBuffer
		s := keyServer(t, &key, &err, &out)
		s.checkLocalKey(t.Context())
		wantKey(t, s, "")
		if out.String() == "" {
			t.Errorf("key %q: nothing logged", k)
		}
	}
}

// TestLocalKeyQuietWithoutLocalTokens pins that a host with no local-only
// token is not told that their requests are refused: serve's start output
// stays as it was for every host that does not use them.
func TestLocalKeyQuietWithoutLocalTokens(t *testing.T) {
	var out syncBuffer
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour, ErrorLog: log.New(&out, "", 0),
		LocalKey: func(context.Context) (string, error) { return "", errors.New("there is no local key") },
	}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	s.checkLocalKey(t.Context())
	wantKey(t, s, "")
	if out.String() != "" {
		t.Errorf("logged %q", out.String())
	}
}

// TestLocalKeyIsPolled pins that serving checks the key at the start and then
// on the period, so a change is seen without a restart.
func TestLocalKeyIsPolled(t *testing.T) {
	results := make(chan error)
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour, ErrorLog: log.New(&syncBuffer{}, "", 0),
		LocalKey: func(ctx context.Context) (string, error) {
			select {
			case e := <-results:
				return "local-key", e
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	if s.localKeyEvery != time.Minute {
		t.Errorf("the key is checked every %s, want 1m", s.localKeyEvery)
	}
	s.localKeyEvery = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, nil) }()
	// A send returns once the check before it has stored its result.
	results <- nil
	results <- nil
	wantKey(t, s, "local-key")
	results <- errors.New("expired")
	results <- errors.New("expired")
	wantKey(t, s, "")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestLocalKeyIsRetriedSoonAfterAFailure pins that a check that leaves no key
// is repeated well before the period: a proxy that was still starting would
// otherwise have every local-only request refused for a whole period.
func TestLocalKeyIsRetriedSoonAfterAFailure(t *testing.T) {
	results := make(chan error)
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour, ErrorLog: log.New(&syncBuffer{}, "", 0),
		LocalKey: func(ctx context.Context) (string, error) {
			select {
			case e := <-results:
				return "local-key", e
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	if s.localKeyRetry != 5*time.Second {
		t.Errorf("a failed check is retried after %s, want 5s", s.localKeyRetry)
	}
	s.localKeyEvery, s.localKeyRetry = time.Hour, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, nil) }()
	send := func(e error) {
		t.Helper()
		select {
		case results <- e:
		case <-time.After(5 * time.Second):
			t.Fatal("no new check within 5s")
		}
	}
	send(errors.New("connection refused"))
	send(nil)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, ok := s.localKey(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no key after a check that passed")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
