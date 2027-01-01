// The local key's admin calls: a second proxy key whose metadata stops
// LiteLLM storing prompt bodies. A pass from CheckLocalKey means private
// prompts may be sent with the key, so anything it cannot establish fails.
// No error quotes an answer or a key.
package litellm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// LocalKeyAlias is the local key's key_alias. The proxy keeps aliases unique,
// so there is one such key at a time.
const LocalKeyAlias = "wt-model-local"

// storePromptsKey is the key metadata flag that, false, stops the proxy
// storing prompt bodies in its spend log.
const storePromptsKey = "store_prompts_in_spend_logs"

// CreateLocalKey makes the local key and returns it.
func (c *AdminClient) CreateLocalKey(ctx context.Context) (string, error) {
	status, body, err := c.do(ctx, http.MethodPost, "/key/generate", map[string]any{
		"key_alias": LocalKeyAlias, "metadata": map[string]any{storePromptsKey: false},
	}, adminBodyLimit)
	if err != nil {
		return "", fmt.Errorf("litellm: create local key: %w", err)
	}
	if status != http.StatusOK {
		if status == http.StatusBadRequest && strings.Contains(string(body), "already exists") {
			return "", fmt.Errorf("litellm: create local key: the proxy already has a key named %s", LocalKeyAlias)
		}
		if status == http.StatusInternalServerError {
			return "", errors.New("litellm: create local key: HTTP 500 (a key needs LiteLLM's database: does the proxy have a DATABASE_URL?)")
		}
		return "", fmt.Errorf("litellm: create local key: HTTP %d", status)
	}
	var resp struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.Key == "" {
		return "", errors.New("litellm: create local key: the proxy answered with no key")
	}
	return resp.Key, nil
}

// DeleteLocalKey deletes the proxy's key under LocalKeyAlias; none there (404)
// is nil.
func (c *AdminClient) DeleteLocalKey(ctx context.Context) error {
	status, _, err := c.do(ctx, http.MethodPost, "/key/delete",
		map[string]any{"key_aliases": []string{LocalKeyAlias}}, adminBodyLimit)
	if err != nil {
		return fmt.Errorf("litellm: delete local key: %w", err)
	}
	// What create --replace meets first on a proxy with no database.
	if status == http.StatusInternalServerError {
		return errors.New("litellm: delete local key: HTTP 500 (a key needs LiteLLM's database: does the proxy have a DATABASE_URL?)")
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("litellm: delete local key: HTTP %d", status)
	}
	return nil
}

// CheckLocalKey is nil only when the proxy knows key, its metadata flag is
// boolean false and it is not blocked, expired or deleted. It fails too for a
// key in a team, project or organization, one with aliases, router_settings or
// policies of its own, or whose metadata adds logging, guardrails or
// policies (any can send a prompt elsewhere) or sets disable_fallbacks false,
// which LiteLLM copies over the gateway's true. The main key never passes. The
// key is looked up by its sha256, so it stays out of the URL.
func (c *AdminClient) CheckLocalKey(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("litellm: check local key: there is no key")
	}
	if key == c.Key {
		return errors.New("litellm: check local key: it is the proxy's main key")
	}
	sum := sha256.Sum256([]byte(key))
	hash := hex.EncodeToString(sum[:])
	status, body, err := c.do(ctx, http.MethodGet, "/key/info?key="+hash, nil, adminBodyLimit)
	if err != nil {
		// The transport's error quotes the URL, and with it the hash.
		return fmt.Errorf("litellm: check local key: %w",
			&TransportError{msg: strings.ReplaceAll(err.Error(), hash, "[redacted]"), ctxErr: ctx.Err()})
	}
	if status == http.StatusNotFound {
		return errors.New("litellm: check local key: the proxy does not know the key")
	}
	if status != http.StatusOK {
		return fmt.Errorf("litellm: check local key: HTTP %d", status)
	}
	var resp struct {
		Info *struct {
			Metadata  map[string]any `json:"metadata"`
			Blocked   bool           `json:"blocked"`
			Expires   *string        `json:"expires"`
			Status    *string        `json:"status"`
			DeletedAt *string        `json:"deleted_at"`
			TeamID    string         `json:"team_id"`
			ProjectID string         `json:"project_id"`

			Aliases        any    `json:"aliases"`
			RouterSettings any    `json:"router_settings"`
			Policies       any    `json:"policies"`
			OrganizationID string `json:"organization_id"`
		} `json:"info"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.Info == nil {
		return errors.New("litellm: check local key: bad response")
	}
	info := resp.Info
	if store, ok := info.Metadata[storePromptsKey].(bool); !ok || store {
		return fmt.Errorf("litellm: check local key: its metadata does not set %s to false", storePromptsKey)
	}
	if info.TeamID != "" || info.ProjectID != "" {
		return errors.New("litellm: check local key: it is in a team or project, whose settings apply to it")
	}
	if info.OrganizationID != "" {
		return errors.New("litellm: check local key: it has an organization_id, whose settings apply to it")
	}
	// A new key has {} for the two objects and [] for policies.
	// In a fixed order: the server logs a refusal again when its reason changes.
	for _, object := range []struct {
		name string
		v    any
	}{{"aliases", info.Aliases}, {"router_settings", info.RouterSettings}} {
		if m, ok := object.v.(map[string]any); object.v != nil && (!ok || len(m) > 0) {
			return fmt.Errorf("litellm: check local key: it sets %s", object.name)
		}
	}
	if !noList(info.Policies) {
		return errors.New("litellm: check local key: it sets policies")
	}
	for _, name := range []string{"logging", "guardrails", "policies"} {
		if !noList(info.Metadata[name]) {
			return fmt.Errorf("litellm: check local key: its metadata sets %s", name)
		}
	}
	if info.Metadata["disable_fallbacks"] == false {
		return errors.New("litellm: check local key: its metadata turns fallbacks back on")
	}
	if info.Blocked {
		return errors.New("litellm: check local key: it is blocked")
	}
	// A deleted key is still answered, from the proxy's archive.
	if info.DeletedAt != nil || (info.Status != nil && *info.Status != "active") {
		return errors.New("litellm: check local key: the proxy does not report it as active")
	}
	if info.Expires != nil {
		at, ok := parseKeyTime(*info.Expires)
		if !ok {
			return errors.New("litellm: check local key: its expiry time cannot be read")
		}
		if !at.After(time.Now()) {
			return errors.New("litellm: check local key: it has expired")
		}
	}
	return nil
}

// noList reports whether v, a decoded JSON value, is absent, null or an empty
// list.
func noList(v any) bool {
	list, ok := v.([]any)
	return v == nil || (ok && len(list) == 0)
}

// parseKeyTime reads a key's timestamp; one with no zone is UTC, as the proxy
// takes it.
func parseKeyTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
