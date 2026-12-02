// Package modelping is one ping of the model server and its classification:
// the endpoint it talks to, the typed errors a ping ends in, the address an
// error text shows, and Clean — the one printable line every string a remote
// server can influence is flattened to (style guide M11). It sits below
// modelclient, which aliases these names so existing callers keep their
// types, and imports only stdlib, modelapi and urlrule, so the model side can
// link it without reaching for the session client (TestModeLeavesStayOffTheClient).
package modelping

import (
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/ohanaverse/local-ai-setup/wt/internal/urlrule"
)

// TokenSource says where an Endpoint's token came from. The empty value means
// the caller did not say (a host command, or a token pasted into the Mode
// tab), and the 401 then keeps its old text.
type TokenSource string

const (
	// TokenSourceConfig is token_file under [model-server] in config.toml.
	TokenSourceConfig TokenSource = "config"
	// TokenSourceEnvFile is the file WT_MODEL_TOKEN_FILE names.
	TokenSourceEnvFile TokenSource = "env-file"
	// TokenSourceEnvLiteral is the literal WT_MODEL_TOKEN.
	TokenSourceEnvLiteral TokenSource = "env"
	// TokenSourceLocal is wt-model's own token file, the one its LaunchAgent
	// serves with: a local-mode check's fallback when no session token is set.
	TokenSourceLocal TokenSource = "local"
	// TokenSourceEntered is a token file typed into the Mode tab for a check.
	TokenSourceEntered TokenSource = "entered"
)

// Endpoint is where the model server is and the token that opens it.
// CAFile, when set, is a PEM file of extra trusted roots added to the system
// pool for an https url (decision 14); ServerName, when set, is the name the
// server's certificate is verified as (a host command dialling loopback sets
// it to the certificate's own name, tlsfile.DialName).
//
// VerifyAt, when set, is the time certificates are verified at instead of
// now: a host command verifies serve's own certificate (still only the
// CAFile, chain and name) as of the time serve started and validated it,
// since serve keeps serving it until restarted (decision 13).
//
// Notes are the notes modelclient.ResolveEndpoint found while resolving it
// (a ca_file ignored for an http url, a CA without name constraints): the
// session prints each once as a "wt: note:" line. Nothing else reads them.
type Endpoint struct {
	URL, Token string
	CAFile     string
	ServerName string
	VerifyAt   time.Time
	Notes      []string

	// TokenFile is the token file the token was read from, and TokenSource is
	// where that path came from (modelclient.ResolveEndpoint sets both). Empty
	// means unknown: a token from a literal has no file, and a host command's
	// endpoint states neither, so the 401 keeps its old text.
	TokenFile   string
	TokenSource TokenSource
	// Local marks a session in local mode, where recovery is wt-model token
	// status/restart on this machine rather than the refused wt token import.
	Local bool
}

// Unauthorized is the typed 401 for this endpoint, with its source and mode.
func (e Endpoint) Unauthorized() *UnauthorizedError {
	return &UnauthorizedError{Addr: Addr(e.URL), TokenFile: e.TokenFile, Source: e.TokenSource, Local: e.Local}
}

// WithTokenSource fills the source and local mode of a *UnauthorizedError
// found in err (errors.As) and returns err; nil and other errors pass through.
func (e Endpoint) WithTokenSource(err error) error {
	if err == nil {
		return nil
	}
	var ue *UnauthorizedError
	if errors.As(err, &ue) {
		ue.TokenFile, ue.Source, ue.Local = e.TokenFile, e.TokenSource, e.Local
	}
	return err
}

// Origin is the URL without trailing slashes.
func (e Endpoint) Origin() string { return strings.TrimRight(e.URL, "/") }

// Gateway returns the origin and token a streaming gateway client needs.
func (e Endpoint) Gateway() (origin, token string) { return e.Origin(), e.Token }

// UnparsedAddr stands in for host:port when the url has no host url.Parse
// can find: the raw origin is never echoed in its place.
const UnparsedAddr = "(the configured url, which names no host)"

// UnbuildableRequest is the reason given when net/http cannot build a
// request from the url: its own error quotes the whole url.
const UnbuildableRequest = "the model server url does not parse as a url with a host"

// Addr is host:port of rawURL, as the error texts and the server's --listen
// flag name it. It never echoes the raw url: one holding an '@' is
// urlrule.Hidden whole (no parsing, HasUserinfo), and one url.Parse finds no
// host in is the fixed UnparsedAddr.
func Addr(rawURL string) string {
	if urlrule.HasUserinfo(rawURL) {
		return urlrule.Hidden
	}
	if u, err := url.Parse(Endpoint{URL: rawURL}.Origin()); err == nil && u.Host != "" {
		return u.Host
	}
	return UnparsedAddr
}

// Clean is s as one printable line: every control and bidi rune is dropped (a
// tab, newline or carriage return becomes a space) and whitespace runs
// collapse to one space. The server is a remote party (style guide M11), so
// every string it sends passes through here before wt shows it. It mirrors
// cleanup.Flatten, which this package cannot import (cleanup pulls in git);
// a test in modelserver keeps the two equal.
func Clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
