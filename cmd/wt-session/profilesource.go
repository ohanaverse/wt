package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// profileFetchTimeout bounds the one profile request of a command: a launch
// never waits longer than this on the model server for its profiles.
const profileFetchTimeout = 2 * time.Second

// The origins of a profileSource.
const (
	originServer = "server" // the model server answered
	originCache  = "cache"  // the server did not; the last copy fetched from it
	originLocal  = "local"  // this machine's files: native mode, no server configured, or a server too old to serve profiles
	originNone   = "none"   // no server answer and no copy of its: unprofiled
)

// Why a session has no fresh copy of the server's profiles (the cache and
// none origins): each needs a different fix, so the notes and the origin line
// tell them apart.
const (
	whyNoAnswer  = "no-answer"  // the server did not answer: try again later
	whyBadAnswer = "bad-answer" // it answered with something this wt cannot use: a newer document, skew, a refused token
	whySetting   = "setting"    // the server setting itself cannot be used: fix config.toml or the environment
)

// profileSource is where a command's profiles came from: the raw text of
// profiles.toml (Auto) and slot-profiles.toml (Slots), the origin, whether it
// is a stale copy, why there is no fresh copy (Why, for the cache and none
// origins), and the notes said about it (printed once, when the source is
// first read).
type profileSource struct {
	Auto, Slots []byte
	Origin      string // "server" | "cache" | "local" | "none"
	Stale       bool
	Why         string // whyNoAnswer | whyBadAnswer | whySetting; "" for server and local
	Notes       []string
	// autoErr and slotsErr are a local file's read error (not a missing
	// file, which is empty text): the state reports it as that file's load
	// error, as profiles.Load and LoadSlots did.
	autoErr, slotsErr error
}

// profileSource is the command's one read of its profiles, memoized: with a
// model server configured, one request (profileFetchTimeout) and the server's
// copy, which is then cached for that server; when the server does not
// answer, answers with something this wt cannot use (skew, a refused token,
// a profiles_version other than the one it reads) or its setting cannot be
// used, the cached copy of that same server, stale, else none; a server
// older than the endpoint (404) means this machine's files, read once; native
// mode (or no mode chosen at all) reads this machine's files as before. No
// other case reads them. The notes go to stderr once, here.
func (a *app) profileSource(ctx context.Context) profileSource {
	if a.profSrc != nil {
		return *a.profSrc
	}
	if ctx == nil {
		ctx = context.Background()
	}
	src := a.readProfileSource(ctx)
	a.profSrc = &src
	for _, n := range src.Notes {
		fmt.Fprintln(osStderr, n)
	}
	return src
}

// readProfileSource is profileSource's uncached read.
func (a *app) readProfileSource(ctx context.Context) profileSource {
	ms, err := a.buildModels(launchStill)
	if err != nil {
		if modelclient.IsNativeMode(err) || modelclient.IsModeUnset(err) {
			// Native mode, or no mode chosen at all: there is no server
			// whose copy could be the profiles, so this machine's files
			// are, as they were before the server held them. (A
			// model-driven launch on such a machine refuses on its own;
			// `wt profile list` still lists.)
			return localProfileSource()
		}
		// A server mode whose setting cannot be used (a missing token, a
		// bad url, an invalid WT_MODEL_MODE): the profiles are still the
		// server's, so the copy cached for the url the setting names,
		// else none. Never this machine's files.
		return cachedProfileSource(a.knownServerURL(), whySetting, errors.Unwrap(err))
	}
	fctx, cancel := context.WithTimeout(ctx, profileFetchTimeout)
	defer cancel()
	doc, ferr := ms.client.Profiles(fctx)
	if ferr != nil && modelclient.IsCode(ferr, modelapi.CodeNotFound) {
		src := localProfileSource()
		src.Notes = append(src.Notes, "wt: note: the model server cannot serve profiles (it predates them); using this machine's profile files")
		return src
	}
	if ferr != nil {
		why := whyBadAnswer
		if noAnswer(ferr) {
			why = whyNoAnswer
		}
		return cachedProfileSource(ms.ep.URL, why, ferr)
	}
	switch v := doc.ProfilesVersion; {
	case v > modelapi.ProfilesVersion:
		return cachedProfileSource(ms.ep.URL, whyBadAnswer, fmt.Errorf("profiles_version %d is newer than this wt reads, %d: update wt", v, modelapi.ProfilesVersion))
	case v != modelapi.ProfilesVersion:
		return cachedProfileSource(ms.ep.URL, whyBadAnswer, fmt.Errorf("profiles_version %d is not one this wt reads, %d", v, modelapi.ProfilesVersion))
	}
	src := profileSource{Auto: []byte(doc.Automatic.Text), Slots: []byte(doc.Slots.Text), Origin: originServer}
	// A document the host could not fully read is used but not cached: it
	// would replace a good cached copy with an empty or partial one.
	if !hasReadProblem(doc) {
		if werr := profiles.WriteCache(profiles.Cache{URL: ms.ep.URL, Automatic: doc.Automatic.Text, Slots: doc.Slots.Text}); werr != nil {
			src.Notes = append(src.Notes, fmt.Sprintf("wt: note: could not cache the model server's profiles: %v", werr))
		}
	}
	for _, p := range doc.Problems {
		src.Notes = append(src.Notes, "wt: warning: the model server's profiles: "+p)
	}
	if n := ignoredLocalFilesNote(); n != "" {
		src.Notes = append(src.Notes, n)
	}
	return src
}

// hasReadProblem reports whether doc carries a read problem for either file:
// a problem naming the file ("profiles.toml: ...", "slot-profiles.toml:
// ...", as the host words them) while that file's text is empty. A file the
// host could not read is served empty; one that does not parse keeps its
// text (and an empty file parses), so its problem is not a read problem.
func hasReadProblem(doc modelapi.ProfileDoc) bool {
	for _, p := range doc.Problems {
		switch {
		case strings.HasPrefix(p, modelapi.ProfileProblemPrefix(modelapi.ProfileAutoFile)) && doc.Automatic.Text == "":
			return true
		case strings.HasPrefix(p, modelapi.ProfileProblemPrefix(modelapi.ProfileSlotsFile)) && doc.Slots.Text == "":
			return true
		}
	}
	return false
}

// noAnswer reports whether err means the model server did not answer at all
// (nothing at its address, the connection lost, the time ran out), as
// opposed to an answer this wt could not use.
func noAnswer(err error) bool {
	var (
		unreachable *modelclient.UnreachableError
		lost        *modelclient.LostServerError
	)
	return errors.As(err, &unreachable) || errors.As(err, &lost) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// knownServerURL is the model server url a session's setting names (the
// environment's WT_MODEL_URL first, as the endpoint takes it), or "" when
// none is named. It keys the cache when the setting cannot be used as a
// whole.
func (a *app) knownServerURL() string {
	if v := os.Getenv("WT_MODEL_URL"); v != "" {
		return v
	}
	cfg, err := a.sessionCfg()
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.ModelServer().URL
}

// staleLead is what a note says happened, for each why.
var staleLead = map[string]string{
	whyNoAnswer:  "the model server did not answer for profiles",
	whyBadAnswer: "the model server answered, but not with profiles this wt can use",
	whySetting:   "the model server setting is not usable",
}

// cachedProfileSource is the fallback when the server at url gave no usable
// document (why, and the error that says so): its cached copy, stale, else no
// profiles at all. An empty url has no copy.
func cachedProfileSource(url, why string, cause error) profileSource {
	reason := "no reason given"
	if cause != nil {
		reason = cause.Error()
	}
	lead := staleLead[why]
	if url != "" {
		if c, ok := profiles.ReadCache(url); ok {
			return profileSource{Auto: []byte(c.Automatic), Slots: []byte(c.Slots), Origin: originCache, Stale: true, Why: why,
				Notes: []string{fmt.Sprintf("wt: note: %s (%s); using the copy fetched from it earlier (stale)", lead, reason)}}
		}
	}
	return profileSource{Origin: originNone, Why: why,
		Notes: []string{fmt.Sprintf("wt: warning: %s (%s) and no copy is cached; launching without profiles", lead, reason)}}
}

// ignoredLocalFilesNote is the one note for this machine's profile files
// while a model server serves profiles: it names (by path) only the files
// that exist, how they reach the host (copied there and imported with
// `wt-model profile import --from DIR`, or imported in place on the host
// itself) and that they can be removed once imported. "" when neither exists. Only a stat; neither file
// is read.
func ignoredLocalFilesNote() string {
	var present []string
	for _, p := range []string{profiles.Path(), profiles.SlotPath()} {
		if _, err := os.Stat(p); err == nil {
			present = append(present, p)
		}
	}
	switch len(present) {
	case 0:
		return ""
	case 1:
		return "wt: note: " + present[0] + " is ignored while a model server serves profiles; copy it to the model host and run 'wt-model profile import --from DIR' there (on the host itself, without --from), then it can be removed"
	}
	return "wt: note: " + present[0] + " and " + present[1] + " are ignored while a model server serves profiles; copy them to the model host and run 'wt-model profile import --from DIR' there (on the host itself, without --from), then they can be removed"
}

// localProfileSource reads this machine's two files. A missing file is empty
// text (what it always meant: profiles on, none defined; no slot rows); an
// unreadable one keeps its read error.
func localProfileSource() profileSource {
	src := profileSource{Origin: originLocal}
	src.Auto, src.autoErr = readLocalProfileFile(profiles.Path())
	src.Slots, src.slotsErr = readLocalProfileFile(profiles.SlotPath())
	return src
}

func readLocalProfileFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

// profilesOff is WT_PROFILES=off: the automatic profiles are switched off for
// this run (slot profiles are untouched).
func profilesOff() bool { return strings.EqualFold(strings.TrimSpace(os.Getenv("WT_PROFILES")), "off") }

// ensureProfiles fills the app's profile state from profileSource the first
// time a command needs it. newApp leaves it pending (profilesLazy); an app
// built as a literal holds whatever state it was given. A parse error names
// its file once, as where the text came from ("parse the model server's
// profiles.toml: ..."); a read error of this machine's file names its path.
func (a *app) ensureProfiles() {
	if !a.profilesLazy {
		return
	}
	a.profilesLazy = false
	src := a.profileSource(context.Background())
	a.profilesOrigin, a.profilesStale, a.profilesWhy = src.Origin, src.Stale, src.Why
	store, lerr := profiles.ParseStore(src.Auto)
	if lerr != nil {
		lerr = relabelParseErr(lerr, a.profileFile("profiles.toml"))
	}
	if src.autoErr != nil {
		lerr = src.autoErr
	}
	var verr error
	if lerr != nil {
		store = profiles.Store{}
	} else {
		verr = profiles.Validate(store, agentProfileMechanisms, agentRequiredMechanism)
	}
	if profilesOff() {
		store.Enabled = false
	}
	a.profiles, a.profilesLoadErr, a.profilesValidateErr = store, lerr, verr
	if src.slotsErr != nil {
		a.slotChecks, a.slotUnknown, a.slotLoadErr = nil, nil, src.slotsErr
	} else {
		a.slotChecks, a.slotUnknown, a.slotLoadErr = slotStateFrom(src.Slots)
		if a.slotLoadErr != nil {
			a.slotLoadErr = relabelParseErr(a.slotLoadErr, a.profileFile("slot-profiles.toml"))
		}
	}
}

// relabelParseErr words a profiles parse error ("parse <file>: <cause>", as
// profiles.ParseStore and ParseSlots return it) with label as the file, so
// it names where the text came from, once. Any other error is returned as it
// is.
func relabelParseErr(err error, label string) error {
	if cause := errors.Unwrap(err); cause != nil {
		return fmt.Errorf("parse %s: %w", label, cause)
	}
	return err
}

// slotStateFrom parses slot-profiles.toml's bytes and returns what the app
// keeps of it: the static checks (nil when there is no profile or the text
// did not parse), the unknown keys, and the parse error.
func slotStateFrom(data []byte) (checks []profiles.SlotCheck, unknown []string, err error) {
	store, err := profiles.ParseSlots(data)
	if err != nil {
		return nil, nil, err
	}
	if len(store.Profiles) > 0 {
		checks = profiles.ValidateSlots(store, agents.SlotDrivers())
	}
	return checks, store.Unknown, nil
}

// slotState is the app's slot-profile state (filled from profileSource on
// first use): the static checks, the unknown keys and the load error.
func (a *app) slotState() ([]profiles.SlotCheck, []string, error) {
	a.ensureProfiles()
	return a.slotChecks, a.slotUnknown, a.slotLoadErr
}

// profileFile names one of the two profile files for an error or a label:
// the plain name for this machine's file (or an app given its state
// directly), else where the text came from.
func (a *app) profileFile(name string) string {
	return profileFileFrom(a.profilesOrigin, name)
}

// profileFileFrom is profileFile for a source's origin.
func profileFileFrom(origin, name string) string {
	switch origin {
	case originServer:
		return "the model server's " + name
	case originCache:
		return "the cached copy of the model server's " + name
	}
	return name
}

// whyPhrase is how the origin line says why there is no fresh copy.
var whyPhrase = map[string]string{
	whyNoAnswer:  "the model server did not answer",
	whyBadAnswer: "the model server's answer could not be used",
	whySetting:   "the model server setting is not usable",
}

// profileOriginLine is the line `wt profile list|show` start with: where the
// profiles came from, with the stale label and its reason for the cached
// copy, and the reason for none. "" for an app given its state directly (no
// source read).
func (a *app) profileOriginLine() string {
	why := whyPhrase[a.profilesWhy]
	if why == "" {
		why = "no model server answered"
	}
	switch a.profilesOrigin {
	case originServer:
		return "profiles from: the model server"
	case originCache:
		return "profiles from: the cached copy of the model server's profiles (stale: " + why + ")"
	case originLocal:
		return "profiles from: this machine's files"
	case originNone:
		return "profiles from: none (" + why + " and no copy is cached)"
	}
	return ""
}
