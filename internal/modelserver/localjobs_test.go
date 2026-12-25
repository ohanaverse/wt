package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
)

// postJob posts a start and returns the accepted job's id.
func postJob(t *testing.T, ts *httptest.Server, body, auth string) string {
	t.Helper()
	st, b := callAuth(t, ts, "POST", "/control/v1/start", body, auth)
	var ref modelapi.JobRef
	if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted || ref.ID == "" {
		t.Fatalf("start %s = %d %s", body, st, b)
	}
	return ref.ID
}

// finished polls a job until it has a result, and returns its body too.
func finished(t *testing.T, ts *httptest.Server, id, auth string) (js modelapi.JobStatus, body string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		js = modelapi.JobStatus{}
		body = getAs(t, ts, "/control/v1/jobs/"+id, auth, &js)
		if js.Result != nil {
			return js, body
		}
	}
	t.Fatalf("job %s did not finish: %s", id, body)
	return js, body
}

// heldServer is localControlServer whose engine waits until release.
func heldServer(t *testing.T) (s *Server, ts *httptest.Server, entered <-chan struct{}, release func()) {
	t.Helper()
	var f *fakeLife
	s, ts, f = localControlServer(t, func(d *Deps) { entered, release = heldStart(t, d) })
	// Every omlx target reads as running, so a two-target alias start succeeds.
	snap := localSnap()
	snap.Entries[0].Running, snap.Entries[1].Running = true, true
	f.setSnap(snap)
	// Registered after ts.Close, so it runs first and the worker is not left
	// waiting.
	t.Cleanup(release)
	return s, ts, entered, release
}

// TestLocalDoesNotJoinMixedAliasStart pins that a local-only start never joins
// a job asked for under a name it may not see: the job would be one it cannot
// read, and would carry the other request's answers.
func TestLocalDoesNotJoinMixedAliasStart(t *testing.T) {
	_, ts, entered, _ := heldServer(t)
	first := postJob(t, ts, `{"model":"alias/x"}`, everyoneToken)
	<-entered
	if second := postJob(t, ts, `{"model":"omlx/a"}`, localAuth); second == first {
		t.Fatalf("the local-only start joined the alias/x job %s", first)
	}
}

// TestLocalStartIsNotJoined pins the other direction: an unrestricted start
// never joins a local-only job, whose restriction would refuse the replace it
// asked for. Two local-only starts still share one job.
func TestLocalStartIsNotJoined(t *testing.T) {
	_, ts, entered, _ := heldServer(t)
	first := postJob(t, ts, `{"model":"mtplx/x"}`, localAuth)
	<-entered
	if again := postJob(t, ts, `{"model":"mtplx/x"}`, localOpsAuth); again != first {
		t.Errorf("a second local-only start got job %s, want to join %s", again, first)
	}
	full := postJob(t, ts, `{"model":"mtplx/x","allow_replace":true}`, everyoneToken)
	if full == first {
		t.Fatalf("an unrestricted start joined the local-only job %s", first)
	}
	if again := postJob(t, ts, `{"model":"mtplx/x"}`, everyoneToken); again != full {
		t.Errorf("a second unrestricted start got job %s, want to join %s", again, full)
	}
}

// TestLocalCannotSeeOtherJobs pins that a job for a model the token may not use
// does not exist for it: not listed, unknown when read, and not cancelled.
func TestLocalCannotSeeOtherJobs(t *testing.T) {
	s, ts, entered, release := heldServer(t)
	id := postJob(t, ts, `{"model":"alias/x"}`, everyoneToken)
	<-entered
	for _, q := range []string{"", "?model=omlx/a"} {
		var l modelapi.JobList
		if body := getAs(t, ts, "/control/v1/jobs"+q, localOpsAuth, &l); l.Jobs == nil || len(l.Jobs) != 0 {
			t.Errorf("local-only jobs%s = %s", q, body)
		}
		if getAs(t, ts, "/control/v1/jobs"+q, everyoneToken, &l); len(l.Jobs) != 1 {
			t.Errorf("unrestricted jobs%s = %+v", q, l)
		}
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/control/v1/jobs/" + id},
		{"POST", "/control/v1/jobs/" + id + "/cancel"},
	} {
		st, b := callAuth(t, ts, c.method, c.path, "", localOpsAuth)
		if e := wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownJob); e.Error.Message != "no such job" {
			t.Errorf("%s %s = %q", c.method, c.path, e.Error.Message)
		}
	}
	release()
	if st := waitJob(t, s, id); st.State != modelapi.JobSucceeded {
		t.Errorf("the job = %+v; the local-only cancel reached it", st)
	}
}

// TestLocalJobResultHasNoOtherNames pins that a job a local-only token may see
// tells it of no other model, however the job was asked: engine and route
// output, error text, and the lists of models in the way are all filtered,
// while an unrestricted reader of the same job sees everything.
func TestLocalJobResultHasNoOtherNames(t *testing.T) {
	const output = "wt: ollama/big:cloud (4 GB) is also loaded; not stopped\nwt: omlx unloaded secret-model to make room\n"
	resident := func(provider, name string) lifecycle.Resident {
		return lifecycle.Resident{Entry: entry(provider, name, true), Stoppable: true}
	}
	for name, tc := range map[string]struct {
		err           error
		code, message string
		occupants     []string
		others        []string
		unknown       []string
	}{
		"failed": {err: io.ErrUnexpectedEOF, code: modelapi.CodeFailed},
		"occupied": {
			err: &lifecycle.OccupiedError{
				Occupants:     []localmodels.Entry{discovered("mtplx", "secret-model"), entry("mtplx", "y", true)},
				Others:        []lifecycle.Resident{resident("ollama", "big:cloud"), resident("omlx", "a")},
				OthersUnknown: []string{"omlx"},
			},
			code:      modelapi.CodeOccupied,
			occupants: []string{"mtplx/y"}, others: []string{"omlx/a"}, unknown: []string{"omlx"},
		},
		"only hidden in the way": {
			err:  &lifecycle.OccupiedError{Others: []lifecycle.Resident{resident("ollama", "big:cloud")}},
			code: modelapi.CodeFailed,
		},
	} {
		cfg := controlCfg()
		cfg.Models = append(cfg.Models, config.Model{ID: "mtplx/secret", ProviderID: "mtplx", ModelName: "secret-model", Location: config.LocationCloud})
		_, ts, f := localControlServer(t, func(d *Deps) { d.Config = func() *config.Config { return cfg } })
		f.startErr, f.startOut = tc.err, output
		id := postJob(t, ts, `{"model":"mtplx/x"}`, everyoneToken)
		full, fullBody := finished(t, ts, id, everyoneToken)
		got, body := finished(t, ts, id, localAuth)
		for _, hidden := range []string{"big:cloud", "secret", "unexpected EOF"} {
			if strings.Contains(body, hidden) {
				t.Errorf("%s: the local-only reader sees %q: %s", name, hidden, body)
			}
		}
		p := got.Result.Error
		if got.State != full.State || p == nil || p.Code != tc.code || p.Message == "" {
			t.Errorf("%s: problem = %+v", name, p)
			continue
		}
		var others []string
		for _, r := range p.Others {
			others = append(others, r.ID)
		}
		if !slices.Equal(p.Occupants, tc.occupants) || !slices.Equal(others, tc.others) || !slices.Equal(p.OthersUnknown, tc.unknown) {
			t.Errorf("%s: occupants %q, others %q, unknown %q", name, p.Occupants, others, p.OthersUnknown)
		}
		// Filtering one reader's copy must not change the job.
		after, afterBody := finished(t, ts, id, everyoneToken)
		if afterBody != fullBody {
			t.Errorf("%s: the unrestricted answer changed: %s\nto %s", name, fullBody, afterBody)
		}
		if after.Result.Error.Code != modelapi.CodeFailed && !strings.Contains(afterBody, "big:cloud") {
			t.Errorf("%s: the unrestricted reader lost the other models: %s", name, afterBody)
		}
	}
}

// TestLocalJobStepsNameNoOtherModels pins that a step built from another
// component's error text is cut down for a local-only reader, keeping the
// prefix a client reads.
func TestLocalJobStepsNameNoOtherModels(t *testing.T) {
	for in, want := range map[string]string{
		"warning: omlx/a started but alias/m's row for it is not confirmed (listing openrouter/c failed); run 'wt-model litellm sync' on the host": msgLocalWarning,
		modelapi.StepStillFinishing + ": ollama still lists big:cloud":                                                                             modelapi.StepStillFinishing,
		"stopping omlx/a": "stopping omlx/a",
		stepGateway:       stepGateway,
		"":                "",
	} {
		if got := localStep(in, true); got != want {
			t.Errorf("localStep(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLocalOwnsAliasJob pins that a local-only start of a wholly local alias is
// the token's own job: with admin it can cancel it, hearing which target keeps
// running, and it can read the next one to success.
func TestLocalOwnsAliasJob(t *testing.T) {
	_, ts, entered, release := heldServer(t)
	id := postJob(t, ts, `{"model":"alias/two"}`, localOpsAuth)
	<-entered
	var l modelapi.JobList
	if getAs(t, ts, "/control/v1/jobs", localOpsAuth, &l); len(l.Jobs) != 1 || l.Jobs[0].ID != id {
		t.Errorf("jobs = %+v, want %s", l.Jobs, id)
	}
	if st, b := callAuth(t, ts, "POST", "/control/v1/jobs/"+id+"/cancel", "", localOpsAuth); st != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", st, b)
	}
	release()
	js, _ := finished(t, ts, id, localOpsAuth)
	want := "alias/two: started omlx/a, then failed: cancelled before the job finished — check the model's state (job " + id + "; the model server's log has the reason); omlx/a keeps running"
	if js.State != modelapi.JobCancelled || js.Result.Error.Message != want {
		t.Errorf("cancelled alias job = %s %+v", js.State, js.Result.Error)
	}
	next := postJob(t, ts, `{"model":"alias/two"}`, localOpsAuth)
	if js, _ := finished(t, ts, next, localOpsAuth); js.State != modelapi.JobSucceeded || !js.Result.OK {
		t.Errorf("own alias job = %+v", js)
	}
}

// TestLocalOwnFailureReasons pins what a local-only client reads when its own
// job fails: a fixed text that still says what happened and, when the engine's
// reason is withheld, names the job under which the host's log has it, once.
// An alias that failed part way says what keeps running, and a refused replace
// is not read as a blocked model.
func TestLocalOwnFailureReasons(t *testing.T) {
	const secret = "engine detail naming openrouter/c"
	down := &lifecycle.DaemonDownError{Provider: "omlx", Origin: "http://localhost:8000"}
	for name, tc := range map[string]struct {
		path, body, code, want string
		fail                   map[string]error // by target
		logged                 bool
	}{
		"withheld": {
			path: "start", body: `{"model":"omlx/a"}`, code: modelapi.CodeFailed, logged: true,
			fail: map[string]error{"omlx/a": errors.New(secret)},
			want: "the job for omlx/a failed (job ID; the model server's log has the reason)",
		},
		"provider down": {
			path: "start", body: `{"model":"omlx/a"}`, code: modelapi.CodeFailed,
			fail: map[string]error{"omlx/a": down},
			want: "omlx is not answering — start it first",
		},
		"second target refused": {
			path: "start", body: `{"model":"alias/two"}`, code: modelapi.CodeBlocked,
			fail: map[string]error{"omlx/b": lifecycle.ErrMayNotDisplace},
			want: "alias/two: started omlx/a, then failed: " + msgMayNotReplace + "; omlx/a keeps running",
		},
		"second target's provider down": {
			path: "start", body: `{"model":"alias/two"}`, code: modelapi.CodeFailed,
			fail: map[string]error{"omlx/b": down},
			want: "alias/two: started omlx/a, then failed: omlx is not answering — start it first; omlx/a keeps running",
		},
		"no stop backend": {
			path: "stop", body: `{"model":"llamacpp/l"}`, code: modelapi.CodeFailed,
			want: "wt cannot stop llamacpp/l: its provider has no stop backend",
		},
		"alias has nothing to stop": {
			path: "stop", body: `{"model":"alias/two"}`, code: modelapi.CodeFailed,
			want: "alias/two has nothing to stop; stop omlx/a and omlx/b",
		},
	} {
		var logged syncBuffer
		s, ts, f := localControlServer(t, func(d *Deps) {
			start := d.Start
			d.Start = func(ctx context.Context, cfg *config.Config, tg lifecycle.Target, o lifecycle.Options) error {
				if err := tc.fail[tg.ModelID]; err != nil {
					return err
				}
				return start(ctx, cfg, tg, o)
			}
		})
		s.o.ErrorLog = log.New(&logged, "", 0)
		snap := localSnap()
		for i := range snap.Entries {
			snap.Entries[i].Running = snap.Entries[i].ModelID == "llamacpp/l"
		}
		if tc.path == "start" && strings.Contains(tc.body, "alias/two") {
			snap.Entries[0].Running = true
		}
		f.setSnap(snap)
		st, b := callAuth(t, ts, "POST", "/control/v1/"+tc.path, tc.body, localOpsAuth)
		var ref modelapi.JobRef
		if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted {
			t.Fatalf("%s: %d %s", name, st, b)
		}
		js, _ := finished(t, ts, ref.ID, localOpsAuth)
		finished(t, ts, ref.ID, localOpsAuth) // a second read logs nothing more
		want := strings.Replace(tc.want, "job ID;", "job "+ref.ID+";", 1)
		if p := js.Result.Error; p == nil || p.Code != tc.code || p.Message != want {
			t.Errorf("%s: problem = %+v\nwant %s %q", name, p, tc.code, want)
		}
		got := logged.String()
		if tc.logged && (strings.Count(got, "\n") != 1 || !strings.Contains(got, ref.ID) || !strings.Contains(got, secret)) {
			t.Errorf("%s: log = %q, want one line with the job id and the reason", name, got)
		}
		if !tc.logged && got != "" {
			t.Errorf("%s: log = %q, want nothing withheld", name, got)
		}
	}
}

// TestLocalStopInUse pins the whole in-use question for a local-only token: the
// sessions to confirm against, and that an Exclusive server stops as a whole.
func TestLocalStopInUse(t *testing.T) {
	_, ts, f := localControlServer(t, nil)
	snap := localSnap()
	for i := range snap.Entries {
		snap.Entries[i].Running = snap.Entries[i].ModelID == "mtplx/x"
	}
	f.setSnap(snap)
	if st, b := callAuth(t, ts, "POST", "/control/v1/sessions", `{"id":"s1","models":["mtplx/x"]}`, everyoneToken); st != http.StatusNoContent {
		t.Fatalf("register = %d %s", st, b)
	}
	st, b := callAuth(t, ts, "POST", "/control/v1/stop", `{"model":"mtplx/x"}`, localOpsAuth)
	var ref modelapi.JobRef
	if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted {
		t.Fatalf("stop = %d %s", st, b)
	}
	js, _ := finished(t, ts, ref.ID, localOpsAuth)
	const want = "mtplx/x (the mtplx server stops as a whole) is in use by 1 live client session(s); confirm to stop it anyway"
	if p := js.Result.Error; p == nil || p.Code != modelapi.CodeInUse || p.Message != want || !slices.Equal(p.Sessions, []string{"s1"}) {
		t.Errorf("problem = %+v", p)
	}
}

// TestLocalForgedMark pins that a client cannot pass for a local-only one by
// putting the mark in a model name: such a job is keyed by the name with the
// mark, so no real start joins it, and a local-only token cannot see it.
func TestLocalForgedMark(t *testing.T) {
	_, ts, entered, _ := heldServer(t)
	postJob(t, ts, `{"model":"mtplx/y"}`, everyoneToken) // holds the queue
	<-entered
	for _, forged := range []string{`\u0000omlx/a`, `\u0000alias/two`, `\u0000alias/x`, `\u0000`} {
		id := postJob(t, ts, `{"model":"`+forged+`"}`, everyoneToken)
		st, b := callAuth(t, ts, "GET", "/control/v1/jobs/"+id, "", localAuth)
		wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownJob)
		real := strings.TrimPrefix(forged, `\u0000`)
		if real == "" {
			continue
		}
		auths := []string{localAuth, everyoneToken}
		if real == "alias/x" {
			auths = auths[1:] // mixed: a local-only start of it is refused
		}
		for _, auth := range auths {
			if got := postJob(t, ts, `{"model":"`+real+`"}`, auth); got == id {
				t.Errorf("a start of %s joined the forged job %q", real, forged)
			}
		}
	}
}

// TestLocalJobStagesAreNeutral pins that a local-only reader of another
// token's job is not told that something was stopped to make way, which would
// say something else was there. Its own job keeps the stage.
func TestLocalJobStagesAreNeutral(t *testing.T) {
	for _, stage := range []lifecycle.Stage{lifecycle.StageStoppingOccupant, lifecycle.StageStoppingOthers} {
		for _, owner := range []string{everyoneToken, localAuth} {
			gate, stepped := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			_, ts, _ := localControlServer(t, func(d *Deps) {
				d.Start = func(_ context.Context, _ *config.Config, _ lifecycle.Target, o lifecycle.Options) error {
					o.Progress(stage)
					close(stepped)
					<-gate
					return nil
				}
			})
			t.Cleanup(release)
			id := postJob(t, ts, `{"model":"omlx/a"}`, owner)
			<-stepped
			want := lifecycle.StageLabel(stage)
			if owner == everyoneToken {
				want = "starting"
			}
			var js modelapi.JobStatus
			var l modelapi.JobList
			getAs(t, ts, "/control/v1/jobs/"+id, localAuth, &js)
			getAs(t, ts, "/control/v1/jobs", localAuth, &l)
			if js.Step != want || len(l.Jobs) != 1 || l.Jobs[0].Step != want {
				t.Errorf("%s by %s: step = %q, list %+v; want %q", stage, owner, js.Step, l.Jobs, want)
			}
			if getAs(t, ts, "/control/v1/jobs/"+id, everyoneToken, &js); js.Step != lifecycle.StageLabel(stage) {
				t.Errorf("unrestricted step = %q", js.Step)
			}
			release()
			finished(t, ts, id, everyoneToken)
		}
	}
}

// TestLocalReadsItsOwnRefusal pins what a local-only client
// reads when its start is refused inside the job: the fixed refusal, which
// survives the filter.
func TestLocalReadsItsOwnRefusal(t *testing.T) {
	_, ts, _ := localControlServer(t, func(d *Deps) {
		d.Start = func(context.Context, *config.Config, lifecycle.Target, lifecycle.Options) error {
			return lifecycle.ErrMayNotDisplace
		}
	})
	js, _ := finished(t, ts, postJob(t, ts, `{"model":"mtplx/x"}`, localAuth), localAuth)
	if p := js.Result.Error; p == nil || p.Code != modelapi.CodeBlocked || p.Message != msgMayNotReplace {
		t.Errorf("problem = %+v", p)
	}
}
