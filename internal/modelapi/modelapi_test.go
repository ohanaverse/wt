package modelapi

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestOldPingStillDecodes pins that a ping from a server that predates the
// build and epoch fields decodes with zero values, which is how a client
// recognizes an older server.
func TestOldPingStillDecodes(t *testing.T) {
	var p Ping
	if err := json.Unmarshal([]byte(`{"api_major":1,"schema":3,"server":"wt-model"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Version != "" || p.Commit != "" || p.Epoch != 0 {
		t.Errorf("old ping = %+v", p)
	}
}

// TestFixtureMatchesTypes checks that every member of the contract fixture
// docs/contracts/model-api.sample.json decodes strictly into its wire type and
// re-marshals to the same JSON. It matters because the fixture is the one
// document other-language clients and later tasks read: a renamed key, a
// dropped omitempty or an unknown field breaks the wire contract silently.
func TestFixtureMatchesTypes(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	members := map[string]any{
		"ping":                       &Ping{},
		"catalog":                    &Catalog{},
		"job":                        &JobStatus{},
		"jobs":                       &JobList{},
		"start_request":              &StartRequest{},
		"stop_request":               &StopRequest{},
		"session_register":           &SessionRegister{},
		"session_beat":               &SessionBeat{},
		"problem":                    &Problem{},
		"problem_in_use":             &Problem{},
		"candidates":                 &CandidateList{},
		"spend":                      &SpendReport{},
		"usage":                      &UsageReport{},
		"profiles":                   &ProfileDoc{},
		"error_spend_not_configured": &APIError{},
		"error_spend_unavailable":    &APIError{},

		"error_unauthorized":              &APIError{},
		"error_unknown_model":             &APIError{},
		"error_not_found":                 &APIError{},
		"error_method_not_allowed":        &APIError{},
		"error_forbidden_scope":           &APIError{},
		"gateway_error_unauthorized":      &GatewayError{},
		"gateway_error_proxy_unavailable": &GatewayError{},

		"gateway_error_subscription_off":         &GatewayError{},
		"gateway_error_subscription_insecure":    &GatewayError{},
		"gateway_error_subscription_no_login":    &GatewayError{},
		"gateway_error_subscription_token_scope": &GatewayError{},
		"gateway_error_local_only_refused":       &GatewayError{},
		"gateway_error_local_key_unavailable":    &GatewayError{},
	}
	if len(doc) != len(members) {
		t.Fatalf("fixture has %d members, want %d", len(doc), len(members))
	}
	for name, ptr := range members {
		member, ok := doc[name]
		if !ok {
			t.Fatalf("fixture lacks %q", name)
		}
		dec := json.NewDecoder(bytes.NewReader(member))
		dec.DisallowUnknownFields()
		if err := dec.Decode(ptr); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		again, err := json.Marshal(ptr)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal(member, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(again, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s does not round-trip:\nfixture: %s\nmarshal: %s", name, member, again)
		}
	}
}

// TestFixtureIsAtTheCurrentSchema pins that the fixture's ping and catalog
// say the schema this build speaks and that the catalog and the candidates
// answer carry the same scores status: a client built from the fixture must
// not learn a wire the server no longer sends (a retired key is refused by
// TestFixtureMatchesTypes' strict decode).
func TestFixtureIsAtTheCurrentSchema(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Ping       Ping          `json:"ping"`
		Catalog    Catalog       `json:"catalog"`
		Candidates CandidateList `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Ping.Schema != SchemaVersion || doc.Catalog.Schema != SchemaVersion {
		t.Errorf("fixture schemas = ping %d, catalog %d, want %d", doc.Ping.Schema, doc.Catalog.Schema, SchemaVersion)
	}
	if doc.Catalog.Scores.Scorer == "" || doc.Catalog.Scores.GeneratedAt == "" {
		t.Errorf("fixture catalog scores = %+v, want a scorer and a time", doc.Catalog.Scores)
	}
	if doc.Candidates.Scores != doc.Catalog.Scores {
		t.Errorf("fixture candidates scores = %+v, catalog scores = %+v", doc.Candidates.Scores, doc.Catalog.Scores)
	}
}

// TestUsageReportListsAreNeverNull marshals a report built from empty (non-nil)
// slices and checks every payload list is written as [] and none as null. It
// matters because the style guide (J-rules) promises clients a list is always
// an array, so a consumer never has to treat a missing list and an empty one
// differently.
func TestUsageReportListsAreNeverNull(t *testing.T) {
	rep := UsageReport{
		Version:     UsageVersion,
		UsageStatus: UsageStatusOK,
		Aliases:     []UsageAlias{{ID: "alias/a", Targets: []UsageTarget{}}},
		Models:      []UsageModel{{Model: "m", Via: []string{}}},
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{`"targets":[]`, `"via":[]`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	empty, err := json.Marshal(UsageReport{Aliases: []UsageAlias{}, Models: []UsageModel{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"aliases":[]`, `"models":[]`} {
		if !strings.Contains(string(empty), want) {
			t.Errorf("%s lacks %s", empty, want)
		}
	}
	if strings.Contains(got, "null") || strings.Contains(string(empty), "null") {
		t.Errorf("a list marshalled as null: %s / %s", got, empty)
	}
}

// TestEveryProblemCodeIsDocumented lists every Code* constant and asserts each
// is a unique lowercase snake_case string, and that the fixture's problem uses
// a listed code. It matters because clients switch on these strings, so a
// duplicate or oddly spelled code would make two failures indistinguishable.
func TestEveryProblemCodeIsDocumented(t *testing.T) {
	codes := map[string]string{
		"CodeOccupied":           CodeOccupied,
		"CodeOthers":             CodeOthers,
		"CodeOccupancyUnknown":   CodeOccupancyUnknown,
		"CodeStillFinishing":     CodeStillFinishing,
		"CodeInUse":              CodeInUse,
		"CodeStopped":            CodeStopped,
		"CodeFailed":             CodeFailed,
		"CodeCancelled":          CodeCancelled,
		"CodeUnknownModel":       CodeUnknownModel,
		"CodeBlocked":            CodeBlocked,
		"CodeForbiddenScope":     CodeForbiddenScope,
		"CodeBadRequest":         CodeBadRequest,
		"CodeUnauthorized":       CodeUnauthorized,
		"CodeNotFound":           CodeNotFound,
		"CodeMethodNotAllowed":   CodeMethodNotAllowed,
		"CodeUnknownJob":         CodeUnknownJob,
		"CodeUnknownSession":     CodeUnknownSession,
		"CodeProxyUnavailable":   CodeProxyUnavailable,
		"CodeSpendNotConfigured": CodeSpendNotConfigured,
		"CodeSpendUnavailable":   CodeSpendUnavailable,

		"CodeSubscriptionOff":        CodeSubscriptionOff,
		"CodeSubscriptionInsecure":   CodeSubscriptionInsecure,
		"CodeSubscriptionNoLogin":    CodeSubscriptionNoLogin,
		"CodeSubscriptionTokenScope": CodeSubscriptionTokenScope,
		"CodeLocalOnlyRefused":       CodeLocalOnlyRefused,
		"CodeLocalKeyUnavailable":    CodeLocalKeyUnavailable,
	}
	// The table must list every Code* constant the package declares.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "modelapi.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			for _, n := range spec.(*ast.ValueSpec).Names {
				if _, ok := codes[n.Name]; !ok && strings.HasPrefix(n.Name, "Code") {
					t.Errorf("constant %s is missing from the codes table in this test", n.Name)
				}
			}
		}
	}
	if len(codes) != len(ErrorCodes) {
		t.Errorf("ErrorCodes lists %d codes, the Code* constants are %d", len(ErrorCodes), len(codes))
	}
	for name, v := range codes {
		if !slices.Contains(ErrorCodes, v) {
			t.Errorf("%s is missing from ErrorCodes", name)
		}
	}
	snake := regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	seen := map[string]string{}
	for name, v := range codes {
		if !snake.MatchString(v) {
			t.Errorf("%s = %q is not lowercase snake_case", name, v)
		}
		if other, dup := seen[v]; dup {
			t.Errorf("%s and %s share the value %q", name, other, v)
		}
		seen[v] = name
	}
	raw, err := os.ReadFile("../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Problem Problem `json:"problem"`
		InUse   Problem `json:"problem_in_use"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Problem{doc.Problem, doc.InUse} {
		if _, ok := seen[p.Code]; !ok {
			t.Errorf("fixture problem code %q is not a Code* constant", p.Code)
		}
	}
	if doc.InUse.Code != CodeInUse || len(doc.InUse.Sessions) == 0 {
		t.Errorf("fixture problem_in_use = %+v, want code in_use with sessions", doc.InUse)
	}
}

// TestErrorSamplesUseConstants pins that the fixture's error samples carry the
// shared wording, the OpenAI-style types and codes from ErrorCodes.
func TestErrorSamplesUseConstants(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Unauthorized    APIError     `json:"error_unauthorized"`
		UnknownModel    APIError     `json:"error_unknown_model"`
		NotFound        APIError     `json:"error_not_found"`
		NotAllowed      APIError     `json:"error_method_not_allowed"`
		ForbiddenScope  APIError     `json:"error_forbidden_scope"`
		GwUnauth        GatewayError `json:"gateway_error_unauthorized"`
		GwUnavailable   GatewayError `json:"gateway_error_proxy_unavailable"`
		GwSubOff        GatewayError `json:"gateway_error_subscription_off"`
		GwSubInsecure   GatewayError `json:"gateway_error_subscription_insecure"`
		GwSubNoLogin    GatewayError `json:"gateway_error_subscription_no_login"`
		GwSubTokenScope GatewayError `json:"gateway_error_subscription_token_scope"`
		GwLocalOnly     GatewayError `json:"gateway_error_local_only_refused"`
		GwLocalKey      GatewayError `json:"gateway_error_local_key_unavailable"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Unauthorized.Error != (ErrorObject{Message: MsgUnauthorized, Code: CodeUnauthorized}) {
		t.Errorf("error_unauthorized = %+v", doc.Unauthorized)
	}
	if doc.UnknownModel.Error.Code != CodeUnknownModel || doc.UnknownModel.Error.Message == "" {
		t.Errorf("error_unknown_model = %+v", doc.UnknownModel)
	}
	if doc.NotFound.Error != (ErrorObject{Message: MsgNotFound, Code: CodeNotFound}) {
		t.Errorf("error_not_found = %+v", doc.NotFound)
	}
	if doc.NotAllowed.Error != (ErrorObject{Message: MsgMethodNotAllowed, Code: CodeMethodNotAllowed}) {
		t.Errorf("error_method_not_allowed = %+v", doc.NotAllowed)
	}
	if doc.ForbiddenScope.Error != (ErrorObject{Message: MsgForbiddenScope, Code: CodeForbiddenScope}) {
		t.Errorf("error_forbidden_scope = %+v", doc.ForbiddenScope)
	}
	if doc.GwUnauth.Error != (GatewayErrorObject{Message: MsgUnauthorized, Type: TypeAuthentication, Code: CodeUnauthorized}) {
		t.Errorf("gateway_error_unauthorized = %+v", doc.GwUnauth)
	}
	if doc.GwUnavailable.Error != (GatewayErrorObject{Message: MsgProxyUnavailable, Type: TypeAPI, Code: CodeProxyUnavailable}) {
		t.Errorf("gateway_error_proxy_unavailable = %+v", doc.GwUnavailable)
	}
	for name, got := range map[string]GatewayError{
		"gateway_error_subscription_off":         doc.GwSubOff,
		"gateway_error_subscription_insecure":    doc.GwSubInsecure,
		"gateway_error_subscription_no_login":    doc.GwSubNoLogin,
		"gateway_error_subscription_token_scope": doc.GwSubTokenScope,
	} {
		want := map[string]GatewayErrorObject{
			"gateway_error_subscription_off":         {Message: MsgSubscriptionOff, Type: TypePermission, Code: CodeSubscriptionOff},
			"gateway_error_subscription_insecure":    {Message: MsgSubscriptionInsecure, Type: TypePermission, Code: CodeSubscriptionInsecure},
			"gateway_error_subscription_no_login":    {Message: MsgSubscriptionNoLogin, Type: TypePermission, Code: CodeSubscriptionNoLogin},
			"gateway_error_subscription_token_scope": {Message: MsgSubscriptionTokenScope, Type: TypePermission, Code: CodeSubscriptionTokenScope},
		}[name]
		if got.Error != want {
			t.Errorf("%s = %+v, want %+v", name, got.Error, want)
		}
	}
	if doc.GwLocalOnly.Error != (GatewayErrorObject{Message: MsgLocalOnlyRefused + `field "fallbacks"`, Type: TypePermission, Code: CodeLocalOnlyRefused}) {
		t.Errorf("gateway_error_local_only_refused = %+v", doc.GwLocalOnly)
	}
	if doc.GwLocalKey.Error != (GatewayErrorObject{Message: MsgLocalKeyUnavailable, Type: TypeAPI, Code: CodeLocalKeyUnavailable}) {
		t.Errorf("gateway_error_local_key_unavailable = %+v", doc.GwLocalKey)
	}
	for _, c := range []string{CodeBadRequest, CodeUnauthorized, CodeNotFound, CodeMethodNotAllowed, CodeUnknownJob, CodeUnknownSession, CodeProxyUnavailable, CodeForbiddenScope,
		CodeSubscriptionOff, CodeSubscriptionInsecure, CodeSubscriptionNoLogin, CodeSubscriptionTokenScope, CodeLocalOnlyRefused, CodeLocalKeyUnavailable} {
		if !slices.Contains(ErrorCodes, c) {
			t.Errorf("%q missing from ErrorCodes", c)
		}
	}
	var e error = doc.Unauthorized.Err()
	if e.Error() != MsgUnauthorized {
		t.Errorf("Err() = %q", e)
	}
}

func TestStoppableIDs(t *testing.T) {
	got := StoppableIDs([]Resident{{ID: "a", Stoppable: true}, {ID: "b"}, {ID: "c", Stoppable: true}})
	if want := []string{"a", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("StoppableIDs = %v, want %v", got, want)
	}
	if got := StoppableIDs(nil); got != nil {
		t.Errorf("StoppableIDs(nil) = %v, want nil", got)
	}
}

func TestClampScore(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"short", "S39", 12, "S39"},
		{"cut at max runes", "abcdefghijklm", 12, "abcdefghijkl"},
		{"CJK counted in runes", "一二三四五六七八九十一二", 12, "一二三四五六七八九十一二"},
		{"CJK cut in runes", "一二三四五六七八九十一二三", 12, "一二三四五六七八九十一二"},
		{"control rune dropped", "S\x1b[31m9", 12, "S[31m9"},
		{"newline is a space", "a\nb", 12, "a b"},
		{"spaces collapse", "a   b", 12, "a b"},
		{"cut never leaves a trailing space", "line one line two", 5, "line"},
		{"max 0", "S39", 0, ""},
		{"max negative", "S39", -1, ""},
	}
	for _, c := range cases {
		if got := ClampScore(c.in, c.max); got != c.want {
			t.Errorf("%s: ClampScore(%q, %d) = %q, want %q", c.name, c.in, c.max, got, c.want)
		}
	}
}

// TestScoreFieldsOmitWhenEmptyAndScoresIsAlwaysPresent pins the optional score
// keys (absent when empty) and the one always-present key, scores.
func TestScoreFieldsOmitWhenEmptyAndScoresIsAlwaysPresent(t *testing.T) {
	b, err := json.Marshal(Row{ID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"identity_name", "identity_family", "score_display", "score_sort", "score_label", "score_summary", "score_rated", "score_inherited"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("empty Row carries %q: %s", k, b)
		}
	}
	for name, v := range map[string]any{"Catalog": Catalog{}, "CandidateList": CandidateList{}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"scores":{}`) {
			t.Errorf("%s lacks scores:{}: %s", name, b)
		}
	}
	zero := 0.0
	b, err = json.Marshal(Row{ID: "a", ScoreSort: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"score_sort":0`) {
		t.Errorf("score_sort 0 not marshalled: %s", b)
	}
}

// TestPingContractFixture pins the token_grants field of the ping: the
// fixture's ping carries it and decodes into TokenGrants, and an old ping body
// without it decodes with nil, which a controller reads as an older server.
func TestPingContractFixture(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Ping Ping `json:"ping"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if g := doc.Ping.TokenGrants; g == nil || !g.HeaderMode || !g.Admin {
		t.Errorf("fixture ping token_grants = %+v, want header_mode=true admin=true", g)
	}
	var old Ping
	if err := json.Unmarshal([]byte(`{"api_major":1,"schema":3,"server":"wt-model","epoch":1}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.TokenGrants != nil {
		t.Errorf("old ping token_grants = %+v, want nil", old.TokenGrants)
	}
}
