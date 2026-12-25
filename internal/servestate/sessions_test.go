package servestate

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tlstest"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// fakeServer is a wt-model control API answering ping and catalog for
// token only (401 with an APIError body otherwise); it counts catalog hits.
func fakeServer(t *testing.T, token string, rows ...modelapi.Row) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var catalogHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(modelapi.APIError{Error: modelapi.ErrorObject{Message: "unauthorized", Code: "unauthorized"}})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/control/v1/ping":
			_ = json.NewEncoder(w).Encode(modelapi.Ping{APIMajor: modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model"})
		case r.Method == http.MethodGet && r.URL.Path == "/control/v1/catalog":
			catalogHits.Add(1)
			_ = json.NewEncoder(w).Encode(modelapi.Catalog{Schema: modelapi.SchemaVersion, Rows: rows})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &catalogHits
}

// writeToken writes tok to a 0600 temp file and returns its path.
func writeToken(t *testing.T, tok string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(tok), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// rec builds the record a server at srv would have written, its token file
// holding tok.
func rec(t *testing.T, addr, tok string) Record {
	t.Helper()
	return Record{Version: RecordVersion, PID: os.Getpid(), Listen: addr, TokenFile: writeToken(t, tok), Started: time.Now()}
}

// TestSessionsCountsFromTheCatalog checks that only models with a client
// session are returned, mapped to their session count.
func TestSessionsCountsFromTheCatalog(t *testing.T) {
	srv, _ := fakeServer(t, "tok", modelapi.Row{ID: "omlx/busy", Sessions: 2}, modelapi.Row{ID: "omlx/idle"})
	got, err := Sessions(context.Background(), rec(t, srv.Listener.Addr().String(), "tok"))
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if len(got) != 1 || got["omlx/busy"] != 2 {
		t.Fatalf("Sessions = %v, want map[omlx/busy:2]", got)
	}
}

// TestSessionsWithNoSessionsIsAnEmptyMap checks that a server with no client
// session answers a non-nil empty map, not nil.
func TestSessionsWithNoSessionsIsAnEmptyMap(t *testing.T) {
	srv, _ := fakeServer(t, "tok", modelapi.Row{ID: "omlx/idle"})
	got, err := Sessions(context.Background(), rec(t, srv.Listener.Addr().String(), "tok"))
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Sessions = %v (nil %v), %v; want an empty non-nil map, nil", got, got == nil, err)
	}
}

// TestSessionsDialsLoopbackForAnUnspecifiedHost checks that a server bound to
// every interface (0.0.0.0 or [::]) is reached on loopback, and that a
// specific host is kept as is.
func TestSessionsDialsLoopbackForAnUnspecifiedHost(t *testing.T) {
	srv, hits := fakeServer(t, "tok")
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, listen := range []string{"0.0.0.0:" + port, "[::]:" + port} {
		if _, err := Sessions(context.Background(), rec(t, listen, "tok")); err != nil {
			t.Fatalf("Sessions(%s): %v", listen, err)
		}
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("catalog hits = %d, want 2", n)
	}
}

// TestSessionsErrorNeverCarriesTheToken checks that a refused token is an
// UnauthorizedError whose text holds neither the sent nor the wanted token.
func TestSessionsErrorNeverCarriesTheToken(t *testing.T) {
	srv, _ := fakeServer(t, "right-token")
	_, err := Sessions(context.Background(), rec(t, srv.Listener.Addr().String(), "tok-secret-xyz"))
	if err == nil {
		t.Fatal("Sessions = nil error, want unauthorized")
	}
	if strings.Contains(err.Error(), "tok-secret-xyz") || strings.Contains(err.Error(), "right-token") {
		t.Fatalf("error carries a token: %v", err)
	}
	var ue *modelping.UnauthorizedError
	if !errors.As(err, &ue) {
		t.Fatalf("error = %T %v, want *modelping.UnauthorizedError", err, err)
	}
}

// TestSessionsReportsAnUnreadableTokenFile checks that a missing token file
// is tokenfile's error, and that no request is sent without a token.
func TestSessionsReportsAnUnreadableTokenFile(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	r := rec(t, srv.Listener.Addr().String(), "tok")
	r.TokenFile = filepath.Join(t.TempDir(), "missing")
	_, err := Sessions(context.Background(), r)
	var te *tokenfile.Error
	if err == nil || !errors.As(err, &te) {
		t.Fatalf("Sessions = %v, want *tokenfile.Error", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server saw %d requests, want 0", n)
	}
}

// TestSessionsReportsAStaleRecord checks that a record naming a server that
// is gone is an UnreachableError, the caller's to tolerate.
func TestSessionsReportsAStaleRecord(t *testing.T) {
	srv, _ := fakeServer(t, "tok")
	addr := srv.Listener.Addr().String()
	srv.Close()
	_, err := Sessions(context.Background(), rec(t, addr, "tok"))
	var ue *modelping.UnreachableError
	if err == nil || !errors.As(err, &ue) {
		t.Fatalf("Sessions = %v, want *modelping.UnreachableError", err)
	}
}

// TestSessionsGivesUpOnAServerThatNeverAnswers checks that a record whose
// address accepts and never answers (a hung server, or an unrelated process
// on the port) must not hang a host stop: the caller's context bounds it
// (Review Focus #5).
func TestSessionsGivesUpOnAServerThatNeverAnswers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = Sessions(ctx, rec(t, ln.Addr().String(), "tok-secret-xyz"))
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("Sessions took %v, want under 3s", took)
	}
	if err == nil {
		t.Fatal("Sessions = nil error, want a timeout")
	}
	if strings.Contains(err.Error(), "tok-secret-xyz") {
		t.Fatalf("error carries the token: %v", err)
	}
}

// TestSessionsStaleRecordSendsNothing checks that a record whose pid is not
// running is an error and no request, token-bearing or not, reaches its address.
func TestSessionsStaleRecordSendsNothing(t *testing.T) {
	srv, hits := fakeServer(t, "tok", modelapi.Row{ID: "omlx/busy", Sessions: 1})
	r := rec(t, srv.Listener.Addr().String(), "tok")
	got, err := sessions(context.Background(), r, func(int) bool { return false })
	if err == nil || got != nil {
		t.Fatalf("Sessions = %v, %v; want nil, error", got, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("catalog hit %d times, want 0", hits.Load())
	}
}

// tlsFakeServer is fakeServer behind TLS with a tlstest certificate; it
// returns the server and the certificate's path.
func tlsFakeServer(t *testing.T, token string, rows ...modelapi.Row) (*httptest.Server, string, *atomic.Int32) {
	t.Helper()
	return tlsFakeServerWith(t, tlstest.Opts{}, token, rows...)
}

// tlsFakeServerWith is tlsFakeServer with the certificate shaped by o.
func tlsFakeServerWith(t *testing.T, o tlstest.Opts, token string, rows ...modelapi.Row) (*httptest.Server, string, *atomic.Int32) {
	t.Helper()
	cert, key := tlstest.Gen(t, t.TempDir(), o)
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/control/v1/ping":
			_ = json.NewEncoder(w).Encode(modelapi.Ping{APIMajor: modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model"})
		case "/control/v1/catalog":
			_ = json.NewEncoder(w).Encode(modelapi.Catalog{Schema: modelapi.SchemaVersion, Rows: rows})
		default:
			http.NotFound(w, r)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{tlstest.Pair(t, cert, key)}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are expected
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, cert, &hits
}

// TestSessionsDialHTTPSWhenRecorded pins decision 13's host-command half:
// a record carrying tls_cert is dialled over https, trusting exactly that
// certificate, so wt-model stop and wt-model alias keep reading client
// sessions once serve speaks TLS; a record without it against the same
// server is an error (http to a TLS port), never an empty map that would read
// as "no client session uses this model". Liveness comes through the
// per-call alive argument (no package var).
func TestSessionsDialHTTPSWhenRecorded(t *testing.T) {
	srv, cert, _ := tlsFakeServer(t, "tok", modelapi.Row{ID: "omlx/busy", Sessions: 3})
	alive := func(int) bool { return true }
	r := rec(t, srv.Listener.Addr().String(), "tok")
	r.TLSCert = cert
	got, err := sessions(context.Background(), r, alive)
	if err != nil || got["omlx/busy"] != 3 {
		t.Fatalf("sessions over TLS = %v, %v; want map[omlx/busy:3]", got, err)
	}
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	r.Listen = "0.0.0.0:" + port
	if got, err := sessions(context.Background(), r, alive); err != nil || got["omlx/busy"] != 3 {
		t.Fatalf("sessions over TLS on an unspecified listen = %v, %v", got, err)
	}
	r.Listen = srv.Listener.Addr().String()
	r.TLSCert = ""
	got, err = sessions(context.Background(), r, alive)
	if err == nil || got != nil {
		t.Fatalf("a record without tls_cert against a TLS server = %v, %v; want nil and an error", got, err)
	}
	// A record naming another certificate fails verification: nothing is
	// trusted beyond the recorded file.
	other, _ := tlstest.Gen(t, t.TempDir(), tlstest.Opts{})
	r.TLSCert = other
	if got, err := sessions(context.Background(), r, alive); err == nil || got != nil {
		t.Fatalf("sessions trusting another certificate = %v, %v; want an error", got, err)
	}
}

// TestSessionsVerifiesAsTheCertificateNamesItself pins the ServerName half
// of the host-command trust: a certificate naming neither 127.0.0.1 nor
// localhost (only gpu.example and a LAN IP) is still read over loopback,
// verified as the name it carries (tlsfile.DialName); dropping ServerName
// would fail the name check.
func TestSessionsVerifiesAsTheCertificateNamesItself(t *testing.T) {
	srv, cert, _ := tlsFakeServerWith(t, tlstest.Opts{DNS: []string{"gpu.example"}, IPs: []net.IP{net.ParseIP("192.0.2.7")}},
		"tok", modelapi.Row{ID: "omlx/busy", Sessions: 1})
	r := rec(t, srv.Listener.Addr().String(), "tok")
	r.TLSCert = cert
	if got, err := sessions(context.Background(), r, func(int) bool { return true }); err != nil || got["omlx/busy"] != 1 {
		t.Fatalf("sessions = %v, %v; want map[omlx/busy:1]", got, err)
	}
}

// TestSessionsTrustTheCertificateAsServeDidAtStart pins review finding I2
// (a): serve validated its certificate at start and keeps serving TLS with
// it until restarted, so a host command verifies the recorded certificate
// (chain and name, still only that file) at the record's start time: one
// that expired since still reads the sessions, while one that had already
// expired when serve started does not.
func TestSessionsTrustTheCertificateAsServeDidAtStart(t *testing.T) {
	now := time.Now()
	srv, cert, _ := tlsFakeServerWith(t, tlstest.Opts{NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(-time.Hour)},
		"tok", modelapi.Row{ID: "omlx/busy", Sessions: 2})
	alive := func(int) bool { return true }
	r := rec(t, srv.Listener.Addr().String(), "tok")
	r.TLSCert = cert
	r.Started = now.Add(-24 * time.Hour)
	if got, err := sessions(context.Background(), r, alive); err != nil || got["omlx/busy"] != 2 {
		t.Fatalf("expired since start: sessions = %v, %v; want map[omlx/busy:2]", got, err)
	}
	r.Started = now
	if got, err := sessions(context.Background(), r, alive); err == nil || got != nil {
		t.Fatalf("expired before start: sessions = %v, %v; want an error", got, err)
	}
}

// TestSummaryReadsBothMapsFromOneRequest pins that Summary answers the model
// counts and the token counts from a single catalog request, and the three
// answers a server can give for the names: counts, an empty non-nil map for
// "reports names, none live", and nil for a server that omits the member (one
// that predates it), which a caller must read as unknown. It matters because
// two requests could disagree inside one plan, and "none" would tell an
// operator nothing needs relaunching.
func TestSummaryReadsBothMapsFromOneRequest(t *testing.T) {
	for _, c := range []struct {
		name string
		in   map[string]int
		want map[string]int
	}{
		{"counts", map[string]int{"peer": 2}, map[string]int{"peer": 2}},
		{"none live", map[string]int{}, map[string]int{}},
		{"not reported", nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var catalogHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/control/v1/ping" {
					_ = json.NewEncoder(w).Encode(modelapi.Ping{APIMajor: modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model"})
					return
				}
				catalogHits.Add(1)
				body := `{"schema":3,"providers":{},"rows":[{"id":"omlx/busy","sessions":2}],"scores":{}}`
				if c.in != nil {
					b, _ := json.Marshal(c.in)
					body = `{"schema":3,"providers":{},"rows":[{"id":"omlx/busy","sessions":2}],"scores":{},"session_tokens":` + string(b) + `}`
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)
			got, err := Summary(context.Background(), rec(t, srv.Listener.Addr().String(), "tok"))
			if err != nil || got.Models["omlx/busy"] != 2 || (got.Tokens == nil) != (c.want == nil) || len(got.Tokens) != len(c.want) {
				t.Fatalf("Summary = %+v (tokens nil %v), %v; want models busy:2 and tokens %v", got, got.Tokens == nil, err, c.want)
			}
			for k, v := range c.want {
				if got.Tokens[k] != v {
					t.Errorf("%s = %d, want %d", k, got.Tokens[k], v)
				}
			}
			if n := catalogHits.Load(); n != 1 {
				t.Errorf("catalog requests = %d, want 1", n)
			}
		})
	}
}

// TestSessionsUsesHostTokenWhenPresent checks that the catalog is asked with
// the host-only token when the record's token directory holds a `host` file,
// and with the token file's (default) token when it does not: the host's own
// readers must authenticate with the host credential once it exists, and a
// single-token install must behave exactly as before (#853).
func TestSessionsUsesHostTokenWhenPresent(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/control/v1/ping" {
			_ = json.NewEncoder(w).Encode(modelapi.Ping{APIMajor: modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model"})
			return
		}
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(modelapi.Catalog{Schema: modelapi.SchemaVersion})
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()

	// No host file: the default token is sent.
	r := rec(t, addr, "default-value")
	r.TokenDir = t.TempDir()
	if _, err := Sessions(context.Background(), r); err != nil {
		t.Fatalf("Sessions without host: %v", err)
	}
	// A host file in the record's directory: its value is sent instead.
	if err := os.WriteFile(filepath.Join(r.TokenDir, tokenfile.HostName), []byte("host-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Sessions(context.Background(), r); err != nil {
		t.Fatalf("Sessions with host: %v", err)
	}
	// A record naming no directory (named tokens off) keeps the default.
	r.TokenDir = ""
	if _, err := Sessions(context.Background(), r); err != nil {
		t.Fatalf("Sessions with no directory: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"Bearer default-value", "Bearer host-value", "Bearer default-value"}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Fatalf("Authorization sent = %d values, want the default, the host, then the default again (match: %v)", len(seen), equalStrings(seen, want))
	}
}

// equalStrings reports whether a and b hold the same values in order (a
// helper that keeps token values out of a failure message).
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSessionsBrokenHostFileIsAnError checks that a `host` path that exists
// but cannot be loaded (mode 0644) is reported as a token-file error before
// any request, never silently replaced by the default token: a fallback would
// send the admin token where the host token was meant (#853).
func TestSessionsBrokenHostFileIsAnError(t *testing.T) {
	srv, hits := fakeServer(t, "default-value")
	r := rec(t, srv.Listener.Addr().String(), "default-value")
	r.TokenDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(r.TokenDir, tokenfile.HostName), []byte("host-value"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Sessions(context.Background(), r)
	var te *tokenfile.Error
	if !errors.As(err, &te) || te.Path != filepath.Join(r.TokenDir, tokenfile.HostName) {
		t.Fatalf("Sessions = %v, want a *tokenfile.Error naming the host file", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("catalog hits = %d, want 0 (no request with a broken host file)", n)
	}
}

// TestSessionsWithALocalOnlyTokenAreUnknown checks that a host read made with
// a token the server restricts to local models is an error, not a count, and
// that a tokens/host file is the way out. It matters because the server hides
// cloud rows from such a token, so `alias rm` would read a used alias as free.
func TestSessionsWithALocalOnlyTokenAreUnknown(t *testing.T) {
	srv, hits := fakeServer(t, "tok-secret-xyz")
	r := rec(t, srv.Listener.Addr().String(), "tok-secret-xyz")
	r.TokenDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(r.TokenDir, "laptop.local"), []byte("tok-secret-xyz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Sessions(context.Background(), r)
	var le *LocalOnlyTokenError
	if !errors.As(err, &le) || got != nil {
		t.Fatalf("Sessions = %v, %v, want nil and *LocalOnlyTokenError", got, err)
	}
	if strings.Contains(err.Error(), "tok-secret-xyz") {
		t.Fatalf("error carries the token: %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("catalog hits = %d, want 0", n)
	}
	// The host token is never restricted, so its read counts.
	host := strings.Repeat("h", tokenfile.MinLength)
	if err := os.WriteFile(filepath.Join(r.TokenDir, tokenfile.HostName), []byte(host), 0o600); err != nil {
		t.Fatal(err)
	}
	srv2, _ := fakeServer(t, host)
	r.Listen = srv2.Listener.Addr().String()
	if _, err := Sessions(context.Background(), r); err != nil {
		t.Fatalf("Sessions with a host token: %v", err)
	}
}
