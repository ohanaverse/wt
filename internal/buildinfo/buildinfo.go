// Package buildinfo is the build identity of wt, wt-session and wt-model:
// which source the binary was built from. The Makefile stamps the variables
// below with -ldflags -X; a binary built without them reports "unknown"
// rather than a made-up number.
package buildinfo

// Stamped at build time (wt/Makefile LDFLAGS), e.g.
//
//	-X github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo.Version=v1-3-gabc1234
var (
	// Version is `git describe --tags --always --dirty --abbrev=12`, or the
	// first 12 characters of the commit an installer passed for a tarball
	// build.
	Version string
	// Commit is the full commit sha the source came from.
	Commit string
	// Built is the UTC build date, YYYY-MM-DD.
	Built string
	// RepoRoot is the checkout the binary was built in, stamped only by
	// `make install` / `install-all` (wt/Makefile's build target); empty for
	// a client build (`make install-client`, install.sh), which updates
	// through install.sh.
	RepoRoot string
	// Ref is the git ref an installer was asked for (LOCAL_AI_REF).
	Ref string
)

// Info is the stamped identity as one value.
type Info struct {
	Version, Commit, Built, RepoRoot, Ref string
}

// Current returns the stamped identity; an empty Version becomes "unknown".
func Current() Info {
	i := Info{Version: Version, Commit: Commit, Built: Built, RepoRoot: RepoRoot, Ref: Ref}
	if i.Version == "" {
		i.Version = "unknown"
	}
	return i
}

// String is "<Version> (<short commit>, <Built>)", or just Version when the
// commit and the date are both empty.
func (i Info) String() string {
	short := i.Commit
	if len(short) > 7 {
		short = short[:7]
	}
	switch {
	case short == "" && i.Built == "":
		return i.Version
	case short == "":
		return i.Version + " (" + i.Built + ")"
	case i.Built == "":
		return i.Version + " (" + short + ")"
	}
	return i.Version + " (" + short + ", " + i.Built + ")"
}

// Known reports whether the binary was stamped with a version.
func (i Info) Known() bool { return i.Version != "unknown" }
