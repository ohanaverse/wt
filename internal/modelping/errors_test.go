package modelping

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/urlrule"
)

// TestErrorTextsAreByteForByte pins the ping errors' texts as moved from
// modelclient: callers and scripts match on these strings, so the move below
// modelclient may not change a byte of any of them.
func TestErrorTextsAreByteForByte(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"unreachable",
			&UnreachableError{Addr: "127.0.0.1:8787", Reason: "connection refused"},
			"model server at 127.0.0.1:8787 is not reachable (connection refused) — start it with 'wt-model serve --listen 127.0.0.1:8787 --token-file PATH', or fix url under [model-server] in config.toml"},
		{"unreachable at a hidden url",
			&UnreachableError{Addr: urlrule.Hidden},
			(&CredentialsInURLError{}).Error()},
		{"unreachable at an unparsed url",
			&UnreachableError{Addr: UnparsedAddr, Reason: UnbuildableRequest},
			UnbuildableRequest + " (it is not shown) — write it as http://HOST:PORT under [model-server] in config.toml, or in WT_MODEL_URL"},
		{"unauthorized",
			&UnauthorizedError{Addr: "h:1"},
			"model server at h:1 refused the token (" + modelapi.MsgUnauthorized + ") — check token_file under [model-server] in config.toml and that the server was started with the same token"},
		{"skew, server behind",
			&SkewError{"h:1", 2, 1},
			"model server at h:1 speaks API major 2, this wt speaks 1 — upgrade wt"},
		{"skew, server ahead",
			&SkewError{"h:1", 0, 1},
			"model server at h:1 speaks API major 0, this wt speaks 1 — upgrade wt-model"},
		{"schema, server older",
			&SchemaError{"h:1", 1, 2},
			"model server at h:1 speaks catalog schema 1, this wt needs 2 — restart wt-model (it is older than this wt)"},
		{"schema, server newer",
			&SchemaError{"h:1", 3, 2},
			"model server at h:1 sends catalog schema 3, this wt reads up to 2 — upgrade wt"},
		{"not a wt-model",
			&NotModelServerError{"h:1", "x"},
			"h:1 is not a wt-model server (x) — check url under [model-server] in config.toml"},
		{"answer too large",
			&ResponseTooLargeError{"h:1", 32 << 20},
			"model server at h:1 sent an answer larger than 32 MiB — this wt reads answers up to that size"},
		{"credentials in url",
			&CredentialsInURLError{},
			"the model server url contains an @ (anywhere in it, read as a user:password); wt does not use credentials in the url: use a token file (WT_MODEL_TOKEN_FILE or token_file under [model-server]); write a literal @ in a path as %40"},
	}
	for _, c := range cases {
		if got := c.err.Error(); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}

	// Clean applies inside every text: a hostile Why cannot forge a line or
	// override the direction of the rest.
	hostile := (&NotModelServerError{Addr: "h:1", Why: "a\nb‮"}).Error()
	if strings.Contains(hostile, "\n") {
		t.Errorf("a newline survived the text: %q", hostile)
	}
	if strings.Contains(hostile, "‮") {
		t.Errorf("an RLO (U+202E) survived the text: %q", hostile)
	}
}

// TestUnauthorizedErrorWordsTheSource pins the remote and local 401 texts:
// no source keeps the old host text; file and literal sources name their
// origin (the Setup tab's local fallback and the Mode tab's entered file
// included, #800), and local mode gets host recovery instead of a refused
// import.
// Why: the way out must work on both a remote client and a one-machine setup.
func TestUnauthorizedErrorWordsTheSource(t *testing.T) {
	head := "model server at 127.0.0.1:8787 refused the token (" + modelapi.MsgUnauthorized + ")"
	rot := " — if the server's token was rotated, get the new one: on the server host run `wt-model token copy-to THIS-HOST`, or here `wt token import`; if not, "
	cases := []struct {
		name string
		e    UnauthorizedError
		want string
	}{
		{"config", UnauthorizedError{Addr: "127.0.0.1:8787", TokenFile: "/h/remote-model-server.token", Source: TokenSourceConfig},
			head + " from /h/remote-model-server.token (config token_file)" + rot + "check token_file under [model-server] in config.toml and that the server was started with the same token"},
		{"env file", UnauthorizedError{Addr: "127.0.0.1:8787", TokenFile: "/h/t", Source: TokenSourceEnvFile},
			head + " from /h/t (WT_MODEL_TOKEN_FILE)" + rot + "check the file WT_MODEL_TOKEN_FILE names and that the server was started with the same token"},
		{"local config", UnauthorizedError{Addr: "127.0.0.1:8787", TokenFile: "/h/server.token", Source: TokenSourceConfig, Local: true},
			head + " from /h/server.token (config token_file) — if the server's token was rotated, run `wt-model token status` on this machine, then `wt-model restart` if its token file is newer; make this token source match and relaunch this session; if not, check token_file under [model-server] in config.toml and that the server was started with the same token"},
		{"literal", UnauthorizedError{Addr: "127.0.0.1:8787", Source: TokenSourceEnvLiteral},
			head + " from WT_MODEL_TOKEN — unset it to use the token file under [model-server], or set it to the server's current token"},
		{"local fallback", UnauthorizedError{Addr: "127.0.0.1:8787", TokenFile: "/h/server.token", Source: TokenSourceLocal, Local: true},
			head + " from /h/server.token (wt-model's own token file) — if the server's token was rotated, run `wt-model token status` on this machine, then `wt-model restart` if its token file is newer; if not, check that the server was started with this token file"},
		{"entered file", UnauthorizedError{Addr: "127.0.0.1:8787", TokenFile: "/h/typed.token", Source: TokenSourceEntered},
			head + " from /h/typed.token (the token file entered)" + rot + "check the token file entered and that the server was started with the same token"},
		{"no source keeps the old text", UnauthorizedError{Addr: "127.0.0.1:8787"},
			head + " — check token_file under [model-server] in config.toml and that the server was started with the same token"},
		{"a file source without a file keeps the old text", UnauthorizedError{Addr: "127.0.0.1:8787", Source: TokenSourceConfig},
			head + " — check token_file under [model-server] in config.toml and that the server was started with the same token"},
	}
	for _, c := range cases {
		if got := c.e.Error(); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	dirty := UnauthorizedError{Addr: "h:1", TokenFile: "/p\x1b[31m\nx", Source: TokenSourceConfig}
	if strings.ContainsAny(dirty.Error(), "\x1b\n") {
		t.Errorf("control characters survived: %q", dirty.Error())
	}
}

// TestAddrNeverEchoesTheURL pins Addr's fail-closed display: an '@' url shows
// the placeholder whole, a url with no host shows the fixed no-host stand-in,
// and an ordinary one shows only its host:port — never a piece of the raw url.
func TestAddrNeverEchoesTheURL(t *testing.T) {
	if got := Addr("http://u:p@h:1"); got != urlrule.Hidden {
		t.Errorf("Addr of an '@' url = %q, want %q", got, urlrule.Hidden)
	}
	if got := Addr("hostzz9"); got != UnparsedAddr {
		t.Errorf("Addr of a hostless url = %q, want %q", got, UnparsedAddr)
	}
	if got := Addr("http://127.0.0.1:8787/x/"); got != "127.0.0.1:8787" {
		t.Errorf("Addr = %q, want %q", got, "127.0.0.1:8787")
	}
}

// TestEndpointOriginAndGateway pins the endpoint pair the ping and gateway
// code share: Origin drops every trailing slash, Gateway passes origin and
// token through unchanged.
func TestEndpointOriginAndGateway(t *testing.T) {
	ep := Endpoint{URL: "http://h:1//", Token: "t"}
	if got := ep.Origin(); got != "http://h:1" {
		t.Errorf("Origin() = %q, want %q", got, "http://h:1")
	}
	origin, token := ep.Gateway()
	if origin != "http://h:1" || token != "t" {
		t.Errorf("Gateway() = (%q, %q), want (%q, %q)", origin, token, "http://h:1", "t")
	}
}

// TestUnauthorizedCheckHintNamesTheSource pins the "check ..." clause the
// session heartbeat's 401 note uses, per token source: each names where the
// token came from (and its file), and no source keeps the old config wording.
// Why: #800 - the note named token_file under [model-server] even when the
// token came from WT_MODEL_TOKEN_FILE or WT_MODEL_TOKEN.
func TestUnauthorizedCheckHintNamesTheSource(t *testing.T) {
	cases := []struct {
		name string
		e    UnauthorizedError
		want string
	}{
		{"config", UnauthorizedError{TokenFile: "/h/remote.token", Source: TokenSourceConfig},
			"check token_file under [model-server] in config.toml, which names /h/remote.token"},
		{"env file", UnauthorizedError{TokenFile: "/h/t", Source: TokenSourceEnvFile},
			"check /h/t, the file WT_MODEL_TOKEN_FILE names"},
		{"literal", UnauthorizedError{Source: TokenSourceEnvLiteral},
			"check WT_MODEL_TOKEN: unset it to use the token file under [model-server], or set it to the server's current token"},
		{"local fallback", UnauthorizedError{TokenFile: "/h/server.token", Source: TokenSourceLocal},
			"check /h/server.token, wt-model's own token file"},
		{"entered file", UnauthorizedError{TokenFile: "/h/typed", Source: TokenSourceEntered},
			"check /h/typed, the token file entered"},
		{"no source", UnauthorizedError{},
			"check token_file under [model-server] in config.toml"},
		{"a file source without a file", UnauthorizedError{Source: TokenSourceEnvFile},
			"check token_file under [model-server] in config.toml"},
	}
	for _, c := range cases {
		if got := c.e.CheckHint(); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	dirty := UnauthorizedError{TokenFile: "/p\x1b[31m\nx", Source: TokenSourceEnvFile}
	if strings.ContainsAny(dirty.CheckHint(), "\x1b\n") {
		t.Errorf("control characters survived: %q", dirty.CheckHint())
	}
}
