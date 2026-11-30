package scores

import "github.com/ohanaverse/local-ai-setup/wt/internal/identity"

// Joined is what joining one registry row to the scoring file gives.
type Joined struct {
	// Matched is true when the identity catalog knows the row.
	Matched bool
	// Identity is the catalog's entry; valid when Matched. It aliases the
	// catalog's Rows and Supersedes slices: read it, never change it.
	Identity identity.Entry
	// Entry is the scorer's entry for the identity; valid when Scored.
	Entry Entry
	// Scored is true when the file has an entry for the identity (the entry
	// itself may be a "-": see Entry.Scored).
	Scored bool
}

// Joiner joins one registry row, named by provider id and model name, to its
// identity and score.
type Joiner func(providerID, modelName string) Joined

// NewJoiner joins rows through the catalog and then the index, on
// identity_name alone: a row the catalog resolves takes the entry of its
// identity, whatever build it is. A file entry for an identity the catalog
// lacks is never reached (only identities the catalog resolved are looked up).
// A nil catalog matches nothing; an empty index scores nothing.
func NewJoiner(cat *identity.Catalog, ix Index) Joiner {
	if cat == nil {
		return func(string, string) Joined { return Joined{} }
	}
	return func(providerID, modelName string) Joined {
		id, ok := cat.Resolve(providerID, modelName)
		if !ok {
			return Joined{}
		}
		e, scored := ix.Lookup(id.Name)
		return Joined{Matched: true, Identity: id, Entry: e, Scored: scored}
	}
}
