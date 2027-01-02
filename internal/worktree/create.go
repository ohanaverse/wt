package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// nameKind is what a typed -W name means.
type nameKind int

const (
	nameReuseWorktree  nameKind = iota // a worktree already holds the branch (or the path)
	nameExistingBranch                 // a local branch with no worktree
	nameTrackRemote                    // a remote-tracking ref to track
	nameCreate                         // nothing matches: a new branch
)

// nameClass is what classifyName decided about a typed name.
type nameClass struct {
	kind  nameKind
	path  string // the worktree to reuse or to add (not for nameTrackRemote)
	short string // nameTrackRemote: the local branch to create and track
}

// classifyName decides what name means in dir, given the registered worktree
// entries and parent, the directory whose .worktrees a new worktree goes
// under (worktreesParent(dir)). It is the one decision order behind EnsureForName,
// so a creation is announced for exactly the case that creates (and a reuse
// announces nothing).
// path is the worktree to reuse (nameReuseWorktree) or to add (the others,
// except nameTrackRemote, whose path addTrackingWorktree derives from short).
// A name that cannot be used (empty, default-branch form, path collision, too
// long) is an error.
func classifyName(dir, parent, name string, entries []Entry) (nameClass, error) {
	if name == "" {
		return nameClass{}, fmt.Errorf("worktree name cannot be empty")
	}

	// Already checked out in a worktree? Use it.
	for _, e := range entries {
		if e.Branch == name && e.Path != "" {
			return reuseClass(dir, name, e.Path)
		}
	}

	// A remote-tracking name (origin/feature) resolves like the picker does:
	// reuse a worktree already on the local branch, else create one tracking
	// the remote. remoteRefParts resolves the ref file, which a
	// case-insensitive volume matches in any case; only an exact ref is
	// tracked, by the same rule as the local branch below — tracking a
	// case-only variant would check out the other branch under the wrong
	// name.
	if _, short, ok := remoteRefParts(dir, name); ok {
		exact, err := refExactly(dir, "refs/remotes/"+name)
		if err != nil {
			return nameClass{}, err
		}
		if !exact {
			return nameClass{}, caseVariantError(name)
		}
		for _, e := range entries {
			if e.Branch == short && e.Path != "" {
				return reuseClass(dir, short, e.Path)
			}
		}
		// The local branch the tracking creation would create already exists
		// (and no worktree holds it): `worktree add -b` cannot make a branch
		// that exists, and the name is not a reuse of that branch either (the
		// picker's local row, or typing the bare name, covers that). Refuse
		// here with the commit point's own message (addTrackingWorktree) —
		// before any creation line or question promises the creation.
		if refExists(dir, "refs/heads/"+short) {
			return nameClass{}, localBranchExistsError(short, name)
		}
		// The local name the creation would take must be one git accepts:
		// <remote>/HEAD is a symbolic alias whose short name, HEAD, is not a
		// branch name, and `worktree add -b HEAD` fails only at the commit
		// point, after the creation line promised it.
		if err := checkBranchName(dir, short); err != nil {
			return nameClass{}, err
		}
		// Likewise the path: one another branch holds would leave Plan.Path
		// "" and the creation line naming no worktree.
		if _, err := newWorktreePath(dir, parent, short); err != nil {
			return nameClass{}, err
		}
		return nameClass{kind: nameTrackRemote, short: short}, nil
	}

	path, err := worktreePath(parent, name)
	if err != nil {
		return nameClass{}, err
	}
	// Idempotent: if the path is already a registered worktree for the same
	// branch, reuse it. If it's registered for a DIFFERENT branch — a name
	// that flattens to another's (feature/x and feature-x share
	// .worktrees/feature-x), or a last-component worktree left by an older
	// wt — error rather than silently returning the wrong worktree. The
	// collision error is pathCollision's, the one "already in use" message
	// for -W and the picker.
	if err := pathCollision(entries, path, name); err != nil {
		return nameClass{}, err
	}
	if b, registered := branchAtPath(entries, path); registered {
		if b == "" {
			b = name // a detached registration names no branch; name is what the person typed
		}
		return reuseClass(dir, b, path)
	}
	if err := checkUnoccupied(path); err != nil {
		return nameClass{}, err
	}

	if refExists(dir, "refs/heads/"+name) {
		// refExists resolves the ref file, which a case-insensitive volume
		// matches in any case. Only an exact branch is reused; a case-only
		// variant would check out the other branch under the wrong name.
		exact, err := refExactly(dir, "refs/heads/"+name)
		if err != nil {
			return nameClass{}, err
		}
		if !exact {
			return nameClass{}, caseVariantError(name)
		}
		return nameClass{kind: nameExistingBranch, path: path}, nil
	}
	// Last, so a name git would refuse is an error before the creation is
	// announced (the announcement and git's own failure must agree).
	if err := checkBranchName(dir, name); err != nil {
		return nameClass{}, err
	}
	if err := refNamespaceFree(dir, name); err != nil {
		return nameClass{}, err
	}
	return nameClass{kind: nameCreate, path: path}, nil
}

// caseVariantError is the one refusal for a name that resolves an existing ref
// only through the case-insensitive ref-file lookup: using it would check out
// the other branch under the wrong name.
func caseVariantError(name string) error {
	return fmt.Errorf("branch %q differs only in case from an existing branch; use that branch's exact name", name)
}

// localBranchExistsError is the one refusal for a remote-tracking name whose
// local branch already exists and no worktree holds it: a tracking creation
// makes the local branch, and this one exists. classifyName refuses with it at
// the classification (before the creation is announced) and addTrackingWorktree
// with the same words at the commit point (a branch another session made
// between the classification and the creation), so the two can never disagree.
func localBranchExistsError(short, remoteRef string) error {
	return fmt.Errorf("local branch %q already exists — cannot create from remote %q", short, remoteRef)
}

// reuseClass is the reuse classification for the registered worktree at path
// holding branch — unless only the registration is left. git marks a worktree
// whose directory was deleted prunable and keeps its `git worktree list` entry
// (listWorktrees parses it as ordinary), so the name still classifies as a
// reuse while the path does not exist. A reuse announces no creation and
// Plan.Ensure creates nothing for it, so launching here would promise a
// worktree and then die at chdir. Refuse early and clearly — before any
// creation line or question — naming the fix: `git worktree prune` frees the
// registration (wt never prunes on its own). A directory that is there but is
// no longer this worktree is refused too (CheckSameRepository).
func reuseClass(dir, branch, path string) (nameClass, error) {
	if _, err := os.Stat(path); err != nil {
		return nameClass{}, fmt.Errorf("branch %q is registered to worktree %s, whose directory is gone; run git worktree prune to free it", branch, path)
	}
	if err := CheckSameRepository(dir, path); err != nil {
		return nameClass{}, err
	}
	return nameClass{kind: nameReuseWorktree, path: path}, nil
}

// refExactly reports whether the fully-qualified ref exists with exactly that
// spelling, comparing the names git lists rather than resolving a ref file (a
// case-insensitive volume matches the file in any case).
func refExactly(dir, ref string) (bool, error) {
	out, err := runGit(dir, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return false, fmt.Errorf("git for-each-ref: %w", err)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if l == ref {
			return true, nil
		}
	}
	return false, nil
}

// remoteHeadAlias resolves a <remote>/HEAD name — the remote's symbolic alias
// for its default branch — to the <remote>/<branch> name classification
// understands. ok is false when name is not that shape or the symref does
// not resolve: like refExists, an unreadable ref is simply not an alias, and
// classification answers for the typed name as before (#588).
func remoteHeadAlias(dir, name string) (string, bool) {
	remote, rest, ok := strings.Cut(name, "/")
	if !ok || remote == "" || rest != "HEAD" {
		return "", false
	}
	out, err := runGit(dir, "symbolic-ref", "refs/remotes/"+name)
	if err != nil {
		return "", false
	}
	const prefix = "refs/remotes/"
	target := strings.TrimSpace(string(out))
	if !strings.HasPrefix(target, prefix) || len(target) == len(prefix) {
		return "", false
	}
	return strings.TrimPrefix(target, prefix), true
}

// refNamespaceFree errors when git could not create refs/heads/<name> because
// a local branch already sits on its path: a leaf branch above it (feature
// blocks feature/x) or a branch nested under it (feature/x blocks feature).
// Git nests refs as directories and refuses both at the ref lock — after the
// creation has already been announced — so it is refused here instead.
// With core.ignorecase (git init writes it true on a case-insensitive
// volume) the comparison folds case, so feature blocks Feature/x exactly as
// it blocks feature/x (git's mkdir of refs/heads/Feature collides with the
// refs/heads/feature file); unset or false — a case-sensitive volume —
// compares exactly, and Feature/x is its own name there.
func refNamespaceFree(dir, name string) error {
	out, err := runGit(dir, "for-each-ref", "--format=%(refname)", "refs/heads")
	if err != nil {
		return fmt.Errorf("git for-each-ref: %w", err)
	}
	prefix := "refs/heads/" + name
	fold := gitIgnoreCase(dir)
	for _, l := range strings.Split(string(out), "\n") {
		ref := strings.TrimSpace(l)
		if ref == "" {
			continue
		}
		r, p := ref, prefix
		if fold {
			r, p = strings.ToLower(r), strings.ToLower(p)
		}
		if strings.HasPrefix(r, p+"/") || strings.HasPrefix(p, r+"/") {
			return fmt.Errorf("cannot create branch %q: %q is in the way (git nests branches as directories, so one name cannot sit under the other)",
				name, strings.TrimPrefix(ref, "refs/heads/"))
		}
	}
	return nil
}

// gitIgnoreCase reports whether git compares ref names case-insensitively in
// dir (core.ignorecase, normalized by --bool; git init writes it true when
// the filesystem is case-insensitive).
func gitIgnoreCase(dir string) bool {
	out, err := runGit(dir, "config", "--bool", "--get", "core.ignorecase")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// checkBranchName asks git whether name is a usable branch name, returning
// git's own message when it is not.
func checkBranchName(dir, name string) error {
	if _, err := runGit(dir, "check-ref-format", "--branch", name); err != nil {
		msg := err.Error()
		var ee *exec.ExitError
		if errors.As(err, &ee) && strings.TrimSpace(string(ee.Stderr)) != "" {
			msg = strings.TrimSpace(string(ee.Stderr))
		}
		return fmt.Errorf("invalid branch name %q: %s", name, msg)
	}
	return nil
}

// Plan is one classification of a typed -W name, resolved once: the creation
// line reads it (Creates, Branch, Tracks, Path) and the creation consumes the
// same object (Ensure), so what a user is told and the branch that is made
// come from one set of git probes instead of two.
type Plan struct {
	dir, name string
	parent    string // worktreesParent(dir), read once so Path and Ensure agree
	cls       nameClass
	start     string // the phrase startPhrase returns; empty unless cls creates
}

// Resolve classifies name against the repo at dir once and returns the plan.
// It creates nothing. A name Ensure would reject comes back as that same
// error, so callers can refuse before asking anything.
func Resolve(dir, name string) (*Plan, error) {
	if name == "" {
		return nil, fmt.Errorf("worktree name cannot be empty")
	}
	// <remote>/HEAD is the remote's symbolic alias for its default branch,
	// not a branch name of its own: resolve it before classification so it
	// answers like <remote>/<default> would (reusing a worktree on the
	// default, or creating one tracking it) instead of falling to git's raw
	// "not a valid branch name" (#588).
	if resolved, ok := remoteHeadAlias(dir, name); ok {
		name = resolved
	}
	entries, err := listWorktrees(dir, dir)
	if err != nil {
		return nil, err
	}
	parent, err := worktreesParent(dir)
	if err != nil {
		return nil, err
	}
	cls, err := classifyName(dir, parent, name, entries)
	if err != nil {
		return nil, err
	}
	p := &Plan{dir: dir, name: name, parent: parent, cls: cls}
	if cls.kind == nameCreate {
		if p.start, err = startPhrase(dir); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Creates reports whether Ensure will create a new branch (git worktree add
// -b for a branch that does not exist), as opposed to reusing a worktree or
// checking out an existing or remote-tracking branch.
func (p *Plan) Creates() bool { return p.cls.kind == nameCreate }

// Branch is the branch the planned worktree checks out: the typed name, or the
// local branch a remote-tracking name creates.
func (p *Plan) Branch() string {
	if p.cls.kind == nameTrackRemote {
		return p.cls.short
	}
	return p.name
}

// Tracks is the remote-tracking ref the new local branch tracks, "" when the
// plan tracks nothing.
func (p *Plan) Tracks() string {
	if p.cls.kind == nameTrackRemote {
		return p.name
	}
	return ""
}

// Path is where the planned worktree is (reused) or goes (created); "" when a
// tracking plan's path cannot be derived (Ensure reports why).
func (p *Plan) Path() string {
	if p.cls.kind == nameTrackRemote {
		path, _ := newWorktreePath(p.dir, p.parent, p.cls.short)
		return path
	}
	return p.cls.path
}

// Owes reports whether Ensure has a worktree to add: every plan but a reuse,
// an existing branch whose destination is an empty directory included. The
// caller announces such a creation before it is made.
func (p *Plan) Owes() bool { return p.cls.kind != nameReuseWorktree }

// Ensure returns the worktree path for the planned name, creating it if
// needed. A reused worktree is returned as is (idempotent), unless its
// directory stopped being this worktree since the plan was read.
//
// The classification is not repeated, but a creation re-checks the two things
// that could have moved since the plan was read: the base (a changed start phrase is
// an error naming both phrases, never a branch made from a base other than
// the one the plan read) and the name itself (git refuses `worktree add -b`
// for a branch another wt made meanwhile, so a planned creation is never
// silently turned into a reuse of someone else's branch).
func (p *Plan) Ensure() (string, error) {
	switch p.cls.kind {
	case nameReuseWorktree:
		if err := CheckSameRepository(p.dir, p.cls.path); err != nil {
			return "", err
		}
	case nameTrackRemote:
		return addTrackingWorktree(p.dir, p.parent, p.name, p.cls.short)
	case nameExistingBranch:
		if err := p.checkStillFree(); err != nil {
			return "", err
		}
		if _, err := runGit(p.dir, "worktree", "add", p.cls.path, p.name); err != nil {
			return "", gitError("git worktree add", err)
		}
	case nameCreate:
		now, err := startPhrase(p.dir)
		if err != nil {
			return "", err
		}
		if now != p.start {
			return "", fmt.Errorf("the repository changed since the plan was read: %q was to be created %s, it would now start %s; run the command again", p.name, p.start, now)
		}
		if err := p.checkStillFree(); err != nil {
			return "", err
		}
		if _, err := runGit(p.dir, "worktree", "add", "-b", p.name, p.cls.path); err != nil {
			return "", gitError("git worktree add -b", err)
		}
	}
	return p.cls.path, nil
}

// checkStillFree re-checks a planned creation's path: the plan can be minutes
// old by the commit point. A worktree registered there since (another wt
// session took the name) is named as such, never as debris to move away.
func (p *Plan) checkStillFree() error {
	entries, err := listWorktrees(p.dir, p.dir)
	if err != nil {
		return err
	}
	if b, registered := branchAtPath(entries, p.cls.path); registered {
		holder := "a detached worktree"
		if b != "" {
			holder = fmt.Sprintf("a worktree of branch %q", b)
		}
		return fmt.Errorf("worktree path %s was taken since the plan was read (it is now %s); run the command again", p.cls.path, holder)
	}
	return checkUnoccupied(p.cls.path)
}

// startPhrase says how a branch created now would start.
func startPhrase(dir string) (string, error) {
	// An unborn HEAD (a fresh `git init`) is not a base: git prints "No
	// possible source branch, inferring --orphan" and the branch shares no
	// history, so say that rather than name the unborn branch it would not
	// use.
	if _, err := runGit(dir, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return "as an empty orphan branch with no shared history (this repository has no commits yet)", nil
	}
	if b := CurrentBranchAt(dir); b != "" {
		return "from " + b, nil
	}
	out, err := runGit(dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return "from detached HEAD " + strings.TrimSpace(string(out)), nil
}

// EnsureForName returns the worktree path for branch name, creating it if needed.
// dir is the repo root. If the branch is already checked out somewhere, that
// path is returned (idempotent). Callers that announce a creation use Resolve
// and Plan.Ensure so the announcement and the creation share one
// classification.
func EnsureForName(dir, name string) (string, error) {
	p, err := Resolve(dir, name)
	if err != nil {
		return "", err
	}
	return p.Ensure()
}

// maxDirNameBytes is the filesystem's per-entry name limit (NAME_MAX on macOS
// and Linux). Git's .git/worktrees/<basename> entry shares it.
const maxDirNameBytes = 255

// worktreeDirName derives a worktree directory name from a full branch name.
// Every path-hostile character — path separators on any platform, colon, and
// ASCII control characters — becomes "-", so feature/x and bug/x land in
// distinct directories (.worktrees/feature-x, .worktrees/bug-x) instead of
// racing for the last path component. Everything else is kept (invalid
// UTF-8 bytes re-encode as U+FFFD). A derived "." or ".." is an error:
// filepath.Join cleans ".." up to the repo root and "." to the .worktrees
// container — the wrong path either way. A derived name over maxDirNameBytes
// is an error too: git nests a ref's components as directories, so a long
// branch can be valid while its flattened name, one directory entry, is not.
func worktreeDirName(name string) (string, error) {
	dirName := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '-'
		}
		if r < 0x20 || r == 0x7f {
			return '-'
		}
		return r
	}, name)
	if dirName == "." || dirName == ".." {
		return "", fmt.Errorf("worktree name must not be %q", dirName)
	}
	if len(dirName) > maxDirNameBytes {
		return "", fmt.Errorf("branch name %q is too long for a worktree directory (%d bytes after flattening, limit %d): shorten the branch name",
			name, len(dirName), maxDirNameBytes)
	}
	return dirName, nil
}

// worktreePath is where branch name's linked worktree lives: the derived
// directory name under <parent>/.worktrees, parent being worktreesParent's
// answer. Every creation path goes through it.
func worktreePath(parent, name string) (string, error) {
	dirName, err := worktreeDirName(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, ".worktrees", dirName), nil
}

// worktreesParent is the directory whose .worktrees holds a worktree created
// from the checkout (or git directory) at dir, so that one created from a
// linked worktree is never nested inside it (#31):
//   - the checkout git names for the common git directory (a submodule);
//   - the directory beside a bare repository, never inside it;
//   - dir itself when it owns the common git directory (a primary checkout),
//     keeping the caller's spelling;
//   - the parent of a common directory named .git (the primary checkout);
//   - else dir: a --separate-git-dir repository does not record its primary
//     checkout, so its linked worktrees keep nesting. One whose separate
//     directory is itself named .git takes the rule above instead, and gets
//     the directory holding that .git.
//
// It changes only where a worktree goes: git still runs in dir, so a new
// branch starts from dir's HEAD.
func worktreesParent(dir string) (string, error) {
	// One question per call: a path may hold a newline, so two answers in one
	// output cannot be told apart.
	ask := func(flag string) (string, error) {
		out, err := runGit(dir, "rev-parse", "--path-format=absolute", flag)
		if err != nil {
			return "", gitError("git rev-parse "+flag, err)
		}
		p := strings.TrimSuffix(string(out), "\n")
		if !filepath.IsAbs(p) {
			return "", fmt.Errorf("git rev-parse %s: %q is not an absolute path", flag, p)
		}
		return p, nil
	}
	gitDir, err := ask("--git-dir")
	if err != nil {
		return "", err
	}
	common, err := ask("--git-common-dir")
	if err != nil {
		return "", err
	}
	// With the caller's GIT_DIR exported (a git `!` alias), --show-toplevel in
	// common names the git directory itself, so ask with no override, and
	// never take an answer inside the git directory.
	if top, err := runGitDiscover(common, "rev-parse", "--path-format=absolute", "--show-toplevel"); err == nil {
		t := strings.TrimSuffix(string(top), "\n")
		if filepath.IsAbs(t) && !insideDir(t, common) {
			if SameCheckout(dir, t) {
				return dir, nil
			}
			return t, nil
		}
	}
	// --git-dir names the repository outright, so safe.bareRepository does not
	// refuse it. A repository with no core.bare set is not bare.
	if bare, err := runGitDiscover(dir, "--git-dir="+common, "config", "--bool", "--get", "core.bare"); err == nil && strings.TrimSpace(string(bare)) == "true" {
		return filepath.Dir(common), nil
	}
	if gitDir == common {
		return dir, nil
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), nil
	}
	return dir, nil
}

// repositoryEnv are the variables that override which repository, working
// tree or index git uses, whatever directory it runs in.
var repositoryEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE"}

// runGitDiscover is runGit with repositoryEnv removed, for a question about
// what is at dir rather than about the caller's repository.
func runGitDiscover(dir string, args ...string) ([]byte, error) {
	return runGitDiscoverContext(context.Background(), dir, args...)
}

// runGitDiscoverContext is runGitDiscover bounded by ctx.
func runGitDiscoverContext(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(repositoryEnv, k)
	})
	// These calls only read, and internal/cleanup's classifier makes some.
	cmd.Env = append(env, "GIT_OPTIONAL_LOCKS=0")
	return cmd.Output()
}

// insideDir reports whether path is dir or below it, symlinks resolved.
func insideDir(path, dir string) bool {
	rel, err := filepath.Rel(ResolvePath(dir), ResolvePath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CheckSameRepository refuses a registered worktree path whose directory is
// no longer this worktree: a registration outlives its directory, and
// repositories that share a .worktrees (bare ones side by side) can recreate
// it. A missing path, and a repository at dir that git cannot read, are not
// judged here.
func CheckSameRepository(dir, path string) error {
	common, err := CommonDirAt(dir)
	if err != nil {
		return nil
	}
	return CheckRegisteredPath(context.Background(), common, path)
}

// CheckRegisteredPath is CheckSameRepository for a caller that has already read
// the repository's common git directory, with its git calls bounded by ctx. A
// path that exists is accepted only when git there answers for that very
// directory and for common: an emptied or broken one makes git fail, or answer
// for an enclosing checkout.
func CheckRegisteredPath(ctx context.Context, common, path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	resolved := ResolvePath(path)
	// The main entry of a submodule or --separate-git-dir repository is listed
	// as the git directory itself, and the directory whose .git is common is
	// the main checkout.
	if SameCheckout(resolved, ResolvePath(common)) || SameCheckout(filepath.Join(resolved, ".git"), common) {
		return nil
	}
	ask := func(flag string) (string, error) {
		out, err := runGitDiscoverContext(ctx, path, "rev-parse", "--path-format=absolute", flag)
		if ctx.Err() != nil {
			return "", fmt.Errorf("cannot read worktree path %s: %w", path, ctx.Err())
		}
		if err != nil {
			return "", notThisWorktree(path, gitError("git there", err).Error())
		}
		return strings.TrimSuffix(string(out), "\n"), nil
	}
	top, err := ask("--show-toplevel")
	if err != nil {
		return err
	}
	if !SameCheckout(ResolvePath(top), resolved) {
		return notThisWorktree(path, "git there answers for "+top)
	}
	got, err := ask("--git-common-dir")
	if err != nil {
		return err
	}
	if SameCheckout(ResolvePath(got), ResolvePath(common)) {
		return nil
	}
	return fmt.Errorf("worktree path %s is registered here but belongs to another repository (%s); if this repository is a copy or was moved, run git worktree repair <path> on its own copy of the worktree; otherwise %s", path, got, moveAway)
}

// moveAway is the way out for a registered path that is to stay another's.
const moveAway = "move that directory away (git worktree move if it is a linked worktree), then git worktree prune"

// notThisWorktree is the refusal for a registered path that git does not read
// as a worktree of its own.
func notThisWorktree(path, why string) error {
	return fmt.Errorf("worktree path %s is registered here but is not a worktree (%s); if its .git link was lost or the repository was copied or moved, run git worktree repair %s; otherwise %s", path, why, path, moveAway)
}

// ErrNotWritable marks a refusal for a destination git could not create,
// whatever name it was given.
var ErrNotWritable = errors.New("is not a writable directory")

// containerError is checkContainer's refusal. It counts as ErrNotWritable:
// another name would fail the same way.
type containerError struct{ dir string }

func (e containerError) Error() string {
	return e.dir + " exists and is not a directory; move it away"
}

func (containerError) Is(target error) bool { return target == ErrNotWritable }

// checkContainer refuses a .worktrees (path's parent) that is there but is no
// directory: a file, or a dangling symlink.
func checkContainer(path string) error {
	parent := filepath.Dir(path)
	if _, err := os.Lstat(parent); err == nil {
		if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
			return containerError{parent}
		}
	}
	return nil
}

// checkWritable refuses a destination whose nearest existing ancestor (the
// destination itself when it is there) is not a writable directory. git would
// make the branch first and only then fail to make the directory.
func checkWritable(path string) error {
	for p := path; ; p = filepath.Dir(p) {
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) && filepath.Dir(p) != p {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot create a worktree at %s: %w", path, err)
		}
		// 0x2|0x1 is W_OK|X_OK, which syscall does not name.
		if !fi.IsDir() || syscall.Access(p, 0x2|0x1) != nil {
			return fmt.Errorf("%s %w, so no worktree can be created at %s; make it writable and run the command again", p, ErrNotWritable, path)
		}
		return nil
	}
}

// checkUnoccupied refuses a destination that is already something else: a
// file, or a directory with anything in it. The caller has already ruled out a
// registered worktree. It runs before git, because `git worktree add -b`
// creates the branch before it refuses the path. An absent path, an empty
// directory or a symlink to one passes, as git accepts all three, if it can be
// written (checkWritable). A .worktrees that is no directory is refused for the
// same reason (checkContainer).
func checkUnoccupied(path string) error {
	if err := checkContainer(path); err != nil {
		return err
	}
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return checkWritable(path)
	}
	if err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		ents, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		if len(ents) == 0 {
			return checkWritable(path)
		}
	}
	return fmt.Errorf("worktree path %s already exists and is not a worktree of this repository; move it away or choose another name", path)
}

// pathCollision errors when path is a registered worktree of a DIFFERENT
// branch than name — the one "already in use" message for -W and the picker.
// Flattening makes it easy to hit (feature/x and feature-x share
// .worktrees/feature-x), and git's own "already exists" never names the
// branch holding the path. A detached worktree or the same branch is not a
// collision here; the caller decides what reusing it means.
func pathCollision(entries []Entry, path, name string) error {
	if branch, ok := branchAtPath(entries, path); ok && branch != "" && branch != name {
		return fmt.Errorf("worktree path %s is already in use by branch %q", path, branch)
	}
	return nil
}

// newWorktreePath is worktreePath for a tracking creation, which makes a
// worktree without the -W reuse loop: it also lists the registered worktrees
// and refuses a path another branch or a detached worktree holds.
func newWorktreePath(dir, parent, name string) (string, error) {
	path, err := worktreePath(parent, name)
	if err != nil {
		return "", err
	}
	entries, err := listWorktrees(dir, dir)
	if err != nil {
		return "", err
	}
	if err := pathCollision(entries, path, name); err != nil {
		return "", err
	}
	b, registered := branchAtPath(entries, path)
	if !registered {
		if err := checkUnoccupied(path); err != nil {
			return "", err
		}
	} else if b == "" {
		return "", fmt.Errorf("worktree path %s is already in use by a detached worktree", path)
	}
	return path, nil
}

// refExists reports whether the fully-qualified ref (e.g. refs/heads/main)
// exists in dir.
func refExists(dir, ref string) bool {
	_, err := runGit(dir, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

// branchAtPath returns the branch checked out at path among the already-listed
// worktree entries, if path is a registered worktree. The bool is true when
// path is registered (even when detached, in which case branch is ""). Paths
// are compared through symlinks so the lookup matches git's resolved porcelain
// output (macOS /var → /private/var); the old byte-compare failed on symlinked
// repos. Reusing the entries from listWorktrees avoids a second
// `git worktree list` subprocess on the EnsureForName path.
func branchAtPath(entries []Entry, path string) (string, bool) {
	// ResolvePath also resolves a path that is gone, through its parent: a
	// symlinked .worktrees must still match its missing registered child.
	path = ResolvePath(path)
	// The same-file test catches what a string compare cannot: on a
	// case-insensitive volume .worktrees/Feature-x and .worktrees/feature-x are
	// one directory, but EvalSymlinks keeps the case it was given. The
	// filesystem, not a case-folding guess, decides, so a case-sensitive volume
	// keeps its two directories distinct. It needs the path to exist.
	info, _ := os.Stat(path)
	for _, e := range entries {
		ep := ResolvePath(e.Path)
		same := ep == path
		if !same && info != nil {
			if ei, err := os.Stat(ep); err == nil {
				same = os.SameFile(info, ei)
			}
		}
		if same {
			if e.Branch == "(detached)" {
				return "", true
			}
			return e.Branch, true
		}
	}
	return "", false
}

// addTrackingWorktree creates (or reuses) a worktree on a new local branch
// short that tracks the remote-tracking ref remoteRef.
func addTrackingWorktree(dir, parent, remoteRef, short string) (string, error) {
	path, err := newWorktreePath(dir, parent, short)
	if err != nil {
		return "", err
	}
	if reusedWorktree(dir, path, short) {
		return path, nil
	}
	if refExists(dir, "refs/heads/"+short) {
		return "", localBranchExistsError(short, remoteRef)
	}
	if _, err := runGit(dir, "worktree", "add", "-b", short, path, remoteRef); err != nil {
		return "", gitError(fmt.Sprintf("git worktree add -b %s %s", short, remoteRef), err)
	}
	return path, nil
}

// reusedWorktree reports whether a worktree is already registered at path
// holding exactly branch — a second Ensure for the same name reuses it,
// idempotent. A worktree at path on another branch is a pathCollision the
// caller checks first; a branch checked out at a different path is not a
// reuse here and reaches git, whose own error stays.
func reusedWorktree(dir, path, branch string) bool {
	entries, err := listWorktrees(dir, dir)
	if err != nil {
		return false
	}
	b, registered := branchAtPath(entries, path)
	return registered && b == branch && CheckSameRepository(dir, path) == nil
}

// gitError surfaces a failed git command's own message: what the user sees is
// what git printed (its captured stderr), never a friendlier replacement for
// it. With no stderr the plain error is used.
func gitError(op string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if msg := strings.TrimSpace(string(ee.Stderr)); msg != "" {
			return fmt.Errorf("%s: %s", op, msg)
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

// remoteRefParts splits name into (remote, branch) when it is a real
// remote-tracking ref: refs/remotes/<name> exists, no local branch of that
// exact name exists, and the prefix is a configured remote (longest wins, so
// remotes with slashes work). A local branch such as feature/main is never
// treated as remote.
func remoteRefParts(dir, name string) (remote, short string, ok bool) {
	if refExists(dir, "refs/heads/"+name) || !refExists(dir, "refs/remotes/"+name) {
		return "", "", false
	}
	out, err := runGit(dir, "remote")
	if err != nil {
		return "", "", false
	}
	for _, r := range strings.Fields(string(out)) {
		if strings.HasPrefix(name, r+"/") && len(r) > len(remote) {
			remote = r
		}
	}
	if remote == "" {
		return "", "", false
	}
	return remote, name[len(remote)+1:], true
}
