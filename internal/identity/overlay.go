package identity

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// overlayHeader leads every overlay AddRow writes.
const overlayHeader = "# Written by `wt-model identity add`; it may be edited by hand.\n" +
	"# Comments are not kept when wt-model rewrites this file.\n"

// AddInput is one claim: this registry row is (a build of) this identity.
type AddInput struct {
	Name     string // identity_name, existing or new
	Family   string // identity_family; "" takes the existing family, or Name for a new identity
	Evidence string // why the row is this model; the date is appended
	Row      Row
	Now      time.Time // the date stamped into checked_on and the evidence
	// DryRun judges the claim exactly as a real call would and reports it in
	// the result (Changed, Created), but takes no lock and writes neither the
	// overlay nor a backup.
	DryRun bool
}

// AddResult says what AddRow did.
type AddResult struct {
	Path    string // the overlay file
	Backup  string // the copy of the file that was replaced, "" when none existed
	Changed bool   // false: the row was already in this identity, nothing was written (DryRun: nothing would be)
	Created bool   // a new identity, not just a new row
}

// overlayFile is the TOML shape AddRow writes: the schema, the version the
// file already carried (an overlay's is optional) and its entries.
type overlayFile struct {
	Schema   int     `toml:"schema"`
	Version  string  `toml:"version,omitempty"`
	Identity []Entry `toml:"identity"`
}

// AddRow records in as an entry of the overlay file at overlayPath. current
// is the catalog the caller loaded (shipped plus overlay); under the file
// lock AddRow reads the overlay afresh and judges the pair against current
// merged with it, so a concurrent add is seen and nothing is duplicated.
//
// A row already in the named identity changes nothing. A row another
// identity owns is an error naming it. A new row for an identity the shipped
// catalog (or the overlay) holds is added to an overlay entry that carries
// that identity's family and nothing else of its metadata. The previous
// overlay, when there was one, is copied to the wt-model home's backups
// first. Nothing is written for any error, or with in.DryRun.
func AddRow(overlayPath string, current *Catalog, in AddInput) (AddResult, error) {
	res := AddResult{Path: overlayPath}
	if overlayPath == "" {
		return res, errors.New("identity: there is no config home, so there is no overlay file to write")
	}
	if current == nil {
		current = &Catalog{}
	}
	if in.Now.IsZero() {
		in.Now = time.Now()
	}
	day := in.Now.Format("2006-01-02")
	if strings.TrimSpace(in.Evidence) == "" {
		return res, errors.New("identity: evidence is required: say why this row is this model")
	}
	// The same rules the parsers apply, checked before anything is touched so
	// a refusal leaves not even a lock file.
	probe := Entry{Name: in.Name, Family: familyOr(in), CheckedOn: day, Evidence: in.Evidence + " (added " + day + ")", Rows: []Row{in.Row}}
	if msg := new(Catalog).check(probe); msg != "" {
		return res, fmt.Errorf("identity: %s", msg)
	}

	withLock := config.WithFileLock
	if in.DryRun {
		// Reading only: no lock file, so a dry run leaves the directory as it was.
		withLock = func(_ string, fn func() error) error { return fn() }
	}
	err := withLock(overlayPath+".lock", func() error {
		var existing []Entry
		data, readErr := os.ReadFile(overlayPath)
		haveFile := readErr == nil
		var overlay Catalog
		switch {
		case haveFile:
			var problems []Problem
			var err error
			overlay, problems, err = ParseOverlay(data)
			if err != nil {
				return fmt.Errorf("%s is not readable, so it is left as it is: %w", overlayPath, err)
			}
			if len(problems) != 0 {
				// A rewrite re-encodes the file: whatever the parser skipped
				// (a dropped entry, an unknown key) would be lost.
				return fmt.Errorf("%s has a problem the parser skips (%s), so it is left as it is; fix it by hand first", overlayPath, describeProblem(problems[0]))
			}
			existing = overlay.Entries()
		case errors.Is(readErr, fs.ErrNotExist):
		default:
			return readErr
		}

		merged, _ := Merge(*current, overlay)
		if owner, ok := merged.Resolve(in.Row.ProviderID, in.Row.ModelName); ok {
			if owner.Name == in.Name {
				return nil
			}
			return fmt.Errorf("identity: %s/%s already belongs to identity %q", in.Row.ProviderID, in.Row.ModelName, owner.Name)
		}

		known, isKnown := merged.ByName(in.Name)
		if isKnown && known.Name != in.Name {
			return fmt.Errorf("identity: %q is a superseded name of identity %q; add the row there", in.Name, known.Name)
		}
		if isKnown && in.Family != "" && in.Family != known.Family {
			return fmt.Errorf("identity: identity %q has family %q, not %q", in.Name, known.Family, in.Family)
		}

		added := " (added " + day + ")"
		idx := -1
		for i := range existing {
			if existing[i].Name == in.Name {
				idx = i
			}
		}
		switch {
		case idx >= 0:
			e := &existing[idx]
			e.Rows = append(e.Rows, in.Row)
			e.Evidence += "; " + in.Evidence + added
			e.CheckedOn = day
		default:
			family := in.Family
			if isKnown {
				family = known.Family
			} else if family == "" {
				family = in.Name
			}
			existing = append(existing, Entry{
				Name: in.Name, Family: family, CheckedOn: day,
				Evidence: in.Evidence + added, Rows: []Row{in.Row},
			})
			res.Created = !isKnown
		}

		var buf bytes.Buffer
		buf.WriteString(overlayHeader)
		if err := toml.NewEncoder(&buf).Encode(overlayFile{Schema: Schema, Version: overlay.Version, Identity: existing}); err != nil {
			return err
		}
		// Refuse to write what the loader would not accept whole.
		next, problems, err := ParseOverlay(buf.Bytes())
		if err != nil {
			return fmt.Errorf("identity: the new overlay does not parse (nothing was written): %w", err)
		} else if len(problems) != 0 {
			return fmt.Errorf("identity: the new overlay is not valid (nothing was written): %s", describeProblem(problems[0]))
		}
		// And what the next load would not resolve: the merge can still drop
		// an overlay entry whole (a new identity one of whose rows another
		// identity owns), and the new row with it.
		after, mergeProblems := Merge(*current, next)
		if got, ok := after.Resolve(in.Row.ProviderID, in.Row.ModelName); !ok || got.Name != in.Name {
			why := "the merge does not keep it"
			for _, p := range mergeProblems {
				if p.Entry == in.Name {
					why = p.Msg
					break
				}
			}
			return fmt.Errorf("identity: %s/%s would not resolve to %q after this change (%s), so nothing was written; fix %s by hand first", in.Row.ProviderID, in.Row.ModelName, in.Name, why, overlayPath)
		}

		if in.DryRun {
			res.Changed = true
			return nil
		}
		if haveFile {
			backup, err := config.BackupHomeFile(overlayPath, in.Now)
			if err != nil {
				return fmt.Errorf("back up %s before changing it (nothing was written): %w", overlayPath, err)
			}
			res.Backup = backup
		}
		if err := config.WriteFileAtomic(overlayPath, buf.Bytes(), 0o644); err != nil {
			return err
		}
		res.Changed = true
		return nil
	})
	if err != nil {
		return AddResult{Path: overlayPath}, err
	}
	return res, nil
}

// describeProblem is p as one phrase: `entry "x": msg`, `entry #N: msg`, or
// the bare message for the file itself.
func describeProblem(p Problem) string {
	switch {
	case p.Entry == "":
		return p.Msg
	case strings.HasPrefix(p.Entry, "entry #"):
		return p.Entry + ": " + p.Msg
	default:
		return fmt.Sprintf("entry %q: %s", p.Entry, p.Msg)
	}
}

// familyOr is the family used to validate in before the catalog is known: the
// given one, else the name.
func familyOr(in AddInput) string {
	if in.Family != "" {
		return in.Family
	}
	return in.Name
}
