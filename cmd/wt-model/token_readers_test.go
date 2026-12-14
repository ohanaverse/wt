package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// readersRig is a named rig with a valid host token file in its token
// directory, the state in which `token status` lists the readers of default.
func readersRig(t *testing.T) (*serviceFakes, *host, string) {
	t.Helper()
	f, h, dir := namedRig(t, "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "host"), []byte("host-token-value-for-the-readers-tests-0001\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f, h, dir
}

// writeModelServerConfig writes config.toml (the isolated config home) with
// the given [model-server] token_file and removes it afterwards.
func writeModelServerConfig(t *testing.T, tokenFile string) {
	t.Helper()
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := config.Path()
	body := "[model-server]\nmode = \"local\"\ntoken_file = \"" + tokenFile + "\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })
}

func readerKinds(rs []defaultReader) []string {
	var k []string
	for _, r := range rs {
		k = append(k, r.Kind)
	}
	return k
}

func hasReader(rs []defaultReader, kind string) (defaultReader, bool) {
	for _, r := range rs {
		if r.Kind == kind {
			return r, true
		}
	}
	return defaultReader{}, false
}

// TestReadersFindConfigTokenFile pins that a token_file naming the default
// file, written with ~ or as a relative path, is a config reader, and one
// naming another file is not. It matters because a host session on that path
// breaks the moment default is demoted.
func TestReadersFindConfigTokenFile(t *testing.T) {
	f, h, _ := readersRig(t)
	t.Setenv("HOME", f.home)
	for name, path := range map[string]string{
		"tilde":    "~/.config/wt-model/server.token",
		"absolute": f.tokenFile,
		"relative": "",
	} {
		t.Run(name, func(t *testing.T) {
			p := path
			if name == "relative" {
				t.Chdir(f.home)
				p = filepath.Join(".config", "wt-model", "..", "wt-model", "server.token")
			}
			writeModelServerConfig(t, p)
			rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
			r, ok := hasReader(rs, "config")
			if !ok || !r.Blocking() {
				t.Fatalf("readers = %v, want a blocking config reader", readerKinds(rs))
			}
		})
	}
	t.Run("other", func(t *testing.T) {
		writeModelServerConfig(t, filepath.Join(f.home, "other.token"))
		if _, ok := hasReader(h.defaultReaders(t.Context(), f.store, f.tokenFile), "config"); ok {
			t.Error("a token_file naming another file was reported")
		}
	})
}

// TestReadersFindEnv pins WT_MODEL_TOKEN_FILE naming the default file and a
// WT_MODEL_TOKEN equal to its value, the literal reported by variable name
// only. It matters because those settings override the config and a leaked
// value in the output would defeat the point of the host token.
func TestReadersFindEnv(t *testing.T) {
	f, h, _ := readersRig(t)
	f.env["WT_MODEL_TOKEN_FILE"] = f.tokenFile
	f.env["WT_MODEL_TOKEN"] = serviceSentinel
	rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
	if r, ok := hasReader(rs, "env-file"); !ok || r.Where != "WT_MODEL_TOKEN_FILE" || !r.Blocking() {
		t.Errorf("readers = %v, want env-file", readerKinds(rs))
	}
	r, ok := hasReader(rs, "env-literal")
	if !ok || r.Where != "WT_MODEL_TOKEN" || !r.Blocking() {
		t.Fatalf("readers = %v, want env-literal", readerKinds(rs))
	}
	stdout, stderr, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout+stderr, serviceSentinel) {
		t.Error("token status printed a token value")
	}
	f.env["WT_MODEL_TOKEN"] = "something-else"
	if _, ok := hasReader(h.defaultReaders(t.Context(), f.store, f.tokenFile), "env-literal"); ok {
		t.Error("a different WT_MODEL_TOKEN was reported")
	}
}

// TestReadersFindClientFile pins that a client file holding the default value
// (found by the stale-copy scan, never a transcript) is an askable reader.
// It matters because pi's models.json keeps working only until demotion.
func TestReadersFindClientFile(t *testing.T) {
	f, h, _ := readersRig(t)
	pi := filepath.Join(f.home, ".pi", "agent", "models.json")
	f.scan.files[pi] = []byte(`{"apiKey":"` + serviceSentinel + `"}`)
	rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
	r, ok := hasReader(rs, "client-file")
	if !ok || r.Where != pi || r.Blocking() {
		t.Fatalf("readers = %+v, want an askable client-file %s", rs, pi)
	}
	if f.scan.askedUnder(filepath.Join(f.home, ".claude", "projects")) {
		t.Error("the readers scan read transcripts")
	}
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil || !strings.Contains(stdout, "readers of default") || !strings.Contains(stdout, pi) || strings.Contains(stdout, serviceSentinel) {
		t.Errorf("stdout = %q err %v, want the block naming %s and no value", stdout, err, pi)
	}
}

// TestReadersFindLiveDefaultSessions pins that sessions registered under
// default (the catalog's session_tokens) are an askable reader with a count.
// It matters because demotion cuts them off on their next request.
func TestReadersFindLiveDefaultSessions(t *testing.T) {
	f, h, _ := readersRig(t)
	f.sessions = map[string]int{"m": 2}
	f.sessionTokens = map[string]int{"default": 2}
	rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
	r, ok := hasReader(rs, "live-session")
	if !ok || r.Blocking() || !strings.Contains(r.Where, "2 live session") {
		t.Fatalf("readers = %+v, want a live-session count of 2", rs)
	}
	f.sessionTokens = map[string]int{"other": 2}
	if _, ok := hasReader(h.defaultReaders(t.Context(), f.store, f.tokenFile), "live-session"); ok {
		t.Error("sessions under another name were reported")
	}
}

// TestReadersAbsentWithoutHost pins that without a valid host token there are
// no readers and token status prints exactly what it printed before. It
// matters because the section means nothing until there is a token to move to.
func TestReadersAbsentWithoutHost(t *testing.T) {
	f, h, dir := readersRig(t)
	f.env["WT_MODEL_TOKEN_FILE"] = f.tokenFile
	with, _, err := f.exec(t, h, "token", "status")
	if err != nil || !strings.Contains(with, "readers of default") {
		t.Fatalf("with host: %q %v", with, err)
	}
	if err := os.Remove(filepath.Join(dir, "host")); err != nil {
		t.Fatal(err)
	}
	if rs := h.defaultReaders(t.Context(), f.store, f.tokenFile); len(rs) != 0 {
		t.Errorf("readers without host = %+v, want none", rs)
	}
	without, _, err := f.exec(t, h, "token", "status")
	if err != nil || strings.Contains(without, "readers of default") {
		t.Errorf("without host: %q %v", without, err)
	}
}

// TestReadersSayLiveSessionsUnknown pins that when the server's sessions
// cannot be counted by token (the ask failed, the server refused the record's
// token, or it did not report session_tokens) the readers list an askable
// live-session row saying the count is unknown, and demote-default asks
// before going on: exit 3 with no terminal and nothing written, --yes goes
// on. It matters because a host Claude session launched before the repoint
// holds default's value in its headers and is cut off with no warning.
func TestReadersSayLiveSessionsUnknown(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *serviceFakes)
		want  string
	}{
		{"unread", func(f *serviceFakes) { f.sessionsErr = errors.New("connection reset by peer") }, "connection reset by peer"},
		{"refused", func(f *serviceFakes) { f.sessionsErr = &modelping.UnauthorizedError{} }, "refused"},
		{"tokens not reported", func(f *serviceFakes) { f.sessions = map[string]int{"m": 1}; f.sessionTokens = nil }, "did not report"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h, dir := demoteRig(t)
			c.setup(f)
			rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
			r, ok := hasReader(rs, "live-session")
			if !ok || r.Blocking() || !strings.Contains(r.Where, "live sessions: unknown") || !strings.Contains(r.Where, c.want) {
				t.Fatalf("readers = %+v, want an askable live-session row saying unknown (%s)", rs, c.want)
			}
			before := indexBytes(t, dir)
			f.answerErr = cli.ErrNoTerminal
			stdout, stderr, err := f.exec(t, h, "token", "demote-default")
			if exitCodeOf(err) != cli.ExitApprovalMissing || len(f.questions) != 1 || !strings.Contains(f.questions[0], "unknown") {
				t.Fatalf("no terminal: exit %d err %v questions %q, want 3 after one question naming the unknown count", exitCodeOf(err), err, f.questions)
			}
			if string(indexBytes(t, dir)) != string(before) {
				t.Fatal("a demotion missing its approval changed index.toml")
			}
			noValue(t, f, stdout, stderr, err.Error())
			f.questions, f.answerErr = nil, nil
			if _, _, err := f.exec(t, h, "token", "demote-default", "--yes"); err != nil {
				t.Fatalf("--yes: %v", err)
			}
			if _, present, _ := tokenfile.ReadDefaultGrants(dir); !present {
				t.Error("--yes did not write the [default] table")
			}
		})
	}
}

// TestReadersFindSymlinkAndCopyOfDefault pins that a config token_file or a
// WT_MODEL_TOKEN_FILE naming a symlink to the token file, or a copy of it at
// another path, is a blocking reader (judged by the loaded value, never
// printed), while a file holding another value or one that cannot be read is
// not. It matters because such a path compares unequal to the token file's
// path but presents default's value all the same, and breaks on demotion.
func TestReadersFindSymlinkAndCopyOfDefault(t *testing.T) {
	f, h, _ := readersRig(t)
	link := filepath.Join(f.home, "link.token")
	if err := os.Symlink(f.tokenFile, link); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(f.tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(f.home, "copy.token")
	if err := os.WriteFile(cp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.home, "other.token")
	if err := os.WriteFile(other, []byte("another-token-value-for-the-readers-tests-02\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(f.home, "loose.token")
	if err := os.WriteFile(loose, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, path string
		reader     bool
	}{
		{"symlink", link, true},
		{"copy", cp, true},
		{"other value", other, false},
		{"unreadable", loose, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeModelServerConfig(t, c.path)
			delete(f.env, "WT_MODEL_TOKEN_FILE")
			r, ok := hasReader(h.defaultReaders(t.Context(), f.store, f.tokenFile), "config")
			if ok != c.reader || (ok && !r.Blocking()) {
				t.Errorf("config: reader %v, want %v (blocking)", ok, c.reader)
			}
			writeModelServerConfig(t, filepath.Join(f.home, "nothing.token"))
			f.env["WT_MODEL_TOKEN_FILE"] = c.path
			rs := h.defaultReaders(t.Context(), f.store, f.tokenFile)
			r, ok = hasReader(rs, "env-file")
			if ok != c.reader || (ok && !r.Blocking()) {
				t.Errorf("env-file: reader %v, want %v (blocking)", ok, c.reader)
			}
			for _, r := range rs {
				if strings.Contains(r.Where, serviceSentinel) {
					t.Fatal("a reader holds a token value")
				}
			}
		})
	}
}
