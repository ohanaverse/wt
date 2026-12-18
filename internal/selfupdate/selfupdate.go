// Package selfupdate updates wt and wt-model on a machine that has the repo
// checkout the binaries were built from. The update is `make -C <root>
// install-all`; the check is the checkout's own `scripts/update/wt --check`. The
// package runs no git, rebuilds nothing itself and holds no package state:
// every side effect goes through an Env of per-call funcs, so a test (and a
// later install path for a machine with no checkout) swaps them one by one.
package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/wt/internal/cli"
)

// ErrApprovalMissing is returned (exit 3) when the update needs an answer and
// there is no terminal and no --yes: nothing was run.
var ErrApprovalMissing = errors.New("approval missing: there is no terminal to ask")

// ErrDeclined is returned (exit 3) when the person answered no: nothing was run.
var ErrDeclined = errors.New("approval missing: declined")

// ErrNoCheckout is returned (exit 1) when the install has no checkout to
// update from.
var ErrNoCheckout = errors.New("this install has no checkout to update from")

// Env is every effect an update has, as per-call funcs.
type Env struct {
	// Run runs one command in dir and returns its stdout (with stderr
	// folded in) and exit code; err is set only when the command could not
	// start. A real Run also streams the output as it arrives.
	Run func(ctx context.Context, dir, name string, args ...string) (stdout string, exit int, err error)
	// Stat reports whether path is an existing regular file.
	Stat func(path string) bool
	// Executable reports whether path is an executable regular file; nil
	// means Stat alone decides.
	Executable func(path string) bool
	// Confirm asks one yes/no question on the controlling terminal; an
	// error wrapping ErrApprovalMissing means there is none.
	Confirm func(question string) (bool, error)
	// Interactive reports whether a person can be asked.
	Interactive bool
	// Yes skips the question (--yes).
	Yes bool
	// Out is where the report goes.
	Out io.Writer
	// Fetch returns the body at url (http, https or file); nil means the
	// real one. Used only by RunClient.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	// WriteTemp writes data to a private (0600) temp file and returns its
	// path and a remove func; nil means the real one. Used only by RunClient.
	WriteTemp func(data []byte) (path string, remove func(), err error)
	// ExecDir is the directory of the running executable, symlinks resolved
	// ("" when it cannot be told); nil means the real one. Used only by
	// RunClient, to update in place.
	ExecDir func() string
	// Getenv reads an environment variable; nil means os.Getenv.
	Getenv func(key string) string
	// Commit is the commit this build was stamped with ("" when unknown);
	// nil means buildinfo.Current().Commit. Used only by RunClient.
	Commit func() string
}

func (e Env) isExec(path string) bool {
	if e.Executable != nil {
		return e.Executable(path)
	}
	return e.Stat != nil && e.Stat(path)
}

// CheckoutScript returns <root>/scripts/update/wt and true when root names a
// checkout this package can update from: the script exists and is
// executable and <root>/Makefile exists. An empty or missing root, or a nil
// Stat, is false; it never panics.
func CheckoutScript(root string, env Env) (script string, ok bool) {
	if root == "" || env.Stat == nil {
		return "", false
	}
	script = filepath.Join(root, "scripts", "update", "wt")
	if !env.isExec(script) || !env.Stat(filepath.Join(root, "Makefile")) {
		return "", false
	}
	return script, true
}

// RunCheckout updates (or, with check, only checks) from the checkout at
// root. Exit codes: 0 done or up to date, 1 could not start (no checkout, a
// command that would not start), 2 the update or check failed, 3 approval
// missing, declined, or a manual step the script reports. err says why for
// every nonzero code.
func RunCheckout(ctx context.Context, root string, check bool, env Env) (int, error) {
	out := env.Out
	if out == nil {
		out = io.Discard
	}
	script, ok := CheckoutScript(root, env)
	if !ok {
		return 1, ErrNoCheckout
	}
	if check {
		return runCheck(ctx, root, script, env, out)
	}
	if !env.Yes {
		if !env.Interactive || env.Confirm == nil {
			return 3, ErrApprovalMissing
		}
		q := fmt.Sprintf("Run 'make -C %s install-all'? It rebuilds wt, wt-session and wt-model from the checkout as it stands ('git pull' it first for newer commits), installs them and the *-wt shims over the running ones, and refreshes the wt-repo-cleanup skill for each agent on PATH.", root)
		yes, err := env.Confirm(q)
		if err != nil {
			if errors.Is(err, ErrApprovalMissing) {
				return 3, ErrApprovalMissing
			}
			return 1, err
		}
		if !yes {
			return 3, ErrDeclined
		}
	}
	fmt.Fprintf(out, "Running make -C %s install-all\n", root)
	_, code, err := env.Run(ctx, root, "make", "-C", root, "install-all")
	if err != nil {
		return 1, fmt.Errorf("could not run make: %w", err)
	}
	if code != 0 {
		return 2, fmt.Errorf("make install-all failed (exit %d); the installed binaries may be partly updated, rerun it to finish", code)
	}
	fmt.Fprintln(out, "Updated: wt, wt-session and wt-model are rebuilt from the checkout.")
	return 0, nil
}

// checkNote follows every --check report that exits 0: what the check
// compares and what an update would install.
const checkNote = "This compares the checkout as it stands ('git pull' it first for newer commits); an update runs 'make install-all', which installs wt, wt-session, wt-model and the *-wt shims and the wt-repo-cleanup skill for each agent on PATH."

// runCheck runs the checkout's update script with --check and maps its
// "[update:wt] <status> — <detail>" trailer and exit code (0 ok, 1 failed, 3
// manual step) onto this command's exits. It changes nothing.
func runCheck(ctx context.Context, root, script string, env Env, out io.Writer) (int, error) {
	stdout, code, err := env.Run(ctx, root, script, "--check")
	if err != nil {
		return 1, fmt.Errorf("could not run %s: %w", script, err)
	}
	status, detail := Trailer(stdout)
	switch code {
	case 0:
		switch status {
		case "stale":
			fmt.Fprintf(out, "Update available: %s. Run the update command to install it.\n", detail)
		case "current":
			fmt.Fprintf(out, "Up to date: %s\n", detail)
		default:
			fmt.Fprintf(out, "Checked: %s\n", joinStatus(status, detail))
		}
		fmt.Fprintln(out, checkNote)
		return 0, nil
	case 3:
		return 3, fmt.Errorf("a manual step is needed: %s", joinStatus(status, detail))
	}
	return 2, fmt.Errorf("the check failed (exit %d): %s", code, joinStatus(status, detail))
}

func joinStatus(status, detail string) string {
	switch {
	case status == "" && detail == "":
		return "no status line printed"
	case detail == "":
		return status
	}
	return status + ", " + detail
}

// Trailer finds the last "[update:<tool>] <status> — <detail>" line in
// output and returns its status and detail; both are empty with no such line.
func Trailer(output string) (status, detail string) {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(l, "[update:") {
			continue
		}
		end := strings.Index(l, "]")
		if end < 0 {
			continue
		}
		rest := strings.TrimSpace(l[end+1:])
		status, detail, _ = strings.Cut(rest, " — ")
		return strings.TrimSpace(status), strings.TrimSpace(detail)
	}
	return "", ""
}

// RealEnv is the Env of a real run: os/exec, os.Stat and the given terminal
// question. Command output goes to out and errOut as it arrives and is also
// returned, so --check can read the trailer.
func RealEnv(out, errOut io.Writer, yes, interactive bool, confirm func(string) (bool, error)) Env {
	return Env{
		Run: func(ctx context.Context, dir, name string, args ...string) (string, int, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = dir
			var buf bytes.Buffer
			cmd.Stdout, cmd.Stderr = &buf, &buf
			if name == "make" || name == "env" {
				// The long build streams; the check script's output is
				// read for its trailer and reported once, mapped.
				cmd.Stdout = io.MultiWriter(out, &buf)
				cmd.Stderr = io.MultiWriter(errOut, &buf)
			}
			err := cmd.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return buf.String(), ee.ExitCode(), nil
			}
			return buf.String(), 0, err
		},
		Stat: func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && fi.Mode().IsRegular()
		},
		Executable: func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
		},
		Confirm: func(q string) (bool, error) {
			yes, err := confirm(q)
			if errors.Is(err, cli.ErrNoTerminal) {
				return false, ErrApprovalMissing
			}
			return yes, err
		},
		Interactive: interactive,
		Yes:         yes,
		Out:         out,
		WriteTemp:   realWriteTemp,
		Getenv:      os.Getenv,
		ExecDir:     realExecDir,
	}
}
