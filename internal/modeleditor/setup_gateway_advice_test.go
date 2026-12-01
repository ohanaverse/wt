package modeleditor

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
)

// TestGatewayRestartAdviceFollowsMode pins the Setup tab's restart advice
// after the [gateway] switch: R (and wt-model restart) is named only in local
// mode, where the key works; remote and native modes are told the command to
// run on the host and never a key, a launchctl recipe or bootout/bootstrap. It
// guards the wording against a regression to the pre-restart-command advice.
func TestGatewayRestartAdviceFollowsMode(t *testing.T) {
	for name, got := range map[string]string{
		"status": gatewayRestartText(modelmode.ModeLocal), "row": gatewayRestartAfter(modelmode.ModeLocal), "prompt": gatewayRestartPrompt(modelmode.ModeLocal),
	} {
		if !strings.Contains(got, "R") || !strings.Contains(got, "wt-model restart") {
			t.Errorf("local %s: %q lacks R and wt-model restart", name, got)
		}
		for _, bad := range []string{"x then s", "launchctl", "bootout", "bootstrap"} {
			if strings.Contains(got, bad) {
				t.Errorf("local %s: %q mentions %q", name, got, bad)
			}
		}
	}
	for _, mode := range []modelmode.Mode{modelmode.ModeRemote, modelmode.ModeNative} {
		for name, got := range map[string]string{
			"status": gatewayRestartText(mode), "row": gatewayRestartAfter(mode), "prompt": gatewayRestartPrompt(mode),
		} {
			if !strings.Contains(got, "wt-model restart") {
				t.Errorf("%s %s: %q must name wt-model restart", mode, name, got)
			}
			for _, bad := range []string{"press R", "R here", "x then s", "launchctl", "bootout", "bootstrap"} {
				if strings.Contains(got, bad) {
					t.Errorf("%s %s: %q must not mention %q", mode, name, got, bad)
				}
			}
		}
	}
}
