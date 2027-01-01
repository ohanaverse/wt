package agents

import (
	"os/exec"

	"github.com/ohanaverse/wt/internal/profiles"
)

// BuildSlotLaunchCmdGateway is BuildSlotLaunchCmdGatewayInfo for a test that
// needs only the command.
func BuildSlotLaunchCmdGateway(sl profiles.SlotLaunch, worktreePath string, yolo bool, gw Gateway, extraArgs []string) (*exec.Cmd, error) {
	cmd, _, err := BuildSlotLaunchCmdGatewayInfo(sl, worktreePath, yolo, gw, extraArgs)
	return cmd, err
}
