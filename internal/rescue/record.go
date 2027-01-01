package rescue

import (
	"fmt"
	"strings"

	"github.com/ohanaverse/wt/internal/cleanup"
	"github.com/ohanaverse/wt/internal/dirtsnap"
)

// recordEnv is the identity every record commit carries, so the record never
// depends on the user's git config (which may be unset).
var recordEnv = []string{
	"GIT_AUTHOR_NAME=wt rescue", "GIT_AUTHOR_EMAIL=wt@invalid",
	"GIT_COMMITTER_NAME=wt rescue", "GIT_COMMITTER_EMAIL=wt@invalid",
}

// hasControl reports a rune that cannot sit in a commit trailer.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// hooksOff is the config every record git call runs with: update-ref runs the
// repository's reference-transaction hook, which must not refuse or rewrite
// the record (the destination's worktree add turns hooks off the same way).
var hooksOff = []string{"core.hooksPath=/dev/null"}

// buildRecord writes the two commits that prove a rescue and names the ref
// that will keep them: I (the source's index tree, parent the source's HEAD)
// and W (the source's working-tree tree, parent I). It only adds objects,
// which nothing references until createRecordRef runs (gc collects them if it
// never does); the source is read.
func buildRecord(src sgit, p *Plan) (Record, error) {
	srcPath := cleanup.ResolvePath(p.Source.Path)
	refName := p.Source.Ref
	if refName == "" {
		refName = "detached"
	}
	// A detached root's plan names no branch when its commits are on one
	// already: the trailer must still be one clean value (ListRecords drops
	// a record without), so it reads "detached", as Wt-Source-Ref does.
	destBranch := p.Branch
	if destBranch == "" {
		destBranch = "detached"
	}
	for _, v := range []string{srcPath, refName, destBranch, p.DestPath} {
		if hasControl(v) {
			return Record{}, fmt.Errorf("a control character in %q cannot be written as a trailer", v)
		}
	}
	msg := "wt rescue record\n\n" + strings.Join([]string{
		cleanup.TrailerVersion + ": 1",
		cleanup.TrailerSourcePath + ": " + srcPath,
		cleanup.TrailerSourceRef + ": " + refName,
		cleanup.TrailerSourceHead + ": " + p.Source.Head,
		cleanup.TrailerDestBranch + ": " + destBranch,
		cleanup.TrailerDestPath + ": " + p.DestPath,
	}, "\n") + "\n"

	itree, err := dirtsnap.IndexTree(src.dir, src.out, true)
	if err != nil {
		return Record{}, err
	}
	wtree, err := dirtsnap.Build(src.dir, src.out, true, dirtsnap.Limits{})
	if err != nil {
		return Record{}, err
	}
	ci := sgit{dir: src.dir, env: recordEnv, config: hooksOff}
	commit := func(tree, parent string) (string, error) {
		return ci.text2(msg, "commit-tree", tree, "-p", parent, "-F", "-")
	}
	i, err := commit(itree, p.Source.Head)
	if err != nil {
		return Record{}, err
	}
	w, err := commit(wtree, i)
	if err != nil {
		return Record{}, err
	}
	if len(w) < cleanup.RecordIDLen {
		return Record{}, fmt.Errorf("unexpected commit id %q", w)
	}
	return Record{Ref: RecordRefPrefix + w[:cleanup.RecordIDLen], Commit: w}, nil
}

// createRecordRef creates the record's ref, the one ref write of a rescue.
func createRecordRef(src sgit, rec Record) error {
	return updateRecordRef(src, rec.Ref, rec.Commit)
}

// updateRecordRef creates ref at commit and nothing else: an existing ref at
// the same commit counts as written, at another commit it is an error. It is
// a variable so a test can fail the one step.
var updateRecordRef = func(src sgit, ref, commit string) error {
	g := sgit{dir: src.dir, config: hooksOff}
	_, err := g.out(nil, "update-ref", ref, commit, "")
	if err == nil {
		return nil
	}
	if cur, e := g.text("rev-parse", "--verify", "-q", ref); e == nil && cur == commit {
		return nil
	}
	return err
}
