package litellm

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// subscriptionFix4Hazards runs SubscriptionHazards over body with a clean
// environment, a no-op proxy and returns the hazards and warnings.
func subscriptionFix4Hazards(t *testing.T, body string) (hazards, warnings []string) {
	t.Helper()
	p := writeConfig(t, body)
	none := func(context.Context) ([]DeploymentInfo, error) { return nil, nil }
	h, w, err := SubscriptionHazards(t.Context(), p, ProxyEnvOf("test env", nil), none)
	if err != nil {
		t.Fatal(err)
	}
	return h, w
}

// TestSubscriptionHazardsUnreadableSettingsBlocks pins the repeated-merge
// counterpart to the per-key probes: when a settings block's resolution is
// read through repeated merge keys (wt's first source wins, the proxy's last),
// the specific probes are replaced by one hazard naming the block and the
// settings wt cannot vouch for, instead of staying silent about a key the
// winning source sets (or went null before). The blanket "merge keys" hazard
// fires alongside, as it does for any merge key anywhere.
func TestSubscriptionHazardsUnreadableSettingsBlocks(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string   // substring of the cannot-check hazard
		not  []string // substrings no hazard may carry (the per-key probes stayed off)
	}{
		{
			name: "general_settings azure key vault",
			body: "a: &a\n  use_azure_key_vault: null\nb: &b\n  use_azure_key_vault: true\ngeneral_settings:\n  <<: *a\n  <<: *b\n",
			want: "general_settings is read through repeated merge keys (<<), so wt cannot check key_management_system, use_azure_key_vault or use_google_kms",
			not:  []string{"sets general_settings.use_azure_key_vault"},
		},
		{
			name: "general_settings key management system",
			body: "a: &a\n  key_management_system: null\nb: &b\n  key_management_system: hashicorp_vault\ngeneral_settings:\n  <<: *a\n  <<: *b\n",
			want: "general_settings is read through repeated merge keys (<<), so wt cannot check key_management_system, use_azure_key_vault or use_google_kms",
			not:  []string{"sets general_settings.key_management_system", "hashicorp_vault"},
		},
		{
			name: "litellm_settings api_key",
			body: "a: &a\n  api_key: null\nb: &b\n  api_key: wtSENTINEL\nlitellm_settings:\n  <<: *a\n  <<: *b\n",
			want: "litellm_settings is read through repeated merge keys (<<), so wt cannot check api_base, api_key or anthropic_key",
			not:  []string{"sets litellm_settings.api_key", "wtSENTINEL"},
		},
		{
			name: "environment_variables",
			body: "a: &a\n  ANTHROPIC_API_KEY: null\nb: &b\n  ANTHROPIC_API_KEY: wtSENTINEL\nenvironment_variables:\n  <<: *a\n  <<: *b\n",
			want: "environment_variables is read through repeated merge keys (<<), so wt cannot check which variables it names",
			not:  []string{"names ANTHROPIC_API_KEY", "wtSENTINEL"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hazards, _ := subscriptionFix4Hazards(t, tc.body)
			found := slices.ContainsFunc(hazards, func(h string) bool { return strings.Contains(h, tc.want) })
			if !found {
				t.Errorf("hazards = %q; want one containing %q", hazards, tc.want)
			}
			for _, bad := range tc.not {
				for _, h := range hazards {
					if strings.Contains(h, bad) {
						t.Errorf("hazard %q names %q; the per-key probe must stay off when the block is unreadable", h, bad)
					}
				}
			}
		})
	}
}

// TestSubscriptionHazardsCannotCheckForwardHeaders pins the forward_client_headers
// arm of the same rule for both sections the probe covers: in an unreadable
// block the proxy's own answer is the master key question, so wt reports it
// cannot check instead of asserting either way from its first-source read.
func TestSubscriptionHazardsCannotCheckForwardHeaders(t *testing.T) {
	for _, section := range []string{"general_settings", "litellm_settings"} {
		t.Run(section, func(t *testing.T) {
			body := "a: &a\n  forward_client_headers_to_llm_api: true\nb: &b\n  num_retries: 2\n" +
				section + ":\n  <<: *a\n  <<: *b\n"
			hazards, _ := subscriptionFix4Hazards(t, body)
			want := section + " is read through repeated merge keys (<<), so wt cannot check forward_client_headers_to_llm_api in it"
			if !slices.ContainsFunc(hazards, func(h string) bool { return strings.Contains(h, want) }) {
				t.Errorf("hazards = %q; want one containing %q", hazards, want)
			}
			for _, h := range hazards {
				if strings.Contains(h, "turns on forward_client_headers_to_llm_api") {
					t.Errorf("hazard %q asserts a value wt cannot verify; want the cannot-check hazard only", h)
				}
			}
		})
	}
}

// TestSubscriptionHazardsCannotTellStorePrompts pins the warning variant: with
// the general_settings block unreadable, the store_prompts_in_spend_logs
// warning says wt cannot tell, and does not claim the setting is on.
func TestSubscriptionHazardsCannotTellStorePrompts(t *testing.T) {
	body := "a: &a\n  store_prompts_in_spend_logs: null\nb: &b\n  store_prompts_in_spend_logs: true\ngeneral_settings:\n  <<: *a\n  <<: *b\n"
	_, warnings := subscriptionFix4Hazards(t, body)
	want := "general_settings is read through repeated merge keys (<<), so wt cannot tell whether store_prompts_in_spend_logs is on"
	if !slices.Contains(warnings, want) {
		t.Errorf("warnings = %q; want %q", warnings, want)
	}
	for _, w := range warnings {
		if strings.Contains(w, "is on: the proxy keeps") {
			t.Errorf("warning %q claims the setting is on; wt cannot tell", w)
		}
	}
}

// TestSubscriptionHazardsSingleMergeStillProbes pins that the unreadable
// guards fire only on repeated merges: one merge (the #760 shape) is read
// the same by both loaders, so the per-key probes run as before and the
// cannot-check hazards stay away.
func TestSubscriptionHazardsSingleMergeStillProbes(t *testing.T) {
	body := "a: &a\n  api_key: wtSENTINEL\nlitellm_settings:\n  <<: *a\n"
	hazards, warnings := subscriptionFix4Hazards(t, body)
	if !slices.ContainsFunc(hazards, func(h string) bool { return strings.Contains(h, "config.yaml sets litellm_settings.api_key") }) {
		t.Errorf("hazards = %q; want the litellm_settings.api_key probe to fire on a single merge", hazards)
	}
	for _, h := range hazards {
		if strings.Contains(h, "cannot check") {
			t.Errorf("hazard %q fired for a single, unambiguous merge", h)
		}
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q; want none", warnings)
	}
}
