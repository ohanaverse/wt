package servestate

import (
	"context"
	"fmt"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// Sessions asks the server r names for its catalog and returns the model ids
// that have at least one client session, mapped to that count (a non-nil,
// empty map when none has). The token is the host's own credential,
// tokenfile.HostPath(r.TokenFile, r.TokenDir): the host-only token when the
// record's token directory holds one, else r.TokenFile (its
// *tokenfile.Error returned as is, before any request); the address dialled
// is r.Listen, on loopback when it is bound to every interface. A record with
// TLSCert is dialled over https, trusting exactly that certificate file and
// verifying it as the name a loopback dial uses (tlsfile.DialName) at the
// record's start time (serve's own validation); a record
// without it is dialled over http, so a TLS server it does not describe is an
// error, never an empty map. A stale record is the caller's to tolerate: it
// is an unreachable server, an error.
// A record whose pid is no longer running is stale (the server died without
// removing it, and another process may own the port now), so it is an error
// before the token is read or any request is made.
// A token the server restricts to local models is a *LocalOnlyTokenError,
// before any request.
// ctx bounds the whole exchange. No error carries the token.
func Sessions(ctx context.Context, r Record) (map[string]int, error) {
	return sessions(ctx, r, PidAlive)
}

// SessionSummary is what one catalog request says about the live client
// sessions: the count per model id (a model with none is absent) and the count
// per token name (names only, a session once however many models it lists).
// Tokens is nil when the server does not report names (one that predates the
// catalog's session_tokens): unknown, never "none"; a reporting server with no
// live session gives an empty non-nil map.
type SessionSummary struct {
	Models map[string]int
	Tokens map[string]int
}

// Summary is Sessions plus the per-token counts, both read from one catalog
// request, so the two cannot disagree. Its errors are Sessions' and carry no
// token; on an error the summary is zero.
func Summary(ctx context.Context, r Record) (SessionSummary, error) {
	return summary(ctx, r, PidAlive)
}

// sessions is Sessions with the liveness check passed per call (a test seam,
// never a package var).
func sessions(ctx context.Context, r Record, alive func(int) bool) (map[string]int, error) {
	s, err := summary(ctx, r, alive)
	if err != nil {
		return nil, err
	}
	return s.Models, nil
}

// summary reads the catalog once and derives both maps from it.
func summary(ctx context.Context, r Record, alive func(int) bool) (SessionSummary, error) {
	cat, err := catalog(ctx, r, alive)
	if err != nil {
		return SessionSummary{}, err
	}
	out := SessionSummary{Models: map[string]int{}, Tokens: cat.SessionTokens}
	for _, row := range cat.Rows {
		if row.Sessions > 0 {
			out.Models[row.ID] = row.Sessions
		}
	}
	return out, nil
}

// catalog asks the server r names for its catalog (see Sessions for the rules).
func catalog(ctx context.Context, r Record, alive func(int) bool) (modelapi.Catalog, error) {
	var cat modelapi.Catalog
	if !alive(r.PID) {
		return cat, &StaleError{PID: r.PID}
	}
	// The host's own credential: the host-only token in the record's token
	// directory when that file exists (a broken one is loaded and reported,
	// never replaced by the default), else the token file. A record naming
	// no directory (named tokens off, or an older build) keeps the token
	// file: that server reads no host token.
	tok, err := tokenfile.Load(tokenfile.HostPath(r.TokenFile, r.TokenDir))
	if err != nil {
		return cat, err
	}
	// A local-only token's catalog is filtered and does not say so.
	if file := tokenfile.RestrictedBy(r.TokenDir, tok); file != "" {
		return cat, &LocalOnlyTokenError{File: file}
	}
	ep, err := r.Endpoint(tok)
	if err != nil {
		return cat, err
	}
	err = modelping.GetJSON(ctx, ep, "/control/v1/catalog", &cat)
	return cat, err
}

// StaleError is a record whose pid is not running: the server died without
// removing it. Every other Sessions error comes from a server whose process
// is alive, so its client sessions are unknown, never "none".
type StaleError struct{ PID int }

func (e *StaleError) Error() string {
	return fmt.Sprintf("the model server (pid %d) is not running: stale record", e.PID)
}

// LocalOnlyTokenError is a host token the server restricts to local models
// (File, in the token directory, holds its value). The catalog it gets hides
// cloud rows, so its client sessions are unknown, never "none".
type LocalOnlyTokenError struct{ File string }

func (e *LocalOnlyTokenError) Error() string {
	return fmt.Sprintf("the host's token is local-only (%s holds the same value), so the server hides sessions on cloud models; `wt-model token add host` gives the host its own", e.File)
}
