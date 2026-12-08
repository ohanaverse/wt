// Package versioncheck compares the build of the session client with the one
// the model server reports in its ping, and words the result for `wt version`
// and the launch warning. It is pure: no git, no I/O. The server's version
// and commit are untrusted text (style guide M11): they are cleaned with
// modelping.Clean before they are compared or printed, so no newline or
// escape byte from a ping reaches the terminal.
package versioncheck

import (
	"fmt"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
)

// Kind is the verdict of a comparison.
type Kind int

const (
	// Match: the two builds are the same commit (and the epochs agree).
	Match Kind = iota
	// BuildsDiffer: the commits differ; the pair may still work.
	BuildsDiffer
	// EpochDiffers: the server reports a compatibility epoch the client lacks.
	EpochDiffers
	// NotReported: the server sent no version (an older or unstamped server).
	NotReported
	// Unknown: the local build is unstamped, or a commit is missing.
	Unknown
)

// Result is one comparison and what is needed to print it.
type Result struct {
	Kind        Kind
	Server      buildinfo.Info
	ServerEpoch int
}

// commitLen is how many characters of a commit are compared.
const commitLen = 12

func prefix(s string) string {
	s = strings.ToLower(s)
	if len(s) > commitLen {
		return s[:commitLen]
	}
	return s
}

// Compare judges the local build against the server's ping. The epoch comes
// first: a nonzero server epoch other than modelapi.ClientServerEpoch is
// EpochDiffers whatever the commits say. The server's version and commit are
// cleaned first (a value that is only control bytes counts as absent).
func Compare(local buildinfo.Info, p modelapi.Ping) Result {
	version, commit := modelping.Clean(p.Version), modelping.Clean(p.Commit)
	r := Result{
		Server:      buildinfo.Info{Version: version, Commit: commit},
		ServerEpoch: p.Epoch,
	}
	switch {
	// While ClientServerEpoch is 1, an absent epoch (0: a server that predates
	// epochs) is not judged. When ClientServerEpoch is raised above 1, change
	// this `p.Epoch != 0` guard to treat 0 as differing: such a server cannot
	// speak the new epoch's API.
	case p.Epoch != 0 && p.Epoch != modelapi.ClientServerEpoch:
		r.Kind = EpochDiffers
	case version == "":
		r.Kind = NotReported
	case !local.Known() || local.Commit == "" || commit == "":
		r.Kind = Unknown
	case prefix(local.Commit) == prefix(commit):
		r.Kind = Match
	default:
		r.Kind = BuildsDiffer
	}
	return r
}

// Warning is one line for the launch (style guide M4: a `wt: warning:` line,
// naming its commands in single quotes, M6), or "" when there is nothing to
// warn of.
func (r Result) Warning() string {
	switch r.Kind {
	case BuildsDiffer:
		return fmt.Sprintf("wt: warning: the model server runs %s, a different build than this client; update with 'wt update' (client) and 'wt-model update' (server)", r.serverName())
	case EpochDiffers:
		return fmt.Sprintf("wt: warning: this client and the model server (%s, epoch %d) are incompatible; run 'wt update' (client) and 'wt-model update' (server) before relying on it", r.serverName(), r.ServerEpoch)
	}
	return ""
}

// serverVersion is the server's version, cleaned again here so a Result built
// without Compare prints no control byte either.
func (r Result) serverVersion() string { return modelping.Clean(r.Server.Version) }

// serverName is the server's version, or "an unreported build" when its ping
// carried none (a server of unknown build still sends its epoch).
func (r Result) serverName() string {
	if v := r.serverVersion(); v != "" {
		return v
	}
	return "an unreported build"
}

// Describe is the server half of the `wt version` output, for every kind.
func (r Result) Describe() string {
	switch r.Kind {
	case Match:
		return "model server: " + r.serverName() + " matches this client"
	case BuildsDiffer:
		return "model server: " + r.serverName() + " (a different build than this client)"
	case EpochDiffers:
		return fmt.Sprintf("model server: %s (incompatible: server epoch %d, client epoch %d)", r.serverName(), r.ServerEpoch, modelapi.ClientServerEpoch)
	case NotReported:
		return "model server: does not report a version (an older or unstamped server)"
	}
	if v := r.serverVersion(); v != "" {
		return "model server: " + v + " (cannot compare: a build commit is unknown)"
	}
	return "model server: cannot compare (a build commit is unknown)"
}
