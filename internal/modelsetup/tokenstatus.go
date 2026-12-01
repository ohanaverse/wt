package modelsetup

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// HoldsState is whether the running server accepts the token file's token.
type HoldsState int

const (
	// HoldsYes: the server answered the ping made with the file's token.
	HoldsYes HoldsState = iota
	// HoldsNo: the server answered 401 to the file's token.
	HoldsNo
	// HoldsUnreachable: no answer was had (no server, a TLS failure, a wrong
	// kind of server) or no token could be tried.
	HoldsUnreachable
)

// CopyState is how a client copy of the token compares with the server's file.
type CopyState string

const (
	CopySame    CopyState = "same"
	CopyDiffers CopyState = "differs"
	CopyAbsent  CopyState = "absent"
)

// TokenStatus is what `wt-model token status` shows. It holds names, states
// and the fingerprint only: never the token, and no byte of any file read.
type TokenStatus struct {
	File   TokenFileState
	Record RecordState
	Holds  HoldsState
	// HoldsReason is cleaned: the sentence after "no — ", or the reason in
	// "not reachable (...)"; "" for HoldsYes.
	HoldsReason string
	// Copies are the client copies on this machine, compared in memory.
	Copies []struct {
		Path  string
		State CopyState
	}
	// Holders are the files the scan found holding the current value.
	Holders []string
	// Orphan is an earlier setup's token file nothing reads, when present.
	Orphan string
	// ConfigErr is the cleaned text of config.toml's parse error, "" when it
	// read.
	ConfigErr string
}

// TokenStatusWant says how far the scan reaches.
type TokenStatusWant struct {
	// ScanTranscripts adds the agents' transcript directories to the scan.
	ScanTranscripts bool
}

// tokenNoneReason is why a file that cannot be read is not pinged.
const tokenNoneReason = "no token to check"

// ObserveTokenStatus reads the token file, the runtime record and the client
// copies, and asks the running server whether it accepts the file's token by
// pinging it with that token. It is read-only: it writes nothing, asks no
// session endpoint, and the token lives in a local for the call and is never
// formatted, stored or put in an error.
func ObserveTokenStatus(ctx context.Context, env Env, w TokenStatusWant) TokenStatus {
	st := ObserveService(ctx, env, ServiceObserve{SkipSessions: true})
	ts := TokenStatus{File: st.Token, Record: st.Record}
	if cfg := env.Config.Read(); cfg.ParseErr != nil {
		ts.ConfigErr = modelping.Clean(cfg.ParseErr.Error())
	}

	tok, reason := readStatusToken(env, st.Token)
	scrub := func(s string) string {
		s = modelping.Clean(s)
		if tok != "" {
			s = strings.ReplaceAll(s, tok, "[token]")
		}
		return s
	}
	if reason != "" {
		ts.Holds, ts.HoldsReason = HoldsUnreachable, reason
	} else {
		ts.Holds, ts.HoldsReason = askServer(ctx, env, st, tok, scrub)
	}

	remote := modelmode.RemoteTokenPath(st.ConfigHome)
	if st.ConfigHome != "" {
		ts.Copies = append(ts.Copies, struct {
			Path  string
			State CopyState
		}{remote, copyState(env, remote, tok)})
	}
	var skip []string
	if st.ConfigHome != "" {
		skip = []string{remote}
	}
	rep := ScanStale(ctx, env, st, tok, ScanOptions{Transcripts: w.ScanTranscripts, Skip: skip})
	ts.Holders, ts.Orphan = rep.Holding, rep.Orphan
	return ts
}

// readStatusToken reads the token the server would load from the file. A
// reason (never the token) says why none can be tried: a missing, empty or
// unreadable file, or a loose one that serve itself would refuse to load and
// that is never read.
func readStatusToken(env Env, f TokenFileState) (tok, reason string) {
	if f.HasKind && f.Kind == tokenfile.KindLoose {
		return "", fmt.Sprintf("the token file is loose; run `chmod 600 %s`", f.Path)
	}
	if !f.Exists || f.Problem != "" {
		return "", tokenNoneReason
	}
	raw, err := env.FS.ReadFile(f.Path)
	if err != nil {
		return "", tokenNoneReason
	}
	tok = strings.TrimSpace(string(raw))
	if tok == "" {
		return "", tokenNoneReason
	}
	return tok, ""
}

// askServer pings the server with tok and classifies the answer: the
// record's endpoint (TLS fields included) when one was read, else the plist's
// --listen with the home's [gateway] TLS setting (noRecordEndpoint).
func askServer(ctx context.Context, env Env, st ServiceState, tok string, scrub func(string) string) (HoldsState, string) {
	var ep modelping.Endpoint
	switch {
	case st.Record.Seen:
		var err error
		if ep, err = st.Record.Record.Endpoint(tok); err != nil {
			return HoldsUnreachable, scrub(err.Error())
		}
	case st.Agent.Listen != "":
		var reason string
		if ep, reason = noRecordEndpoint(env, st.Agent.Listen, tok); reason != "" {
			return HoldsUnreachable, scrub(reason)
		}
	default:
		return HoldsUnreachable, "no runtime record and no listen address in the plist"
	}
	_, kind, msg, err := env.Net.Ping(ctx, ep)
	if err == nil {
		return HoldsYes, ""
	}
	if kind == modelping.KindUnauthorized {
		if st.Record.Seen && st.Token.ModTime.After(st.Record.Record.Started) {
			return HoldsNo, "started before the file changed; run `wt-model restart`"
		}
		return HoldsNo, "the server holds a different token; run `wt-model restart`"
	}
	if msg == "" {
		msg = err.Error()
	}
	return HoldsUnreachable, scrub(msg)
}

// noRecordEndpoint is the endpoint of the plist's listen when no runtime
// record can give one: serviceEndpoint's plain http, made https with the
// home's certificate when [gateway] says serve speaks TLS (the reading the
// Mode tab's local url follows), so a TLS server with no record is not
// pinged in the clear. [gateway] settings that cannot be used give a reason
// and no endpoint, never a silent http://. The certificate is checked at the
// current time, as nothing records when the server started.
func noRecordEndpoint(env Env, listen, tok string) (modelping.Endpoint, string) {
	ep := serviceEndpoint(listen, tok)
	tls := env.Config.LocalTLS()
	if tls.Err != "" {
		return modelping.Endpoint{}, "wt-model's TLS settings cannot be used (" + tls.Err + ")"
	}
	if tls.On {
		ep.URL, ep.CAFile, ep.ServerName = servestate.DialURLTLS(listen), tls.Cert, tls.DialName
		ep.VerifyAt = env.Host.Now()
	}
	return ep, ""
}

// copyState compares the client copy at path with tok in memory. A copy that
// cannot be read counts as absent: nothing is known to be held there.
func copyState(env Env, path, tok string) CopyState {
	raw, err := env.FS.ReadFile(path)
	if err != nil {
		return CopyAbsent
	}
	if tok != "" && strings.TrimSpace(string(raw)) == tok {
		return CopySame
	}
	return CopyDiffers
}

// Format is the status block, one line per row, in the order the spec gives.
// Times are written in their own zone, so the text does not depend on the
// machine's.
func (s TokenStatus) Format() string {
	var b strings.Builder
	row := func(label, value string) { fmt.Fprintf(&b, "%-13s%s\n", label, value) }
	f := s.File
	loose := f.HasKind && f.Kind == tokenfile.KindLoose

	row("token file", f.Path)
	if !f.ModTime.IsZero() {
		if f.Perm&0o077 != 0 {
			row("mode", fmt.Sprintf("%04o (loose: chmod 600 %s)", f.Perm&0o777, f.Path))
		} else {
			row("mode", fmt.Sprintf("%04o (ok)", f.Perm&0o777))
		}
		row("modified", f.ModTime.Format("2006-01-02 15:04:05"))
	}
	switch {
	case loose:
		row("fingerprint", "not read (the file is loose)")
	case f.Fingerprint != "":
		row("fingerprint", f.Fingerprint)
		if f.Short {
			b.WriteString("warning     the token is shorter than 32 characters; wt-model token rotate replaces it with a generated one\n")
		}
	case f.Problem != "":
		row("problem", f.Problem)
	}

	if s.ConfigErr != "" {
		row("config", "cannot be read: "+s.ConfigErr)
	}
	if s.Record.Seen {
		r := s.Record.Record
		row("server", fmt.Sprintf("pid %d, listening %s, started %s", r.PID, r.Listen, r.Started.Format("2006-01-02 15:04:05")))
	} else {
		row("server", "no runtime record")
	}
	const holds = "server holds this token   "
	switch s.Holds {
	case HoldsYes:
		b.WriteString(holds + "yes\n")
	case HoldsNo:
		b.WriteString(holds + "no — " + s.HoldsReason + "\n")
	default:
		b.WriteString(holds + "not reachable (" + s.HoldsReason + ")\n")
	}

	b.WriteString("client copies on this machine\n")
	width := 0
	for _, c := range s.Copies {
		width = max(width, len(c.Path))
	}
	for _, c := range s.Copies {
		fmt.Fprintf(&b, "  %-*s   %s\n", width, c.Path, c.State)
	}
	holders := "none"
	if len(s.Holders) > 0 {
		holders = strings.Join(s.Holders, ", ")
	}
	b.WriteString("  files holding the current value: " + holders + "\n")
	if s.Orphan != "" {
		b.WriteString("  orphan: " + filepath.Clean(s.Orphan) + " (not read by wt; delete it)\n")
	}
	return b.String()
}
