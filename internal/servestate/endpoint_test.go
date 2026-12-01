package servestate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/tlsfile"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tlstest"
)

// TestRecordEndpointPlain checks that a record without tls_cert gives the
// plain-http loopback url (a wildcard bind dialled on 127.0.0.1) carrying the
// token and no CA, because the sessions reader, the restart wait and token
// status must all reach the server the same way.
func TestRecordEndpointPlain(t *testing.T) {
	for listen, want := range map[string]string{
		"0.0.0.0:8787":   "http://127.0.0.1:8787",
		"[::]:9000":      "http://127.0.0.1:9000",
		"127.0.0.1:8787": "http://127.0.0.1:8787",
	} {
		ep, err := Record{Listen: listen}.Endpoint("tok")
		if err != nil {
			t.Fatalf("Endpoint(%q): %v", listen, err)
		}
		if ep.URL != want || ep.Token != "tok" || ep.CAFile != "" || ep.ServerName != "" || !ep.VerifyAt.IsZero() {
			t.Errorf("Endpoint(%q) = %+v, want url %q, token tok and no TLS fields", listen, ep, want)
		}
	}
}

// TestRecordEndpointTLS checks that a record naming a certificate gives an
// https endpoint trusting exactly that file, verified under the name a
// loopback dial uses at the record's start time, because serve validated the
// certificate then and a host command must not fail on one that expired since.
func TestRecordEndpointTLS(t *testing.T) {
	cert, _ := tlstest.Gen(t, t.TempDir(), tlstest.Opts{})
	now := time.Now().Add(-time.Minute)
	ep, err := Record{Listen: "127.0.0.1:8787", TLSCert: cert, Started: now}.Endpoint("tok")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := tlsfile.LeafOf(cert)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ep.URL, "https://") {
		t.Errorf("URL = %q, want an https url", ep.URL)
	}
	if ep.CAFile != cert {
		t.Errorf("CAFile = %q, want %q", ep.CAFile, cert)
	}
	if want := tlsfile.DialName(leaf); ep.ServerName != want {
		t.Errorf("ServerName = %q, want %q", ep.ServerName, want)
	}
	if !ep.VerifyAt.Equal(now) {
		t.Errorf("VerifyAt = %v, want %v", ep.VerifyAt, now)
	}
	if ep.Token != "tok" {
		t.Errorf("Token = %q, want tok", ep.Token)
	}
}

// TestRecordEndpointDialHelpers pins the wildcard-to-loopback rule of the
// exported dial helpers (moved here from the sessions tests), because every
// host command that reaches the server builds its address from them.
func TestRecordEndpointDialHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:8787":   "http://127.0.0.1:8787",
		"[::]:8787":      "http://127.0.0.1:8787",
		"127.0.0.1:8787": "http://127.0.0.1:8787",
		"[::1]:8787":     "http://[::1]:8787",
	} {
		if got := DialURL(in); got != want {
			t.Errorf("DialURL(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"0.0.0.0:8787":   "https://127.0.0.1:8787",
		"127.0.0.1:8787": "https://127.0.0.1:8787",
	} {
		if got := DialURLTLS(in); got != want {
			t.Errorf("DialURLTLS(%q) = %q, want %q", in, got, want)
		}
	}
	if got := DialAddr("0.0.0.0:1"); got != "127.0.0.1:1" {
		t.Errorf("DialAddr(0.0.0.0:1) = %q", got)
	}
}

// TestRecordEndpointNeverHoldsTheTokenInErrors checks that an unreadable or
// unparseable certificate is an error naming the runtime record and never the
// token passed in, because the token must appear in no error text.
func TestRecordEndpointNeverHoldsTheTokenInErrors(t *testing.T) {
	const sentinel = "SENTINEL-TOKEN-do-not-leak-0123456789abcdef"
	garbage := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(garbage, []byte("not a pem"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cert := range []string{"/nonexistent/cert.pem", garbage} {
		_, err := Record{TLSCert: cert}.Endpoint(sentinel)
		if err == nil {
			t.Fatalf("Endpoint with cert %q: want an error", cert)
		}
		if !strings.Contains(err.Error(), "named in its runtime record") {
			t.Errorf("error %q does not name the runtime record", err)
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Errorf("error %q holds the token", err)
		}
	}
}
