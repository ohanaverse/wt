package profilehome

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

func home(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := config.ModelHome()
	if err := os.MkdirAll(h, 0o755); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestReadMissingFilesIsEmptyNoProblems pins that absent files are a normal state, not a problem.
func TestReadMissingFilesIsEmptyNoProblems(t *testing.T) {
	home(t)
	d := Read()
	if d.Automatic != "" || d.Slots != "" || len(d.Problems) != 0 {
		t.Fatalf("got %+v", d)
	}
}

// TestReadMalformedTOMLKeepsTextAndReportsProblem pins that a bad file is shown as written, so the editor can repair it.
func TestReadMalformedTOMLKeepsTextAndReportsProblem(t *testing.T) {
	home(t)
	bad := "[[oops\nx = \n"
	if err := os.WriteFile(SlotPath(), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	good := "[a]\nb = 1\n"
	if err := os.WriteFile(AutoPath(), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Read()
	if d.Slots != bad || d.Automatic != good {
		t.Fatalf("text changed: %+v", d)
	}
	if len(d.Problems) != 1 || !strings.Contains(d.Problems[0], "slot-profiles.toml") {
		t.Fatalf("problems = %v", d.Problems)
	}
}

// TestBackupKeepsNewest20 pins the prune: only the written name loses its oldest backups.
func TestBackupKeepsNewest20(t *testing.T) {
	h := home(t)
	src := SlotPath()
	if err := os.WriteFile(src, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		name := "slot-profiles.toml.bak-" + base.Add(time.Duration(i)*time.Second).Format("20060102-150405")
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "profiles.toml.bak-20250101-000000")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bak, err := Backup(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("returned backup %q: %v", bak, err)
	}
	ents, _ := os.ReadDir(dir)
	n := 0
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "slot-profiles.toml.bak-") {
			n++
		}
	}
	if n != 20 {
		t.Fatalf("%d backups remain, want 20", n)
	}
	oldest := "slot-profiles.toml.bak-" + base.Format("20060102-150405")
	if _, err := os.Stat(filepath.Join(dir, oldest)); err == nil {
		t.Fatal("oldest backup survived")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("other name's backup pruned: %v", err)
	}
}

// fillBackupsWithAStuckOldest gives path 20 backups in the home's backups
// directory, the oldest of which cannot be removed (a non-empty directory
// under a backup's name), so the next prune fails.
func fillBackupsWithAStuckOldest(t *testing.T, h, path string) string {
	t.Helper()
	dir := filepath.Join(h, "backups")
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stuck := filepath.Join(dir, filepath.Base(path)+".bak-"+base.Format("20060102-150405"))
	if err := os.MkdirAll(filepath.Join(stuck, "inside"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 20; i++ {
		name := filepath.Base(path) + ".bak-" + base.Add(time.Duration(i)*time.Second).Format("20060102-150405")
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return stuck
}

// TestBackupSucceedsWhenThePruneFails pins that pruning is best effort: a
// backup that was written is returned without an error even when removing
// an old one fails, so the edit it guards goes on. Failing it would refuse
// an edit whose backup is safely on disk, over housekeeping.
func TestBackupSucceedsWhenThePruneFails(t *testing.T) {
	h := home(t)
	src := SlotPath()
	if err := os.WriteFile(src, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stuck := fillBackupsWithAStuckOldest(t, h, src)
	bak, err := Backup(src)
	if err != nil {
		t.Fatalf("Backup = %q, %v; want the backup and no error", bak, err)
	}
	if got, rerr := os.ReadFile(bak); rerr != nil || string(got) != "x = 1\n" {
		t.Errorf("backup %q = %q, %v; want the file's bytes", bak, got, rerr)
	}
	if _, serr := os.Stat(stuck); serr != nil {
		t.Errorf("the stuck backup is gone (%v); the test did not make the prune fail", serr)
	}
}
