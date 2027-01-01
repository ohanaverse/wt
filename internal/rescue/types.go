// Package rescue copies a worktree's local-only work into a new branch and a
// new linked worktree, leaving the source exactly as it found it. It only
// creates: the source is read (git with optional locks off, never an index
// refresh), the destination is new, and nothing here deletes, switches or
// moves a ref. A failure after the destination exists keeps it, so the half
// built result is visible and recoverable (`wt remove` has its own proofs).
// Deletion belongs to internal/removal alone.
//
// The engine takes any worktree as its source (the primary checkout too) and
// a destination name; policy about which sources a command offers lives in
// the command layer and in Preflight's refusals.
package rescue

import (
	"slices"

	"github.com/ohanaverse/wt/internal/cleanup"
)

// Limits on what Preflight accepts to copy: an untracked build directory
// that was not ignored would otherwise be copied silently. The byte limit
// covers the untracked files plus the changed tracked files together (the
// names say "Untracked" for history). Fixed, no flag.
const (
	MaxUntrackedBytes = cleanup.DirtMaxBytes
	MaxUntrackedFiles = cleanup.DirtMaxFiles
)

// RecordRefPrefix starts the name of the ref a rescue record is kept under;
// RecordWarningPrefix starts the one warning line saying no record was
// written (the rescue itself still succeeded).
const (
	RecordRefPrefix     = cleanup.RecordRefPrefix
	RecordWarningPrefix = "record_not_written: "
)

// Record is what a rescue left behind to prove the copy: the ref and the
// commit (W) it points at.
type Record struct{ Ref, Commit string }

// BranchPrefix starts the default name of the new branch.
const BranchPrefix = "rescued/"

// Refusal codes: stable strings, part of the JSON contract
// (docs/contracts/rescue-result.schema.json).
const (
	CodeNotWorktree      = "not_worktree"
	CodePrimary          = "primary"
	CodeNothingToKeep    = "nothing_to_keep"
	CodeGatesUnknown     = "gates_unknown"
	CodeOperation        = "operation_in_progress"
	CodeUnmerged         = "unmerged_paths"
	CodeHiddenIndex      = "hidden_index_flags"
	CodeSubmodule        = "submodule_change"
	CodeStagedAndEdited  = "staged_and_modified"
	CodeIntentToAdd      = "intent_to_add"
	CodeNestedRepo       = "nested_repo"
	CodeSpecialFile      = "special_file"
	CodeTooLarge         = "too_large"
	CodeLineEndings      = "line_endings"
	CodeContentFilter    = "content_filter"
	CodeNameUnavailable  = "name_unavailable"
	CodeSourceChanged    = "source_changed"
	CodeUnreadable       = "unreadable"
	CodeVerifyFailed     = "verify_failed"
	CodeCarryFailed      = "carry_failed"
	CodeCreateFailed     = "create_failed"
	CodeSourceChangedMid = "source_changed_while_copying"
)

// Refusal is a reason nothing was created, with its stable code.
type Refusal struct {
	Code    string
	Message string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(code, msg string) *Refusal { return &Refusal{Code: code, Message: msg} }

// Source is the worktree whose work is copied: its path, the full refname of
// the branch it has checked out ("" when detached) and its HEAD commit.
type Source struct {
	Path string
	Ref  string
	Head string
}

// Counts is what a rescue carries and what it leaves behind.
type Counts struct {
	Commits        int   // commits reachable from no remote-tracking ref (Preflight fails rather than leave it unknown); for a detached root, from no branch and no remote-tracking ref
	Staged         int   // paths with a staged change
	Unstaged       int   // paths with an unstaged change
	Untracked      int   // untracked, non-ignored paths copied
	UntrackedBytes int64 // their size
	IgnoredLeft    int   // ignored entries not carried
}

// Plan is a checked rescue: everything Execute will do, decided by Preflight
// and reading only.
type Plan struct {
	Repo     string // the primary checkout, where the new worktree is registered
	Source   Source
	Branch   string // the new branch, short name; in root mode the root's own branch
	DestPath string // the new worktree
	// Detached says the destination is a detached worktree of Branch, which
	// already exists and stays checked out in the root (root mode): no branch
	// is created. Branch is then the root's real branch, so the record's
	// Wt-Dest-Branch trailer names it. For a detached root (SourceDetached)
	// Branch is "" (its commits are on a branch already: nothing to name, the
	// trailer reads "detached") or the branch the caller will create in the
	// destination (Engine.RootNewBranch; the trailer names it). DirName is the destination's
	// directory name under .worktrees (before flattening); "" outside root
	// mode, where the directory follows Branch.
	Detached bool
	// SourceDetached says the source, the root, is on a detached HEAD
	// (root mode with no branch to move).
	SourceDetached bool
	DirName        string
	Start          string // the commit the new branch starts at: the source's HEAD
	Counts         Counts
	Warnings       []string

	untracked        []string    // paths to copy, relative to the source
	tracked          []string    // changed tracked paths (a rename names its new path and its old)
	trackedBytes     int64       // size of the changed tracked files (counts against the byte limit)
	skipStartRecheck bool        // see SkipStartRecheck
	fp               fingerprint // the source as Preflight found it
}

// Status is the frozen outcome string.
type Status string

const (
	StatusMoved     Status = "moved"
	StatusWouldMove Status = "would_move"
	StatusRefused   Status = "refused"
	StatusFailed    Status = "failed"
)

// Outcome is what a rescue did. Created says whether the destination exists
// (so a failed outcome with Created set names a half-built destination to
// keep). Completed lists the steps that finished.
type Outcome struct {
	Status  Status
	Plan    Plan
	Code    string // the Refusal or failure code; "" for moved and would_move
	Reason  string
	Created bool
	// BranchKept says the new branch exists although the worktree creation
	// failed: git made the branch first and the failure came after. Created
	// says whether the worktree directory is there too.
	BranchKept bool
	Completed  []string
	// Record is the proof left in the source's repository; nil unless the
	// rescue moved and the record was written.
	Record *Record
}

// Engine runs a rescue in one repository. G runs git in the repository (any
// of its worktrees); Prior, In and Classify are what cleanup.Rescan needs to
// re-check the source row, as internal/removal's engine takes them.
//
// ForRoot is root mode (`wt restore-root`): the source must be the primary
// checkout on a branch, which is kept rather than copied into a new one, so
// Preflight lifts the primary and nothing-to-keep refusals and plans a
// detached destination (Plan.Detached). The zero value is `wt rescue`.
type Engine struct {
	G        cleanup.Git
	Prior    cleanup.Snapshot
	In       cleanup.GatherInputs
	Classify cleanup.Options
	ForRoot  bool
	// RootNewBranch, with ForRoot and a detached root, is the branch the
	// caller will create at the root's HEAD in the destination after the
	// copy ("" none: the commits are on a branch already). It only shapes the
	// plan (Branch, the directory name, the commit count, the record's
	// Wt-Dest-Branch); rescue creates no branch.
	RootNewBranch string
	// Progress, when non-nil, is called from the untracked-file copy after
	// every progressEvery files and once at the end (done == total), only for
	// a plan of at least progressEvery untracked files. Nil is silent. It is a
	// per-call seam, not a package variable.
	Progress func(done, total int)
}

// progressEvery is the untracked-file count at which Progress starts and the
// step between its calls (about 1.7 s at 17 ms a file).
const progressEvery = 100

// SkipStartRecheck tells Execute that nothing happened between Preflight and
// it that gave the source time to change (no prompt was shown), so the
// fingerprint Preflight took is reused and the start-of-Execute re-read, which
// hashes every changed file a second time, is skipped. The comparison after
// the copy still runs. Call it only on that path; the default re-checks.
func (p *Plan) SkipStartRecheck() { p.skipStartRecheck = true }

// HasDirt says the plan carries uncommitted work: a staged, unstaged or
// untracked path. Without it there is nothing to copy and no record.
func (p *Plan) HasDirt() bool {
	return p.Counts.Staged+p.Counts.Unstaged+p.Counts.Untracked > 0
}

// UntrackedPaths is a copy of the untracked paths the plan carries, relative
// to the source: exactly the list the copy writes, no more.
func (p *Plan) UntrackedPaths() []string { return slices.Clone(p.untracked) }

// SourceUnchanged reads the source afresh and compares it with the
// fingerprint Preflight took and Execute checked the copy against: "" when
// they agree, else what differs first. Any read failure is an error, never
// "".
func (p *Plan) SourceUnchanged() (string, error) {
	now, err := takeFingerprint(sgit{dir: p.Source.Path})
	if err != nil {
		return "", err
	}
	return p.fp.diff(now), nil
}
