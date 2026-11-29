package provider

import "testing"

// TestRouteModelPerProvider pins the LiteLLM `model` string each routed
// provider produces for a registry model name, including the fixed-model
// llamacpp row. The usage report matches logged model strings against these,
// so a change here moves which registry model a request is attributed to.
func TestRouteModelPerProvider(t *testing.T) {
	cases := []struct {
		provider, name, want string
	}{
		{"ollama", "glm-5.3-flash:cloud", "ollama_chat/glm-5.3-flash:cloud"},
		{"omlx", "Qwen3.6-27B-4bit", "openai/Qwen3.6-27B-4bit"},
		{"rec", "flint", "openai/flint"},
		{IDOpenRouter, "qwen/qwen3.8-flash", "openrouter/qwen/qwen3.8-flash"},
		{IDClaudeSubscription, "claude-sonnet-5-5", "anthropic/claude-sonnet-5-5"},
		{"llamacpp", "anything", "openai/local-model"},
	}
	for _, c := range cases {
		got, ok := RouteModelFor(c.provider, c.name)
		if !ok || got != c.want {
			t.Errorf("RouteModelFor(%q, %q) = %q, %v; want %q, true", c.provider, c.name, got, ok, c.want)
		}
	}
}

// TestRouteModelForRefusals pins the cases with no route string: a provider
// LiteLLM never serves (unknown or native), and a missing model name where the
// provider's string depends on it. The report treats these as "no match", so
// a guessed string would attribute traffic to the wrong model.
func TestRouteModelForRefusals(t *testing.T) {
	cases := []struct{ provider, name string }{
		{"no-such-provider", "x"},
		{"claude", "sonnet"},
		{"ollama", ""},
	}
	for _, c := range cases {
		if got, ok := RouteModelFor(c.provider, c.name); ok || got != "" {
			t.Errorf("RouteModelFor(%q, %q) = %q, %v; want \"\", false", c.provider, c.name, got, ok)
		}
	}
}

// TestRouteModelCoversEveryPolicy keeps a new provider row from shipping with
// no route string: every id in Policies() yields a non-empty string for a
// model name, and the one documented refusal (an empty name for a policy that
// is not FixedModel) is the only way to get none.
func TestRouteModelCoversEveryPolicy(t *testing.T) {
	for id, pol := range Policies() {
		got, ok := RouteModelFor(id, "some-model")
		if !ok || got == "" {
			t.Errorf("provider %q has a policy but RouteModelFor gives %q, %v", id, got, ok)
		}
		empty, ok := RouteModelFor(id, "")
		if pol.FixedModel && (!ok || empty == "") {
			t.Errorf("fixed-model provider %q refused an empty name: %q, %v", id, empty, ok)
		}
		if !pol.FixedModel && (ok || empty != "") {
			t.Errorf("provider %q gave %q, %v for an empty name; want a refusal", id, empty, ok)
		}
	}
}
