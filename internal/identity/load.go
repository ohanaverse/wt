package identity

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// shippedData is the catalog wt-model ships; docs/contracts/identity-catalog.toml
// is a byte-identical mirror (a test pins them equal).
//
//go:embed data/identity.toml
var shippedData []byte

// Loaded is the catalog a command works with and what went wrong building it.
type Loaded struct {
	Catalog     Catalog
	OverlayPath string   // the overlay file looked at, "" when there is none
	Notes       []string // one line per problem, each prefixed "identity:"
}

// DefaultOverlayPath is the user overlay, <wt-model home>/identity.toml, or
// "" when there is no config home.
func DefaultOverlayPath() string {
	home := config.ModelHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, "identity.toml")
}

// Load reads the embedded catalog and merges the overlay file at overlayPath
// onto it ("" means no overlay). It never fails: whatever is wrong becomes a
// note, and a missing overlay file is no problem.
func Load(overlayPath string) Loaded {
	return loadFrom(shippedData, overlayPath)
}

func loadFrom(shippedBytes []byte, overlayPath string) Loaded {
	l := Loaded{OverlayPath: overlayPath}
	note := func(where string, err error) {
		l.Notes = append(l.Notes, fmt.Sprintf("identity: %s: %s", where, strings.TrimPrefix(err.Error(), "identity catalog: ")))
	}
	noteProblems := func(where string, ps []Problem) {
		for _, p := range ps {
			note(where, errors.New(describeProblem(p)))
		}
	}

	shipped, problems, err := ParseShipped(shippedBytes)
	if err != nil {
		note("shipped catalog", err)
		shipped = newCatalog("")
	}
	noteProblems("shipped catalog", problems)
	l.Catalog = shipped

	if overlayPath == "" {
		return l
	}
	where := "overlay " + overlayPath
	data, err := os.ReadFile(overlayPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			note(where, err)
		}
		return l
	}
	overlay, problems, err := ParseOverlay(data)
	if err != nil {
		note(where, err)
		return l
	}
	noteProblems(where, problems)
	merged, problems := Merge(shipped, overlay)
	noteProblems(where, problems)
	l.Catalog = merged
	return l
}

// NoIdentity reports the registry rows that are never a model of their own:
// every provider's "native" pass-through and claude's "opusplan" alias.
func NoIdentity(providerID, modelName string) bool {
	return modelName == "native" || (providerID == "claude" && modelName == "opusplan")
}
