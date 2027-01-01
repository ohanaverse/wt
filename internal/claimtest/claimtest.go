// Package claimtest builds the "another wt session" fixture for tests: a claim
// that reads live under the claim contract's liveness rule
// (docs/contracts/session-claims.md).
package claimtest

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/sessionclaim"
)

// ProcStart returns pid's start time in epoch seconds, what a claim records
// (equal to the real start within 5 s). A fixture "other session" must read
// live under that rule and sessionclaim's process seams are unexported, so a
// claim names a real child's real start time, read from ps's lstart in the
// local zone, never a manufactured timestamp.
func ProcStart(t testing.TB, pid int) int64 {
	t.Helper()
	cmd := exec.Command("ps", "-o", "lstart=", "-p", fmt.Sprint(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C") // English month names for the parse
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ps lstart for %d: %v", pid, err)
	}
	start, err := time.ParseInLocation(time.ANSIC, strings.TrimSpace(string(out)), time.Local)
	if err != nil {
		t.Fatalf("parse lstart %q: %v", out, err)
	}
	return start.Unix()
}

// HolderClaim spawns a short-lived real process and claims path for it under
// commonDir: a fixture "other session" that reads live under the claim
// contract's liveness rule (real pid, real start time). The child and its
// claim are cleaned up.
func HolderClaim(t testing.TB, commonDir, path, branch, agent string) sessionclaim.Claim {
	t.Helper()
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	c := sessionclaim.Claim{PID: child.Process.Pid, Started: ProcStart(t, child.Process.Pid), Path: path, Branch: branch, Agent: agent}
	release, err := sessionclaim.Hold(commonDir, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return c
}
