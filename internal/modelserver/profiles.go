package modelserver

import (
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/profilehome"
	"github.com/ohanaverse/wt/internal/profiles"
)

// profiles serves GET /control/v1/profiles: the two profile files as written,
// or what localProfiles leaves of them for a local-only token.
func (s *Server) profiles(w http.ResponseWriter, r *http.Request) {
	doc := modelapi.ProfileDoc{ProfilesVersion: modelapi.ProfilesVersion}
	if s.d.Profiles != nil {
		doc = s.d.Profiles()
	}
	if doc.ProfilesVersion == 0 {
		doc.ProfilesVersion = modelapi.ProfilesVersion
	}
	if doc.Problems == nil {
		doc.Problems = []string{}
	}
	if grantsOf(r.Context()).LocalOnly {
		doc = localProfiles(newProfileFilter(s.d.Config()), doc)
	}
	writeJSON(w, http.StatusOK, doc)
}

// localProfiles is doc for a local-only token. The files are written anew from
// the profiles it may see, so nothing else in them survives: comments, unknown
// keys, other profiles. A file that cannot be read or parsed is empty with a
// problem naming it, which tells a client not to cache it, and every problem
// has fixed wording: the host's quote the file.
func localProfiles(keep profileFilter, doc modelapi.ProfileDoc) modelapi.ProfileDoc {
	out := modelapi.ProfileDoc{ProfilesVersion: doc.ProfilesVersion, Problems: []string{}}
	for _, f := range []struct {
		name    string
		in, out *modelapi.ProfileFile
		filter  func(profileFilter, string) (string, error)
	}{
		{modelapi.ProfileAutoFile, &doc.Automatic, &out.Automatic, localAutoText},
		{modelapi.ProfileSlotsFile, &doc.Slots, &out.Slots, localSlotsText},
	} {
		prefix := modelapi.ProfileProblemPrefix(f.name)
		text, err := f.filter(keep, f.in.Text)
		unread := f.in.Text == "" && slices.ContainsFunc(doc.Problems, func(p string) bool { return strings.HasPrefix(p, prefix) })
		if err != nil || unread {
			out.Problems = append(out.Problems, prefix+" could not be read")
			continue
		}
		f.out.Text = text
	}
	if slices.ContainsFunc(doc.Problems, func(p string) bool { return strings.HasPrefix(p, lastGoodCopy) }) {
		out.Problems = append(out.Problems, lastGoodCopy+"a profile file could not be read")
	}
	return out
}

func localAutoText(keep profileFilter, text string) (string, error) {
	store, err := profiles.ParseStore([]byte(text))
	if err != nil {
		return "", err
	}
	kept := profiles.Store{Enabled: store.Enabled}
	for _, p := range store.Profiles {
		if p, ok := keep.Auto(p); ok {
			kept.Profiles = append(kept.Profiles, p)
		}
	}
	return profiles.EncodeStore(kept)
}

func localSlotsText(keep profileFilter, text string) (string, error) {
	store, err := profiles.ParseSlots([]byte(text))
	if err != nil {
		return "", err
	}
	return profiles.EncodeSlots(slices.DeleteFunc(store.Profiles, func(p profiles.SlotProfile) bool { return !keep.Slot(p) }))
}

// lastGoodCopy starts the problem that says a file is served from the last copy
// that could be read.
const lastGoodCopy = "serving the last good copy: "

// defaultProfiles is the default Deps.Profiles: profilehome.Read at each call,
// keeping the last good document when a read yields only problems (an
// unreadable file), like Config does for the registry.
func defaultProfiles() func() modelapi.ProfileDoc {
	var mu sync.Mutex
	var last *modelapi.ProfileDoc
	return func() modelapi.ProfileDoc {
		mu.Lock()
		defer mu.Unlock()
		d := profilehome.Read()
		doc := modelapi.ProfileDoc{
			ProfilesVersion: modelapi.ProfilesVersion,
			Automatic:       modelapi.ProfileFile{Text: d.Automatic},
			Slots:           modelapi.ProfileFile{Text: d.Slots},
			Problems:        append([]string{}, d.Problems...),
		}
		if last == nil {
			last = &doc
			return doc
		}
		// A file the host could not read (empty, with a problem naming it)
		// is served from the last good copy of that file, saying so and
		// why; the other file is served as read. last keeps what was read
		// well, so a note is never said twice.
		served := doc
		var whyKept, fell []string
		fall := func(file string, now *modelapi.ProfileFile, was modelapi.ProfileFile) {
			if now.Text != "" || was.Text == "" {
				return
			}
			prefix := modelapi.ProfileProblemPrefix(file)
			var why []string
			for _, p := range d.Problems {
				if strings.HasPrefix(p, prefix) {
					why = append(why, p)
				}
			}
			if len(why) == 0 {
				return
			}
			*now = was
			whyKept = append(whyKept, why...)
			fell = append(fell, prefix)
		}
		fall(modelapi.ProfileAutoFile, &served.Automatic, last.Automatic)
		fall(modelapi.ProfileSlotsFile, &served.Slots, last.Slots)
		if len(whyKept) > 0 {
			// The note carries what it replaces: a fallen-back file's own
			// problem is said once, inside it.
			served.Problems = slices.DeleteFunc(served.Problems, func(p string) bool {
				return slices.ContainsFunc(fell, func(pre string) bool { return strings.HasPrefix(p, pre) })
			})
			served.Problems = append(served.Problems, lastGoodCopy+strings.Join(whyKept, "; "))
			// Remember each file's text as served, so a file kept now stays
			// the last good one; the problems are this read's own.
			last = &modelapi.ProfileDoc{ProfilesVersion: doc.ProfilesVersion, Automatic: served.Automatic, Slots: served.Slots, Problems: doc.Problems}
			return served
		}
		last = &doc
		return doc
	}
}
