// Package usagereport builds the usage report (modelapi.UsageReport): the
// registry's alias chains joined with LiteLLM's spend rows grouped by the
// requested model group and the served model. It works from the registry and
// the rows alone (no live state, no tiers, no secret), so `wt-model usage` can
// build it with serve stopped and the model server's /usage endpoint with the
// same code. Host side (an admin package session code may not link): its
// input rows are internal/spend's ServedRow, and it reads internal/litellm and
// internal/spend's error values to word the report's usage_status.
package usagereport

import (
	"errors"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// SlotAliasIDs are the aliases Claude Code's four model slots name, in the
// order the report lists them ahead of every other alias.
var SlotAliasIDs = []string{"alias/claude-fable", "alias/claude-opus", "alias/claude-sonnet", "alias/claude-haiku"}

// Names of the rows that have no served string of their own.
const (
	// noModel is a served model of "" under a named group.
	noModel = "(none)"
	// noGroup is the one model-table row every row with an empty model group
	// collapses into.
	noGroup = "(no model group)"
)

// Input is what Build joins. Rows are the spend rows of the window
// (AsOf - Since, AsOf]; Err is why they could not be read, and when it is set
// Rows is ignored.
type Input struct {
	Cfg   *config.Config
	AsOf  time.Time
	Since time.Duration
	Rows  []spend.ServedRow
	Err   error
}

// Build joins the registry's alias chains with the served rows. Every alias
// with the alias/ prefix gets a block (a redirect only when it has traffic),
// the slot aliases first; the model table regroups the same rows by served
// model. With Err set the chains still list, with zero counts, and Models is
// empty. Every list in the result is non-nil.
func Build(in Input) modelapi.UsageReport {
	cfg := in.Cfg
	if cfg == nil {
		cfg = &config.Config{}
	}
	status, reason := usageStatus(in.Err)
	rows := in.Rows
	if in.Err != nil {
		rows = nil
	}
	return modelapi.UsageReport{
		Version:      modelapi.UsageVersion,
		AsOf:         in.AsOf.UTC().Format(time.RFC3339),
		SinceSeconds: int64(in.Since / time.Second),
		UsageStatus:  status,
		UsageReason:  reason,
		Aliases:      aliasBlocks(cfg, rows),
		Models:       modelRows(cfg, rows),
	}
}

// usageStatus maps the read error to the report's status. A database nothing
// names is not_configured with no reason (its wrapped text can name host
// paths; each command words the detail through usageview.Problem, the host
// from this same error); any other failure is unavailable with
// the error's text, which internal/spend keeps free of the address.
func usageStatus(err error) (status, reason string) {
	switch {
	case err == nil:
		return modelapi.UsageStatusOK, ""
	case errors.Is(err, litellm.ErrNoDatabase), errors.Is(err, spend.ErrNoConnectionString):
		return modelapi.UsageNotConfigured, ""
	default:
		return modelapi.UsageUnavailable, err.Error()
	}
}

// tally is the counts of one or more served rows.
type tally struct {
	requests, errors, prompt, completion int64
	spend                                float64
	lastSeen                             time.Time
}

func (t *tally) add(r spend.ServedRow) {
	t.requests += r.Requests
	t.errors += r.Errors
	t.prompt += r.PromptTokens
	t.completion += r.CompletionTokens
	t.spend += r.Spend
	if r.LastSeen.After(t.lastSeen) {
		t.lastSeen = r.LastSeen
	}
}

// lastSeenText is the RFC 3339 UTC form of the latest row, "" when none had
// a time (never served).
func (t *tally) lastSeenText() string {
	if t.lastSeen.IsZero() {
		return ""
	}
	return t.lastSeen.UTC().Format(time.RFC3339)
}

// servedName is the name a row's served model shows under: the logged string,
// or noModel when the proxy logged none.
func servedName(model string) string {
	if model == "" {
		return noModel
	}
	return model
}
