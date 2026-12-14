// The readers of `default` in `wt-model token status`: what still presents the
// token file's value once the host-only token exists (design 5.4). Nothing
// here prints or keeps a token value: a literal WT_MODEL_TOKEN is named by its
// variable only.
package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// Kinds of reader of `default`.
const (
	readerConfig      = "config"       // [model-server] token_file names the default file
	readerEnvFile     = "env-file"     // WT_MODEL_TOKEN_FILE names it
	readerEnvLiteral  = "env-literal"  // WT_MODEL_TOKEN equals its value
	readerClientFile  = "client-file"  // a client config file holds its value
	readerLiveSession = "live-session" // a live session registered under default
)

// defaultReader is one thing that still uses `default`: Kind is one of the
// constants above, Where says where (a path, a variable name, or a count).
type defaultReader struct {
	Kind, Where string
}

// Blocking reports whether the reader would break the host if `default` were
// demoted (config and environment settings); client files and live sessions
// can be listed and asked about instead.
func (r defaultReader) Blocking() bool {
	switch r.Kind {
	case readerConfig, readerEnvFile, readerEnvLiteral:
		return true
	}
	return false
}

// defaultReaders lists the readers of the default token file defaultFile. It
// returns nil unless a valid host token exists (the section only means
// something once there is a token to move to). The scan of client files never
// reads transcripts, and no token value leaves this function.
func (h *host) defaultReaders(ctx context.Context, rec servestate.Store, defaultFile string) []defaultReader {
	if h.serviceEnv == nil || defaultFile == "" {
		return nil
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{})
	return h.readersOf(ctx, env, st, defaultFile)
}

// readersOf is defaultReaders over a service state the caller already
// observed (with sessions), so one command observes once.
func (h *host) readersOf(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, defaultFile string) []defaultReader {
	if st.HostToken.Path == "" || filepath.Clean(st.HostToken.Path) == filepath.Clean(defaultFile) ||
		!st.HostToken.Exists || st.HostToken.Problem != "" {
		return nil
	}
	// default's value, held in this function only: a path that is a symlink
	// to the token file, or a copy of it, compares unequal by path but still
	// presents it.
	// Read the way the server reads it, so a copy compares equal whatever
	// its trailing whitespace.
	tok, _ := tokenfile.Load(defaultFile)
	same := func(p string) bool {
		p = modelmode.ExpandIn(strings.TrimSpace(p), st.Home)
		if p == "" {
			return false
		}
		a, err := filepath.Abs(p)
		if err != nil {
			return false
		}
		if b, err := filepath.Abs(defaultFile); err == nil && a == b {
			return true
		}
		// A file that cannot be read as a token file is not judged a reader.
		v, err := tokenfile.Load(a)
		return err == nil && tok != "" && v == tok
	}

	var out []defaultReader
	if cfg := env.Config.Read(); cfg.Table != nil && same(cfg.Table.TokenFile) {
		out = append(out, defaultReader{readerConfig, "token_file under [model-server] in config.toml"})
	}
	if same(env.Host.Getenv("WT_MODEL_TOKEN_FILE")) {
		out = append(out, defaultReader{readerEnvFile, "WT_MODEL_TOKEN_FILE"})
	}
	if lit := env.Host.Getenv("WT_MODEL_TOKEN"); tok != "" && strings.TrimSpace(lit) == tok {
		out = append(out, defaultReader{readerEnvLiteral, "WT_MODEL_TOKEN"})
	}
	if tok != "" {
		rep := modelsetup.ScanStale(ctx, env, st, tok, modelsetup.ScanOptions{})
		for _, p := range rep.Holding {
			out = append(out, defaultReader{readerClientFile, p})
		}
	}
	switch s := st.Sessions; {
	case s.Outcome == modelsetup.SessionsCounted && s.TokensKnown:
		if n := s.Tokens[tokenfile.DefaultName]; n >= 1 {
			out = append(out, defaultReader{readerLiveSession, fmt.Sprintf("%d live session(s) registered under default", n)})
		}
	case s.Outcome == modelsetup.SessionsCounted:
		out = append(out, unknownSessions("the server did not report which token each session registered under"))
	case s.Outcome == modelsetup.SessionsRefused:
		out = append(out, unknownSessions("the server refused the token its runtime record names"))
	case s.Outcome == modelsetup.SessionsUnread:
		out = append(out, unknownSessions(s.Reason))
	}
	return out
}

// unknownSessions is the live-session reader when the sessions under default
// cannot be counted: askable, never "none", since a host session launched
// before a repoint may still present default's value.
func unknownSessions(reason string) defaultReader {
	return defaultReader{readerLiveSession, "live sessions: unknown (" + reason + ")"}
}

// defaultReaderLines is the "readers of default" block of `token status`: nil
// when the host token does not exist (the output is then unchanged).
func (h *host) defaultReaderLines(ctx context.Context, rec servestate.Store, defaultFile string) []string {
	if h.serviceEnv == nil || defaultFile == "" {
		return nil
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{})
	if filepath.Clean(st.HostToken.Path) == filepath.Clean(defaultFile) || !st.HostToken.Exists || st.HostToken.Problem != "" {
		return nil
	}
	readers := h.readersOf(ctx, env, st, defaultFile)
	if len(readers) == 0 {
		return []string{"readers of default  none found"}
	}
	lines := []string{"readers of default"}
	for _, r := range readers {
		lines = append(lines, fmt.Sprintf("  %-13s %s", r.Kind, r.Where))
	}
	return lines
}
