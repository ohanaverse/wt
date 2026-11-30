package scores

import (
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
)

const testCatalogText = `schema = 1
version = "2026-11-29.3"

[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
supersedes = ["qwen3.8-27b-old"]
checked_on = "2026-11-29"
evidence = "read 2026-11-29"

  [[identity.rows]]
  provider_id = "omlx"
  model_name = "Qwen3.8-27B-8bit"
  build = "8bit"

  [[identity.rows]]
  provider_id = "ollama"
  model_name = "qwen3.8:27b-mlx"

[[identity]]
identity_name = "glm-5.3"
identity_family = "glm-5.3"
checked_on = "2026-11-29"
evidence = "read 2026-11-29"

  [[identity.rows]]
  provider_id = "ollama"
  model_name = "glm-5.3:cloud"
`

// testCatalog is a two-identity catalog (one with a superseded name and two
// rows) the catalog rules and the joiner are tested against.
func testCatalog(t *testing.T) *identity.Catalog {
	t.Helper()
	cat, problems, err := identity.ParseShipped([]byte(testCatalogText))
	if err != nil || len(problems) != 0 {
		t.Fatalf("test catalog: err = %v, problems = %v", err, problems)
	}
	return &cat
}
