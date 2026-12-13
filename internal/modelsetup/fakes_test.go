package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

// fakeEnv implements every seam in memory. It records each call in order in
// calls (as "Seam.Method arg..."; never file contents or secrets), and every
// canned result is a settable field. Later tasks add fields as they need them.
type fakeEnv struct {
	t     *testing.T
	calls []string

	// FS: files and their modes.
	files    map[string][]byte
	modTimes map[string]time.Time // Stat's ModTime by path
	modes    map[string]os.FileMode
	writeErr map[string]error // WriteAtomic of this path fails, writing nothing
	readErr  map[string]error // ReadFile of this path fails (nil map: none)
	// dangling holds paths that are a symlink whose target does not exist:
	// Lstat sees them, Stat and ReadFile report them absent.
	dangling  map[string]bool
	backupErr error
	// links maps a path to the target the symlink there names: Lstat sees a
	// symlink, Stat and ReadFile follow it to files[target], Readlink returns
	// the target. dirs holds paths that are directories; owners the owner uid
	// by path (absent: unknown, which readTokenFile treats as owned).
	links  map[string]string
	dirs   map[string]bool
	owners map[string]int

	// Launchd. label is the agent label the fake's Bootstrap loads and
	// listenerFromJob reads ("" means AgentLabel), for a test that sets
	// Env.Label.
	label              string
	launchdUnavailable bool
	jobs               map[string]LaunchdJob // by label
	launchdErr         error                 // returned by every mutating call
	bootstrapErr       error                 // returned by Bootstrap alone
	bootoutErr         error                 // returned by Bootout alone
	// bootstrapPID, when set, makes Bootstrap load and run the agent job with
	// this pid and Bootout unload it, so a later Observe sees the change.
	bootstrapPID int
	// loadedAfterBootout makes Print report the label still loaded for this
	// many calls after a successful Bootout (launchd's lag on a real machine).
	loadedAfterBootout int
	// lingerLabel limits loadedAfterBootout to one label ("" means every
	// label): a plan that unloads two jobs can then time out on one.
	lingerLabel string
	lingering   map[string]int
	// lingerPID, when set, is the pid Print reports for a lingering label
	// (the old process launchd has not seen exit yet); 0 reports no pid.
	lingerPID int
	// parents is each pid's parent for the fake ParentPID (absent: none).
	parents map[int]int
	// onCall, when set, sees every recorded call as it is made: a test
	// plants a file or changes a state at one exact point of an apply.
	onCall       func(call string)
	kickstartErr map[string]error // by label
	// litellmPID, when set, makes a Bootstrap of the LiteLLM plist load and
	// run the local.litellm.proxy job with this pid.
	litellmPID int
	// jobArgs is the argv Print reports as loaded, by label (absent: nil,
	// which means unknown).
	jobArgs map[string][]string
	// onKickstart and onBootstrap run after a Kickstart or Bootstrap that
	// succeeded has been recorded: a restart test uses them to setRecord a
	// record with a new pid and a later Started (the new server started).
	onKickstart, onBootstrap func(f *fakeEnv)
	// bootstrapFailFirst makes the first N Bootstrap calls fail (bootstrapErr
	// fails every call); bootstrapCalls counts the calls made.
	bootstrapFailFirst int
	bootstrapCalls     int

	// Runtime record, sessions, pid liveness and the signal shield.
	// Env().Record is a real file store in a temp directory (a Store is
	// file-based, not an interface); recordSeen writes record into it.
	record     servestate.Record
	recordSeen bool
	recordPath string
	// sessionsReply is what the Sessions seam answers (copied per call),
	// sessionsErr its error; sessionsCalls counts the calls. pidsAlive is
	// the PidAlive answer by pid (a pid not in the map is alive).
	sessionsReply map[string]int
	// sessionTokensReply is what the SessionTokens seam answers (nil: the
	// server does not report names), sessionTokensErr its error.
	sessionTokensReply map[string]int
	sessionTokensErr   error
	sessionsErr        error
	sessionsCalls      int
	pidsAlive          map[int]bool
	// shieldCalls and releaseCalls count the shield taken and lifted.
	shieldCalls, releaseCalls int

	// ConfigStore.
	configFile config.ModelServerFile
	// localTLS, when set, is what LocalTLS answers; nil reads the scratch
	// wt-model home through modelmode.ReadLocalTLS (TestMain isolates it),
	// so a test that writes a [gateway] table there sees it. Not recorded:
	// it is a read of the host's TLS settings, never a change.
	localTLS  *modelmode.LocalTLS
	pair      config.ProxyPair
	pairErr   error
	updateErr error

	// Net.
	ping        modelapi.Ping
	pingErr     error
	pingErrs    []error              // consumed one per Ping before ping/pingErr apply
	pingTokens  []string             // the token of each Ping, in order
	pingEps     []modelping.Endpoint // each Ping's endpoint, token included: a test reads fields, never prints it
	getStatus   int
	getBody     []byte
	getErr      error
	getReplies  map[string]getReply // by full URL; wins over getStatus/getBody
	listenerPID int
	listeners   map[int]int // pid listening by port; wins over the rest
	listenerOK  bool
	listenerErr error
	// listenerFromJob makes ListenerPID report the agent job's pid while it
	// runs (and nothing otherwise) instead of listenerPID/listenerOK.
	listenerFromJob bool
	processStart    time.Time
	processErr      error

	// Host.
	env      map[string]string
	home     string
	exe      string
	paths    map[string]string // LookPath results by name
	now      time.Time
	rand     byte // RandRead fills with this, incrementing
	goos     string
	uid      int
	sleepErr error

	// LiteLLMFiles.
	plistPath  string
	configPath string
	plistInfo  litellm.ProxyPlistInfo
	plistErr   error
	plistVars  map[string]string
	litellmBin string // what LiteLLMFiles.Binary finds; "" is none

	routes    []string
	routesErr error

	// scanFiles is what the Scan seam holds by path (see putScan).
	scanFiles map[string]scanFile
}

// scanFile is one file of the fake Scan seam: its content (the first bytes
// only, for ScanSkipped) and the status ReadCapped answers. tail, when set,
// is what ReadTail answers, so a test can script the two ends of an oversize
// file without allocating 4 MiB.
type scanFile struct {
	data []byte
	tail []byte
	st   ScanStatus
	mod  time.Time // what List answers as its modification time
}

// putScan places a file in the fake Scan seam.
func (f *fakeEnv) putScan(path, content string, st ScanStatus) {
	if f.scanFiles == nil {
		f.scanFiles = map[string]scanFile{}
	}
	f.scanFiles[path] = scanFile{data: []byte(content), st: st}
}

// putScanAt places a file in the fake Scan seam with a modification time,
// for the tests of the scan's newest-first order.
func (f *fakeEnv) putScanAt(path, content string, mod time.Time) {
	f.putScan(path, content, ScanRead)
	sf := f.scanFiles[path]
	sf.mod = mod
	f.scanFiles[path] = sf
}

// fakeScan is the in-memory ScanFS. It records "Scan.ReadCapped path" and
// "Scan.List root", never data.
type fakeScan struct{ f *fakeEnv }

func (x fakeScan) ReadCapped(p string, _ int64) ([]byte, ScanStatus, error) {
	x.f.rec("Scan.ReadCapped %s", p)
	sf, ok := x.f.scanFiles[p]
	if !ok {
		return nil, ScanAbsent, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), sf.data...), sf.st, nil
}

// DirNames names the fake's files directly in dir (ScanDirNamer). It
// records "Scan.DirNames dir", never data.
func (x fakeScan) DirNames(dir string) ([]string, error) {
	x.f.rec("Scan.DirNames %s", dir)
	var names []string
	for p := range x.f.scanFiles {
		if filepath.Dir(p) == dir {
			names = append(names, filepath.Base(p))
		}
	}
	sort.Strings(names)
	return names, nil
}

// putScanEnds places an oversize file whose head and tail the fake answers
// separately, so a token at the end of a long transcript can be tested.
func (f *fakeEnv) putScanEnds(path, head, tail string) {
	if f.scanFiles == nil {
		f.scanFiles = map[string]scanFile{}
	}
	f.scanFiles[path] = scanFile{data: []byte(head), tail: []byte(tail), st: ScanSkipped}
}

// ReadTail answers the file's scripted tail, else its last max bytes. It
// records "Scan.ReadTail path", never data.
func (x fakeScan) ReadTail(p string, max int64) ([]byte, error) {
	x.f.rec("Scan.ReadTail %s", p)
	sf, ok := x.f.scanFiles[p]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	if sf.tail != nil {
		return append([]byte(nil), sf.tail...), nil
	}
	data := sf.data
	if int64(len(data)) > max {
		data = data[int64(len(data))-max:]
	}
	return append([]byte(nil), data...), nil
}

// List lists the files under root in path order, each with the time
// putScanAt gave it (zero otherwise), and stops at a cancelled or expired ctx
// (checked per file listed, as the real listing checks per entry) with the
// files listed so far. As the real listing does, it skips a file under a
// directory done names, and adds to done (when not nil) each directory, root
// included, once every file under it has been listed or skipped that way.
func (x fakeScan) List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
	x.f.rec("Scan.List %s", root)
	var paths []string
	for p := range x.f.scanFiles {
		if strings.HasPrefix(p, root+"/") {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	// dirs is p's directories, its own first, up to root.
	dirs := func(p string) []string {
		var l []string
		for d := filepath.Dir(p); ; d = filepath.Dir(d) {
			l = append(l, d)
			if len(d) <= len(root) {
				return l
			}
		}
	}
	covered := map[string]bool{}
	finished := func(d string) bool {
		for _, q := range paths {
			if strings.HasPrefix(q, d+"/") && !covered[q] {
				return false
			}
		}
		return true
	}
	var out []ScanFile
	for _, p := range paths {
		skip := false
		for _, d := range dirs(p) {
			skip = skip || done[d]
		}
		if !skip {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			out = append(out, ScanFile{Path: p, Mod: x.f.scanFiles[p].mod})
		}
		covered[p] = true
		if done != nil {
			for _, d := range dirs(p) {
				if finished(d) {
					done[d] = true
				}
			}
		}
	}
	return out, nil
}

// newFakeEnv returns a darwin host with a fixed clock, launchd available, and
// nothing configured.
func newFakeEnv(t *testing.T) *fakeEnv {
	t.Helper()
	return &fakeEnv{
		t:            t,
		files:        map[string][]byte{},
		dangling:     map[string]bool{},
		links:        map[string]string{},
		dirs:         map[string]bool{},
		owners:       map[string]int{},
		modes:        map[string]os.FileMode{},
		jobs:         map[string]LaunchdJob{},
		lingering:    map[string]int{},
		parents:      map[int]int{},
		writeErr:     map[string]error{},
		kickstartErr: map[string]error{},
		env:          map[string]string{},
		paths:        map[string]string{},
		plistVars:    map[string]string{},
		home:         "/Users/user_name",
		exe:          "/Users/user_name/.local/bin/wt-model",
		now:          time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		goos:         "darwin",
		uid:          501,
		plistPath:    "/Users/user_name/Library/LaunchAgents/local.litellm.proxy.plist",
		configPath:   "/Users/user_name/.config/litellm/config.yaml",
	}
}

// Env returns the Env whose seams are this fake.
func (f *fakeEnv) Env() Env {
	return Env{
		FS: fakeFS{f}, Launchd: fakeLaunchd{f}, Config: fakeConfig{f},
		Net: fakeNet{f}, Host: fakeHost{f}, LiteLLM: fakeLiteLLM{f},
		DesiredRoutes: func(context.Context) ([]string, error) {
			f.rec("DesiredRoutes")
			return f.routes, f.routesErr
		},
		Record: f.recordStore(),
		Scan:   fakeScan{f},
		Sessions: func(context.Context, servestate.Record) (map[string]int, error) {
			f.rec("Sessions")
			f.sessionsCalls++
			if f.sessionsErr != nil {
				return nil, f.sessionsErr
			}
			m := make(map[string]int, len(f.sessionsReply))
			for k, v := range f.sessionsReply {
				m[k] = v
			}
			return m, nil
		},
		SessionTokens: func(context.Context, servestate.Record) (map[string]int, error) {
			f.rec("SessionTokens")
			if f.sessionTokensErr != nil {
				return nil, f.sessionTokensErr
			}
			if f.sessionTokensReply == nil {
				return nil, nil
			}
			m := make(map[string]int, len(f.sessionTokensReply))
			for k, v := range f.sessionTokensReply {
				m[k] = v
			}
			return m, nil
		},
		PidAlive: func(pid int) bool {
			alive, ok := f.pidsAlive[pid]
			return !ok || alive
		},
		Shield: func() func() {
			f.rec("Shield")
			f.shieldCalls++
			return func() {
				f.rec("Shield.release")
				f.releaseCalls++
			}
		},
	}
}

// recordStore is the fake's serve.json store, in a temp directory made on
// first use; the record is written into it when recordSeen.
func (f *fakeEnv) recordStore() servestate.Store {
	if f.recordPath == "" {
		f.recordPath = filepath.Join(f.t.TempDir(), "serve.json")
		if f.recordSeen {
			f.setRecord(f.record)
		}
	}
	return servestate.Store{Path: f.recordPath}
}

// setRecord makes r the runtime record on disk (and the fake's record).
func (f *fakeEnv) setRecord(r servestate.Record) {
	f.t.Helper()
	f.record, f.recordSeen = r, true
	if f.recordPath == "" {
		f.recordPath = filepath.Join(f.t.TempDir(), "serve.json")
	}
	if err := (servestate.Store{Path: f.recordPath}).Write(r); err != nil {
		f.t.Fatalf("write the fake runtime record: %v", err)
	}
}

// clearRecord removes the fake runtime record, as a clean serve shutdown does.
func (f *fakeEnv) clearRecord() {
	f.t.Helper()
	f.record, f.recordSeen = servestate.Record{}, false
	if f.recordPath != "" {
		if err := os.Remove(f.recordPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			f.t.Fatalf("remove the fake runtime record: %v", err)
		}
	}
}

// putFile places a file with its content, mode and modification time (the
// fake clock's now).
func (f *fakeEnv) putFile(path, content string, mode os.FileMode) {
	if f.modTimes == nil {
		f.modTimes = map[string]time.Time{}
	}
	f.files[path], f.modes[path], f.modTimes[path] = []byte(content), mode, f.now
}

// launchctlPrint is a captured fragment of `launchctl print gui/UID/LABEL`
// for the model server's job (tab-indented, as launchctl writes it).
const launchctlPrint = "local.wt-model.serve = {\n" +
	"\tactive count = 1\n" +
	"\tpath = /Users/user_name/Library/LaunchAgents/local.wt-model.serve.plist\n" +
	"\tstate = running\n" +
	"\n" +
	"\tprogram = /usr/local/bin/wt-model\n" +
	"\targuments = {\n" +
	"\t\t/usr/local/bin/wt-model\n" +
	"\t\tserve\n" +
	"\t\t--listen\n" +
	"\t\t127.0.0.1:8787\n" +
	"\t\t--token-file\n" +
	"\t\t/h/.config/wt-model/server.token\n" +
	"\t}\n" +
	"\n" +
	"\tpid = 4242\n" +
	"\tproperties = keepalive | runatload\n" +
	"}\n"

// agentLabel is the fake's agent label: label, else AgentLabel.
func (f *fakeEnv) agentLabel() string {
	if f.label == "" {
		return AgentLabel
	}
	return f.label
}

func (f *fakeEnv) rec(format string, args ...any) {
	call := fmt.Sprintf(format, args...)
	f.calls = append(f.calls, call)
	if f.onCall != nil {
		f.onCall(call)
	}
}

// called reports whether any recorded call starts with prefix.
func (f *fakeEnv) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

type fakeFS struct{ f *fakeEnv }

type fakeInfo struct {
	name  string
	size  int
	mode  os.FileMode
	mod   time.Time
	dir   bool
	owner int
	owned bool // owner is known; Sys is nil otherwise
}

// getReply is one canned Net.Get answer.
type getReply struct {
	status int
	body   []byte
	err    error
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return int64(i.size) }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return i.mod }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any {
	if !i.owned {
		return nil
	}
	return &syscall.Stat_t{Uid: uint32(i.owner)}
}

// info is the fake's FileInfo for the file at p whose content and mode are
// those of the file at src (p itself, or the target of a followed link).
func (f *fakeEnv) info(p, src string) fakeInfo {
	i := fakeInfo{name: p, size: len(f.files[src]), mode: f.modes[src], mod: f.modTimes[src], dir: f.dirs[p]}
	if i.dir {
		i.mode |= os.ModeDir
	}
	for _, k := range []string{p, src} {
		if uid, ok := f.owners[k]; ok {
			i.owner, i.owned = uid, true
			break
		}
	}
	return i
}

// follow resolves the chain of symlinks at p, as the OS does for Stat and
// open: the path at its end, or p itself when p is no link. Each relative
// link is resolved against its own directory. A chain longer than
// maxLinkHops (a cycle) is loop, which Stat and ReadFile report as ELOOP.
func (f *fakeEnv) follow(p string) (end string, loop bool) {
	for range maxLinkHops + 1 {
		t, ok := f.links[p]
		if !ok {
			return p, false
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(p), t)
		}
		p = t
	}
	return p, true
}

func (x fakeFS) ReadFile(p string) ([]byte, error) {
	x.f.rec("FS.ReadFile %s", p)
	if err := x.f.readErr[p]; err != nil {
		return nil, &fs.PathError{Op: "open", Path: p, Err: err}
	}
	src, loop := x.f.follow(p)
	if loop {
		return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.ELOOP}
	}
	d, ok := x.f.files[src]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), d...), nil
}

func (x fakeFS) Stat(p string) (fs.FileInfo, error) {
	x.f.rec("FS.Stat %s", p)
	src, loop := x.f.follow(p)
	if loop {
		return nil, &fs.PathError{Op: "stat", Path: p, Err: syscall.ELOOP}
	}
	if _, ok := x.f.files[src]; !ok && !x.f.dirs[p] {
		return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
	}
	return x.f.info(p, src), nil
}

func (x fakeFS) Lstat(p string) (fs.FileInfo, error) {
	x.f.rec("FS.Lstat %s", p)
	_, linked := x.f.links[p]
	if x.f.dangling[p] || linked {
		return fakeInfo{name: p, mode: os.ModeSymlink | 0o777, mod: x.f.modTimes[p]}, nil
	}
	if _, ok := x.f.files[p]; !ok && !x.f.dirs[p] {
		return nil, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
	}
	return x.f.info(p, p), nil
}

// Readlink returns the target of a fake link, fs.ErrInvalid for a path that
// is no link (like readlink(2) on a regular file).
func (x fakeFS) Readlink(p string) (string, error) {
	x.f.rec("FS.Readlink %s", p)
	if t, ok := x.f.links[p]; ok {
		return t, nil
	}
	return "", &fs.PathError{Op: "readlink", Path: p, Err: fs.ErrInvalid}
}

func (x fakeFS) WriteAtomic(p string, d []byte, m os.FileMode) error {
	x.f.rec("FS.WriteAtomic %s %04o", p, m)
	if err := x.f.writeErr[p]; err != nil {
		return err
	}
	x.f.files[p], x.f.modes[p] = append([]byte(nil), d...), m
	return nil
}

// WriteNew refuses a path that exists, like the real link-based write.
func (x fakeFS) WriteNew(p string, d []byte, m os.FileMode) error {
	x.f.rec("FS.WriteNew %s %04o", p, m)
	if err := x.f.writeErr[p]; err != nil {
		return err
	}
	if _, ok := x.f.files[p]; ok {
		return &fs.PathError{Op: "link", Path: p, Err: fs.ErrExist}
	}
	x.f.files[p], x.f.modes[p] = append([]byte(nil), d...), m
	return nil
}

// WithLock records the lock's begin and end around fn.
func (x fakeFS) WithLock(p string, fn func() error) error {
	x.f.rec("FS.Lock begin %s", p)
	defer x.f.rec("FS.Lock end %s", p)
	return fn()
}

func (x fakeFS) Chmod(p string, m os.FileMode) error {
	x.f.rec("FS.Chmod %s %04o", p, m)
	if _, ok := x.f.files[p]; !ok {
		return &fs.PathError{Op: "chmod", Path: p, Err: fs.ErrNotExist}
	}
	x.f.modes[p] = m
	return nil
}

func (x fakeFS) Remove(p string) error {
	x.f.rec("FS.Remove %s", p)
	if _, ok := x.f.files[p]; !ok {
		return &fs.PathError{Op: "remove", Path: p, Err: fs.ErrNotExist}
	}
	delete(x.f.files, p)
	delete(x.f.modes, p)
	return nil
}

func (x fakeFS) Backup(p, dir string) (string, bool, error) {
	x.f.rec("FS.Backup %s %s", p, dir)
	d, ok := x.f.files[p]
	if !ok {
		return "", false, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	if x.f.backupErr != nil {
		return "", false, x.f.backupErr
	}
	// The same naming rule as the real FS: in dir, never over an earlier backup.
	dst := backupName(filepath.Join(dir, filepath.Base(p)), x.f.now, func(c string) bool { _, ok := x.f.files[c]; return ok })
	// Like the real FS: the copy never has group or other bits.
	x.f.files[dst], x.f.modes[dst] = append([]byte(nil), d...), x.f.modes[p]&^0o077
	return dst, false, nil
}

// fileNames lists the in-memory files, sorted.
func (f *fakeEnv) fileNames() []string {
	var n []string
	for p := range f.files {
		n = append(n, p)
	}
	sort.Strings(n)
	return n
}

type fakeLaunchd struct{ f *fakeEnv }

func (x fakeLaunchd) Available() bool { x.f.rec("Launchd.Available"); return !x.f.launchdUnavailable }

func (x fakeLaunchd) Print(_ context.Context, label string) (LaunchdJob, error) {
	x.f.rec("Launchd.Print %s", label)
	if x.f.lingering[label] > 0 {
		x.f.lingering[label]--
		return LaunchdJob{Loaded: true, Running: x.f.lingerPID != 0, PID: x.f.lingerPID}, x.f.launchdErr
	}
	job := x.f.jobs[label]
	if args, ok := x.f.jobArgs[label]; ok {
		job.Arguments = append([]string(nil), args...)
	}
	return job, x.f.launchdErr
}

func (x fakeLaunchd) Bootstrap(_ context.Context, plist string) error {
	x.f.rec("Launchd.Bootstrap %s", plist)
	x.f.bootstrapCalls++
	if x.f.bootstrapErr != nil {
		return x.f.bootstrapErr
	}
	if x.f.bootstrapCalls <= x.f.bootstrapFailFirst {
		return errors.New("launchctl bootstrap: Input/output error")
	}
	if x.f.launchdErr == nil && x.f.bootstrapPID != 0 {
		x.f.jobs[x.f.agentLabel()] = LaunchdJob{Loaded: true, Running: true, PID: x.f.bootstrapPID}
	}
	if x.f.launchdErr == nil && x.f.litellmPID != 0 && plist == x.f.plistPath {
		x.f.jobs[litellm.ProxyLabel] = LaunchdJob{Loaded: true, Running: true, PID: x.f.litellmPID}
	}
	if x.f.launchdErr == nil && x.f.onBootstrap != nil {
		x.f.onBootstrap(x.f)
	}
	return x.f.launchdErr
}

func (x fakeLaunchd) Bootout(_ context.Context, label string) error {
	x.f.rec("Launchd.Bootout %s", label)
	if x.f.bootoutErr != nil {
		return x.f.bootoutErr
	}
	if x.f.launchdErr == nil {
		// A bootout launchd accepted unloads the job (after the lag
		// loadedAfterBootout models).
		delete(x.f.jobs, label)
		if x.f.lingerLabel == "" || x.f.lingerLabel == label {
			x.f.lingering[label] = x.f.loadedAfterBootout
		}
	}
	return x.f.launchdErr
}

func (x fakeLaunchd) Kickstart(_ context.Context, label string, kill bool) error {
	x.f.rec("Launchd.Kickstart %s kill=%t", label, kill)
	if err := x.f.kickstartErr[label]; err != nil {
		return err
	}
	if x.f.launchdErr == nil && x.f.onKickstart != nil {
		x.f.onKickstart(x.f)
	}
	return x.f.launchdErr
}

type fakeConfig struct{ f *fakeEnv }

func (x fakeConfig) Read() config.ModelServerFile { x.f.rec("Config.Read"); return x.f.configFile }

func (x fakeConfig) Update(change func(config.ModelServerState) (config.ModelServerState, error)) error {
	x.f.rec("Config.Update")
	if x.f.updateErr != nil {
		return x.f.updateErr
	}
	var cur config.ModelServerState
	if x.f.configFile.Table != nil {
		cur = *x.f.configFile.Table
	}
	next, err := change(cur)
	if err != nil {
		return err
	}
	x.f.configFile.Exists, x.f.configFile.Table = true, &next
	return nil
}

func (x fakeConfig) LocalTLS() modelmode.LocalTLS {
	if x.f.localTLS != nil {
		return *x.f.localTLS
	}
	return modelmode.ReadLocalTLS(time.Now())
}

func (x fakeConfig) Pair() (config.ProxyPair, error) {
	x.f.rec("Config.Pair")
	return x.f.pair, x.f.pairErr
}

func (x fakeConfig) SetPair(url, key *string) error {
	x.f.rec("Config.SetPair url=%t key=%t", url != nil, key != nil) // never the key itself
	if url != nil {
		x.f.pair.URL = *url
	}
	if key != nil {
		x.f.pair.APIKey = *key
	}
	return x.f.pairErr
}

type fakeNet struct{ f *fakeEnv }

func (x fakeNet) Ping(_ context.Context, ep modelping.Endpoint) (modelapi.Ping, modelping.Kind, string, error) {
	x.f.rec("Net.Ping %s", ep.Origin())
	x.f.pingTokens = append(x.f.pingTokens, ep.Token)
	x.f.pingEps = append(x.f.pingEps, ep)
	var err error
	if len(x.f.pingErrs) > 0 {
		err = x.f.pingErrs[0]
		x.f.pingErrs = x.f.pingErrs[1:]
	} else {
		err = x.f.pingErr
	}
	p := x.f.ping
	if err == nil {
		return p, modelping.KindNone, "", nil
	}
	// The seam answers with the classification beside the error, exactly as
	// modelping.Checked does: the decoded ping beside a skew or schema error
	// carries the numbers the server spoke.
	o := modelping.Classify(err)
	if o.Kind == modelping.KindSkew {
		p.APIMajor = o.API
	}
	if o.Kind == modelping.KindSchema {
		p.Schema = o.Schema
	}
	return p, o.Kind, o.Message, err
}

func (x fakeNet) Get(_ context.Context, url, bearer string) (int, []byte, error) {
	x.f.rec("Net.Get %s bearer=%t", url, bearer != "")
	if r, ok := x.f.getReplies[url]; ok {
		return r.status, r.body, r.err
	}
	return x.f.getStatus, x.f.getBody, x.f.getErr
}

func (x fakeNet) ListenerPID(_ context.Context, port int) (int, bool, error) {
	x.f.rec("Net.ListenerPID %d", port)
	if pid, ok := x.f.listeners[port]; ok {
		return pid, pid != 0, nil
	}
	if x.f.listenerFromJob {
		if j := x.f.jobs[x.f.agentLabel()]; j.Running {
			return j.PID, true, nil
		}
		return 0, false, nil
	}
	return x.f.listenerPID, x.f.listenerOK, x.f.listenerErr
}

func (x fakeNet) ParentPID(_ context.Context, pid int) (int, error) {
	x.f.rec("Net.ParentPID %d", pid)
	return x.f.parents[pid], nil
}

func (x fakeNet) ProcessStart(_ context.Context, pid int) (time.Time, error) {
	x.f.rec("Net.ProcessStart %d", pid)
	return x.f.processStart, x.f.processErr
}

type fakeHost struct{ f *fakeEnv }

func (x fakeHost) Getenv(k string) string { x.f.rec("Host.Getenv %s", k); return x.f.env[k] }
func (x fakeHost) Home() (string, error)  { x.f.rec("Host.Home"); return x.f.home, nil }
func (x fakeHost) Executable() (string, error) {
	x.f.rec("Host.Executable")
	return x.f.exe, nil
}

func (x fakeHost) LookPath(n string) (string, error) {
	x.f.rec("Host.LookPath %s", n)
	if p, ok := x.f.paths[n]; ok {
		return p, nil
	}
	return "", &fs.PathError{Op: "lookpath", Path: n, Err: errors.New("not found")}
}

func (x fakeHost) Now() time.Time { return x.f.now } // not recorded: it is read constantly

// Sleep advances the fake clock by d instead of waiting.
func (x fakeHost) Sleep(ctx context.Context, d time.Duration) error {
	x.f.rec("Host.Sleep %s", d)
	if err := ctx.Err(); err != nil {
		return err
	}
	if x.f.sleepErr != nil {
		return x.f.sleepErr
	}
	x.f.now = x.f.now.Add(d)
	return nil
}

func (x fakeHost) RandRead(b []byte) error {
	x.f.rec("Host.RandRead %d", len(b))
	for i := range b {
		b[i] = x.f.rand
		x.f.rand++
	}
	return nil
}

func (x fakeHost) GOOS() string { return x.f.goos }
func (x fakeHost) UID() int     { return x.f.uid }

type fakeLiteLLM struct{ f *fakeEnv }

func (x fakeLiteLLM) PlistPath() string  { return x.f.plistPath }
func (x fakeLiteLLM) ConfigPath() string { return x.f.configPath }

func (x fakeLiteLLM) Binary() (string, bool) {
	x.f.rec("LiteLLM.Binary")
	return x.f.litellmBin, x.f.litellmBin != ""
}

func (x fakeLiteLLM) ReadPlist(p string) (litellm.ProxyPlistInfo, error) {
	x.f.rec("LiteLLM.ReadPlist %s", p)
	return x.f.plistInfo, x.f.plistErr
}

func (x fakeLiteLLM) PlistVar(p, n string) (string, bool, error) {
	x.f.rec("LiteLLM.PlistVar %s %s", p, n)
	v, ok := x.f.plistVars[n]
	return v, ok, x.f.plistErr
}

// TestFakeEnvRecordsCallsInOrderAndAdvancesTheClock pins the helper later
// tasks rely on: calls are recorded in order, never with secrets, and Sleep
// moves Now instead of waiting.
func TestFakeEnvRecordsCallsInOrderAndAdvancesTheClock(t *testing.T) {
	f := newFakeEnv(t)
	env := f.Env()
	ctx := context.Background()
	start := env.Host.Now()
	_ = env.Host.Sleep(ctx, 3*time.Second)
	_ = env.FS.WriteAtomic("/x", []byte("secret"), 0o600)
	key := "sk-secret"
	_ = env.Config.SetPair(nil, &key)
	if got := env.Host.Now().Sub(start); got != 3*time.Second {
		t.Errorf("clock advanced %v, want 3s", got)
	}
	want := []string{"Host.Sleep 3s", "FS.WriteAtomic /x 0600", "Config.SetPair url=false key=true"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

// TestFakeEnvServeSeams pins the knobs the restart tests (Tasks 1.5-1.8)
// build on: the record is a real file the engine's Store reads, a bootstrap
// can fail a set number of times and then start a "new server" through
// onBootstrap, the sessions and pid seams answer from their knobs, and the
// shield records its take and release in call order.
func TestFakeEnvServeSeams(t *testing.T) {
	f := newFakeEnv(t)
	f.sessionsReply = map[string]int{"m1": 2}
	f.pidsAlive = map[int]bool{9: false}
	f.bootstrapFailFirst = 1
	f.jobArgs = map[string][]string{AgentLabel: {"/b", "serve"}}
	f.onBootstrap = func(f *fakeEnv) {
		f.setRecord(servestate.Record{PID: 11, Listen: "127.0.0.1:8787", TokenFile: "/t", Started: f.now})
	}
	env := f.Env()
	ctx := context.Background()

	if _, ok, err := env.Record.Read(); err != nil || ok {
		t.Fatalf("record before any write: ok=%v err=%v, want none", ok, err)
	}
	if err := env.Launchd.Bootstrap(ctx, "/p"); err == nil {
		t.Error("the first Bootstrap succeeded, want it to fail")
	}
	if _, ok, _ := env.Record.Read(); ok {
		t.Error("onBootstrap ran after a failed Bootstrap")
	}
	if err := env.Launchd.Bootstrap(ctx, "/p"); err != nil {
		t.Fatalf("second Bootstrap: %v", err)
	}
	r, ok, err := env.Record.Read()
	if err != nil || !ok || r.PID != 11 {
		t.Fatalf("record after onBootstrap = %+v ok=%v err=%v, want pid 11", r, ok, err)
	}
	job, _ := env.Launchd.Print(ctx, AgentLabel)
	if strings.Join(job.Arguments, " ") != "/b serve" {
		t.Errorf("Arguments = %q", job.Arguments)
	}
	got, err := env.Sessions(ctx, r)
	if err != nil || got["m1"] != 2 || f.sessionsCalls != 1 {
		t.Errorf("Sessions = %v %v (calls %d)", got, err, f.sessionsCalls)
	}
	if env.PidAlive(9) || !env.PidAlive(10) {
		t.Error("PidAlive: pid 9 should be dead and an unlisted pid alive")
	}
	release := env.Shield()
	release()
	if f.shieldCalls != 1 || f.releaseCalls != 1 {
		t.Errorf("shield calls %d release calls %d, want 1 and 1", f.shieldCalls, f.releaseCalls)
	}
	f.putFile("/x", "body", 0o600)
	if info, err := env.FS.Stat("/x"); err != nil || info.Mode() != 0o600 || !info.ModTime().Equal(f.now) {
		t.Errorf("putFile: %v %v", info, err)
	}
}
