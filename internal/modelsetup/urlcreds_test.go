package modelsetup

import (
	"context"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/modelclient"
	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/urlruletest"
)

// The url-rule property tests over the session half (plan, apply, observe)
// live in internal/modelmode's urlcreds_test.go; this file keeps the
// surfaces modelsetup builds itself: its Apply loop, its Observe, and the
// plans it formats (local, and native/remote through its plan hook).

// The local plan's fixture: where wt-model is found and the LiteLLM pair url.
const (
	atBinary  = "/Users/user_name/.local/bin/wt-model"
	atPairURL = "http://localhost:4000"
)

// atPlanTexts are fixed texts of the plans' own (the fixture's paths and
// urls, never a piece of the hostile url) that hold short words a hostile
// url's tokens match ("http", "8787", "path"); they are taken out of a
// plan's Format, longest first, before it is searched, like benign.test:9.
var atPlanTexts = []string{atPairURL, "http://" + DefaultListen, DefaultListen, "PATH="}

// fixedURLTexts are the fixed sentences a url with an '@' may be replaced
// by; they are taken out of an output before it is searched.
var fixedURLTexts = []string{
	"(hidden: the url contains an @)",
	"the check failed; the url contains an @ so the error text is hidden",
	"the url contains an @ (read as a user:password); wt does not store credentials in config.toml",
	"not checked: the url contains an @; retype it without credentials",
}

// modelclientUnreachable is the error modelclient's Ping gives for raw when
// nothing answers: Addr is the parsed host of the trimmed url (the origin
// when it has none), as Client.addr builds it, and the reason is the
// transport's, which names the lowercased scheme it does not support or
// the host it could not dial. Neither is a 3-byte run of raw in general.
func modelclientUnreachable(raw string) error {
	origin := strings.TrimRight(raw, "/")
	addr := origin
	u, err := neturl.Parse(origin)
	if err == nil && u.Host != "" {
		addr = u.Host
	}
	reason := "dial tcp: lookup " + addr + ": no such host"
	if err == nil && u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		reason = `unsupported protocol scheme "` + u.Scheme + `"`
	}
	return &modelclient.UnreachableError{Addr: addr, Reason: reason}
}

// atURLSurfaces runs raw through the outputs modelsetup builds itself and
// returns each by name: Apply's own loop (its error, progress lines and
// Recovery) after a config step whose url holds the '@'; modelsetup.Observe
// (which adds the pair and LiteLLM reads) of a stored, an entered and an
// env url, each pinged as written, its failure quoting the parsed host; and
// Plan.Format of the remote and native plans (through modelsetup's plan
// hook) and of the local plan (planLocal and its notes) built from the
// State that observed the stored url. The local plan's fixture has a
// wt-model binary on PATH and the pair set, so it plans; a refusal there is
// an error, never a silently missing surface. modelmode's copy covers the
// session-side surfaces.
func atURLSurfaces(t *testing.T, raw string) map[string]string {
	t.Helper()
	out := map[string]string{}
	pingErr := modelclientUnreachable(raw)

	f := apEnv(t)
	r, lines := apply(t, f, Plan{Plan: modelmode.Plan{Want: modelmode.Desired{Mode: modelclient.ModeRemote, URL: raw, TokenFile: plRemoteTok}, Steps: []Step{{Kind: StepConfig, Path: plCfgPath}}}})
	if r.Failed == nil || f.called("Config.Update") {
		t.Errorf("%q: Apply wrote config.toml (Failed %+v)", raw, r.Failed)
	}
	if r.Err == nil {
		t.Errorf("%q: Apply gave no error", raw)
	} else {
		out["Apply error"] = r.Err.Error()
	}
	out["Apply recovery"] = r.Recovery
	out["Apply lines"] = strings.Join(lines, "\n")

	// A stored url, pinged as written, on a host where the local plan can
	// be built: wt-model on PATH and the LiteLLM pair set.
	f = obsConfigured(t)
	f.configFile.Table.Mode, f.configFile.Table.URL = "remote", raw
	f.pingErr = pingErr
	f.paths["wt-model"] = atBinary
	f.pair.URL, f.pair.APIKey = atPairURL, obsFakeKey
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	out["stored: Server.URL"] = st.Server.URL
	out["stored: Server.Message"] = st.Server.Message
	out["stored: Config.Table.URL"] = st.Config.Table.URL
	out["stored: Problems"] = strings.Join(st.Config.Problems, "\n")
	for _, want := range []Desired{
		{Desired: modelmode.Desired{Mode: modelclient.ModeRemote, URL: "benign.test:9", PastedToken: plPasted, SaveUnchecked: true}},
		{Desired: modelmode.Desired{Mode: modelclient.ModeNative}},
		{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}},
	} {
		p, err := BuildPlan(st, want)
		if err != nil {
			t.Errorf("%q: the %s plan refused, so its Format is not checked: %v", raw, want.Mode, err)
			continue
		}
		got := strings.ReplaceAll(p.Format(), "benign.test:9", "")
		for _, fixed := range atPlanTexts {
			got = strings.ReplaceAll(got, fixed, "")
		}
		out["Format "+string(want.Mode)] = got
	}

	// An entered url with a token, its check failing.
	f = obsConfigured(t)
	f.pingErr = pingErr
	st = Observe(context.Background(), f.Env(), ObserveOptions{ObserveOptions: modelmode.ObserveOptions{CheckURL: raw, CheckToken: Secret("tok")}})
	out["entered: Server.URL"] = st.Server.URL
	out["entered: Server.Message"] = st.Server.Message

	// WT_MODEL_URL, its check failing.
	f = obsConfigured(t)
	f.configFile.Table.Mode, f.configFile.Table.URL = "remote", ""
	f.env["WT_MODEL_URL"] = raw
	f.pingErr = pingErr
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	out["env: Server.URL"] = st.Server.URL
	out["env: Server.Message"] = st.Server.Message
	return out
}

// TestNoPieceOfAnAtURLReachesAnyOutput is the property behind the rule "no
// parsing, no partial echo": for every hostile url holding an ASCII '@', no
// piece of it (two bytes or longer, split on url punctuation and white
// space; compared ignoring case and also percent-decoded, since a parser
// lowercases a scheme and decodes a host) appears in any output once the
// fixed placeholder and refusal sentences are taken out, however the url
// would parse. The fake ping fails the way modelclient does, quoting the
// parsed host, so a url that is pinged at all shows a piece here.
func TestNoPieceOfAnAtURLReachesAnyOutput(t *testing.T) {
	if len(urlruletest.HostileAtURLs()) < 60 {
		t.Fatalf("only %d hostile urls", len(urlruletest.HostileAtURLs()))
	}
	for _, raw := range urlruletest.HostileAtURLs() {
		if !strings.Contains(raw, "@") {
			t.Fatalf("hostile url %q has no '@'", raw)
		}
		for name, got := range atURLSurfaces(t, raw) {
			for _, fixed := range fixedURLTexts {
				got = strings.ReplaceAll(got, fixed, "")
			}
			lower := strings.ToLower(got)
		tokens:
			for _, tok := range urlruletest.CredTokens(raw) {
				forms := []string{tok}
				if dec, err := neturl.PathUnescape(tok); err == nil && dec != tok && len(dec) >= 2 {
					forms = append(forms, dec)
				}
				for _, form := range forms {
					if strings.Contains(lower, strings.ToLower(form)) {
						t.Errorf("%s for %q shows %q:\n%s", name, raw, form, got)
						break tokens
					}
				}
			}
		}
	}
}
