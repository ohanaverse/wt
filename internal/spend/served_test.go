package spend

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestQueryServedParsesRows verifies the JSON document psql prints is decoded
// into one row per (requested group, served model) with every column, token
// sums past 32 bits and a last_seen read as the UTC instant the SQL formatted.
// These are the numbers `wt usage` shows beside each alias and model.
func TestQueryServedParsesRows(t *testing.T) {
	stubPsql(t, `[{"model_group":"alias/fast","model":"openai/qwen3.8","requests":5,"errors":1,"prompt_tokens":4294967294,"completion_tokens":3135,"spend":0.0085,"last_seen":"2026-11-29T00:45:12.062Z"},
 {"model_group":"ollama/gemma4:9b","model":"gemma4:9b","requests":4,"errors":0,"prompt_tokens":152,"completion_tokens":630,"spend":0,"last_seen":"2026-11-28T23:59:59.001Z"}]
`, "", 0)

	got, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
	if err != nil {
		t.Fatalf("QueryServed: %v", err)
	}
	want := []ServedRow{
		{ModelGroup: "alias/fast", Model: "openai/qwen3.8", Requests: 5, Errors: 1, PromptTokens: 4294967294, CompletionTokens: 3135, Spend: 0.0085,
			LastSeen: time.Date(2026, 11, 29, 0, 45, 12, 62e6, time.UTC)},
		{ModelGroup: "ollama/gemma4:9b", Model: "gemma4:9b", Requests: 4, PromptTokens: 152, CompletionTokens: 630,
			LastSeen: time.Date(2026, 11, 28, 23, 59, 59, 1e6, time.UTC)},
	}
	if !slices.EqualFunc(got, want, func(a, b ServedRow) bool {
		return a.ModelGroup == b.ModelGroup && a.Model == b.Model && a.Requests == b.Requests && a.Errors == b.Errors &&
			a.PromptTokens == b.PromptTokens && a.CompletionTokens == b.CompletionTokens && a.Spend == b.Spend &&
			a.LastSeen.Equal(b.LastSeen)
	}) {
		t.Errorf("rows = %+v\nwant %+v", got, want)
	}
	for _, r := range got {
		if r.LastSeen.Location() != time.UTC {
			t.Errorf("LastSeen location = %v, want UTC", r.LastSeen.Location())
		}
	}
}

// TestQueryServedEmptyWindowIsEmptySlice verifies a window with no traffic is
// a non-nil empty slice and no error: a payload list is "[]", never null, and
// a quiet proxy is a normal state.
func TestQueryServedEmptyWindowIsEmptySlice(t *testing.T) {
	stubPsql(t, "[]\n", "", 0)
	got, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("QueryServed = %#v, %v; want a non-nil empty slice and no error", got, err)
	}
}

// TestQueryServedKeepsOddIdsWhole verifies a group and a served model with
// characters a delimited format would choke on come back exactly as logged:
// the join in usagereport matches on the exact string.
func TestQueryServedKeepsOddIdsWhole(t *testing.T) {
	stubPsql(t, `[{"model_group":"alias/ünï \"q\"","model":"a|b, c","requests":1,"errors":0,"prompt_tokens":0,"completion_tokens":0,"spend":0,"last_seen":"2026-11-29T00:00:00.000Z"}]`, "", 0)
	got, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
	if err != nil || len(got) != 1 || got[0].ModelGroup != `alias/ünï "q"` || got[0].Model != "a|b, c" {
		t.Fatalf("QueryServed = %+v, %v; want the group and model unchanged", got, err)
	}
}

// TestQueryServedBadLastSeenIsAQueryError verifies a last_seen that is not
// RFC 3339 fails the whole row set with ErrQuery rather than showing a zero
// time as if it were real.
func TestQueryServedBadLastSeenIsAQueryError(t *testing.T) {
	stubPsql(t, `[{"model_group":"g","model":"m","requests":1,"errors":0,"prompt_tokens":0,"completion_tokens":0,"spend":0,"last_seen":"2026-11-29T00:45:12.062"}]`, "", 0)
	got, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
	if !errors.Is(err, ErrQuery) || got != nil {
		t.Fatalf("QueryServed = %+v, %v; want nil rows and ErrQuery", got, err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("err = %q, want one line", err)
	}
}

// TestServedSQL pins the statement itself, whole: grouped by the requested
// group and the served model (not model_id, whose subscription hash changes),
// nullable columns coalesced, errors counted as anything but a success, and
// last_seen formatted in the one layout time.RFC3339 reads, because a bare
// timestamp serialises with no zone.
func TestServedSQL(t *testing.T) {
	est := time.FixedZone("EST", -5*3600)
	got := servedSQL(winStart.In(est), winEnd.In(est))
	want := `SELECT coalesce(json_agg(t), '[]'::json) FROM (` +
		`SELECT coalesce(model_group, '') AS model_group, coalesce(model, '') AS model, ` +
		`count(*) AS requests, ` +
		`count(*) FILTER (WHERE coalesce(status, '') <> 'success') AS errors, ` +
		`coalesce(sum(prompt_tokens), 0) AS prompt_tokens, ` +
		`coalesce(sum(completion_tokens), 0) AS completion_tokens, ` +
		`coalesce(sum(spend), 0) AS spend, ` +
		`to_char(max("startTime"), 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"') AS last_seen ` +
		`FROM "LiteLLM_SpendLogs" ` +
		`WHERE "startTime" > timestamp '2026-09-07 12:00:00.000000' ` +
		`AND "startTime" <= timestamp '2026-10-07 12:00:00.000000' ` +
		`GROUP BY 1, 2 ORDER BY 1, 2) t`
	if got != want {
		t.Errorf("servedSQL =\n%s\nwant\n%s", got, want)
	}
}

// TestServedSQLWindowIsInWindow verifies the served statement cuts the window
// where InWindow does, as TestQuerySQLWindowIsInWindow holds for Query: the
// two queries must agree on which requests are in a window.
func TestServedSQLWindowIsInWindow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end time.Time
	}{
		{"whole microseconds", winStart, winEnd},
		{"nanosecond ends", winStart.Add(1234567 * time.Nanosecond), winEnd.Add(7654321 * time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bounds := sqlWindowBound.FindAllStringSubmatch(servedSQL(tc.start, tc.end), -1)
			if len(bounds) != 2 {
				t.Fatalf("the statement has %d \"startTime\" comparisons, want 2: %q", len(bounds), bounds)
			}
			type bound struct {
				keeps func(t, b time.Time) bool
				at    time.Time
			}
			var sql []bound
			for _, m := range bounds {
				keeps, ok := sqlCompare[m[1]]
				if !ok {
					t.Fatalf("unknown operator %q in %q", m[1], m[0])
				}
				at, err := time.Parse(timestampLayout, m[2])
				if err != nil {
					t.Fatalf("literal %q: %v", m[2], err)
				}
				sql = append(sql, bound{keeps, at})
			}
			us := time.Microsecond
			for _, edge := range []time.Time{tc.start, tc.end} {
				floor := edge.Truncate(us)
				for _, at := range []time.Time{floor.Add(-us), floor, floor.Add(us), floor.Add(2 * us)} {
					bySQL := sql[0].keeps(at, sql[0].at) && sql[1].keeps(at, sql[1].at)
					if want := InWindow(at, tc.start, tc.end); bySQL != want {
						t.Errorf("a request at %s: the SQL keeps it = %v, InWindow = %v", at.Format(time.RFC3339Nano), bySQL, want)
					}
				}
			}
		})
	}
}

// TestQueryServedInvocation pins how psql is run for the served query: the
// same flags and environment as Query, the served statement after -c, one run.
func TestQueryServedInvocation(t *testing.T) {
	call := stubPsql(t, "[]", "", 0)
	if _, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd); err != nil {
		t.Fatalf("QueryServed: %v", err)
	}
	want := []string{"-X", "-w", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-c", servedSQL(winStart, winEnd)}
	if call.bin != "/fake/psql" || !slices.Equal(call.args, want) {
		t.Errorf("ran %s %q\nwant /fake/psql %q", call.bin, call.args, want)
	}
	if got, want := libpqVars(call.env), []string{"PGCONNECT_TIMEOUT=3", "PGDATABASE=db", "PGHOST=h", "PGTZ=UTC"}; !slices.Equal(got, want) {
		t.Errorf("libpq variables = %q\nwant %q", got, want)
	}
	if call.n != 1 {
		t.Errorf("psql ran %d times, want 1", call.n)
	}
}

// TestQueryServedErrorMapping verifies the served query fails in the same
// typed, one-line shapes as Query: no psql, a refused connection (exit 2), a
// SQL error, a silent failure, and output that is not JSON.
func TestQueryServedErrorMapping(t *testing.T) {
	const refused = "psql: error: connection to server at \"127.0.0.1\", port 1 failed: Connection refused\n"
	cases := []struct {
		name           string
		stdout, stderr string
		exit           int
		want           error
		wantMsg        string
	}{
		{"connection refused", "", refused, 2, ErrUnreachable,
			"cannot reach the LiteLLM database at 127.0.0.1:1: Connection refused"},
		{"sql error", "", "ERROR:  relation \"LiteLLM_SpendLogs\" does not exist\n", 1, ErrQuery,
			`the spend query failed: ERROR:  relation "LiteLLM_SpendLogs" does not exist`},
		{"silent failure", "", "", 3, ErrQuery, "the spend query failed: psql exited with status 3"},
		{"not json", "NOTICE: hello\n", "", 0, ErrQuery, ""},
		{"empty output", "", "", 0, ErrQuery, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stubPsql(t, c.stdout, c.stderr, c.exit)
			got, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
			if !errors.Is(err, c.want) || got != nil {
				t.Fatalf("QueryServed = %v, %v; want nil and %v", got, err, c.want)
			}
			if c.wantMsg != "" && err.Error() != c.wantMsg {
				t.Errorf("err = %q\nwant  %q", err, c.wantMsg)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("err = %q, want one line", err)
			}
		})
	}

	t.Run("no psql", func(t *testing.T) {
		old := lookPath
		lookPath = func(string) (string, error) { return "", errors.New("not found") }
		t.Cleanup(func() { lookPath = old })
		_, err := QueryServed(context.Background(), "postgresql://h/db", winStart, winEnd)
		if !errors.Is(err, ErrNoPsql) {
			t.Fatalf("err = %v, want ErrNoPsql", err)
		}
	})

	t.Run("blank connection string", func(t *testing.T) {
		call := stubPsql(t, "[]", "", 0)
		for _, dsn := range []string{"", " ", "\t\n "} {
			if _, err := QueryServed(context.Background(), dsn, winStart, winEnd); !errors.Is(err, ErrNoConnectionString) {
				t.Errorf("QueryServed(%q) err = %v, want ErrNoConnectionString", dsn, err)
			}
		}
		if call.n != 0 {
			t.Errorf("psql ran %d times for a blank string, want 0", call.n)
		}
	})

	t.Run("a string psql cannot be handed", func(t *testing.T) {
		call := stubPsql(t, "[]", "", 0)
		_, err := QueryServed(context.Background(), "postgresql://FAKEuser:FAKEpa%zzword@db.example:5432/FAKEdb", winStart, winEnd)
		if !errors.Is(err, ErrConnectionString) || call.n != 0 {
			t.Errorf("err = %v after %d runs, want ErrConnectionString and no run", err, call.n)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		stubPsql(t, "", "", -1)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := QueryServed(ctx, "postgresql://h/db", winStart, winEnd)
		if !errors.Is(err, ErrQuery) || errors.Is(err, ErrUnreachable) {
			t.Fatalf("err = %v, want ErrQuery for a cancelled run", err)
		}
	})
}
