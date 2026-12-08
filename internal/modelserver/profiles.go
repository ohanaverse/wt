package modelserver

import (
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profilehome"
)

// profiles serves GET /control/v1/profiles: the two profile files as written.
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
	writeJSON(w, http.StatusOK, doc)
}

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
			served.Problems = append(served.Problems, "serving the last good copy: "+strings.Join(whyKept, "; "))
			// Remember each file's text as served, so a file kept now stays
			// the last good one; the problems are this read's own.
			last = &modelapi.ProfileDoc{ProfilesVersion: doc.ProfilesVersion, Automatic: served.Automatic, Slots: served.Slots, Problems: doc.Problems}
			return served
		}
		last = &doc
		return doc
	}
}
