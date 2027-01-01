// The y/N approval every write that needs consent asks for, over one of the
// host's confirm seams.
package main

import "github.com/ohanaverse/wt/internal/cli"

// approve asks question through ask and returns nil only on a yes. With no
// terminal it is cli.ApprovalMissing(flag, state); a "no" is
// cli.Declined(state); any other error of ask is returned as it is.
func approve(ask func(question string) (bool, error), question, flag, state string) error {
	ok, err := ask(question)
	if err != nil {
		return cli.NoTerminalRefusal(err, flag, state)
	}
	if !ok {
		return cli.Declined(state)
	}
	return nil
}
