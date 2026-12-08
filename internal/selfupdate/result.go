package selfupdate

import (
	"errors"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

// Result turns RunCheckout's answer into the command's error: nil for code
// 0, the style guide's approval-missing lines for a missing or declined
// answer, and an exitcode.Error carrying code and err otherwise.
func Result(code int, err error) error {
	switch {
	case code == 0:
		return nil
	case errors.Is(err, ErrApprovalMissing):
		return cli.ApprovalMissing("--yes", "nothing was run")
	case errors.Is(err, ErrDeclined):
		return cli.Declined("nothing was run")
	}
	return exitcode.New(code, err, false)
}
