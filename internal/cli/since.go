package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// defaultSince is the window `wt usage` and `wt-model usage` report when
// --since is not given.
const defaultSince = time.Hour

// ParseSince reads a --since value: a Go duration (90m, 6h, 1.5h) or a whole
// number of days (2d), from modelapi.MinUsageSince to modelapi.MaxUsageSince;
// the empty string is one hour. Both usage commands share it so their error
// wording is identical (style guide M6).
//
// The day form is bounded on the integer before it is multiplied, so a huge
// N is refused instead of wrapping time.Duration back into range. A day count
// that does not fit an integer is "not a duration".
func ParseSince(s string) (time.Duration, error) {
	if s == "" {
		return defaultSince, nil
	}
	notDuration := fmt.Errorf("--since %q is not a duration (use 90m, 6h or 2d)", VisibleID(s))
	outside := fmt.Errorf("--since %q is outside 1m to 90d", VisibleID(s))

	if digits, ok := strings.CutSuffix(s, "d"); ok {
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			return 0, notDuration
		}
		n, err := strconv.ParseUint(digits, 10, 63)
		if err != nil {
			return 0, notDuration
		}
		const day = 24 * time.Hour
		if n == 0 || n > uint64(modelapi.MaxUsageSince/day) {
			return 0, outside
		}
		return time.Duration(n) * day, nil
	}

	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, notDuration
	}
	if d < modelapi.MinUsageSince || d > modelapi.MaxUsageSince {
		return 0, outside
	}
	return d, nil
}
