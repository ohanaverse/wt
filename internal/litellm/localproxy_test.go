package litellm

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dbEnv is a proxy environment with the normal host's database, plus extra.
func dbEnv(extra map[string]string) ProxyEnv {
	vars := map[string]string{"DATABASE_URL": "postgresql://u:pw@localhost:5432/litellm"}
	for k, v := range extra {
		vars[k] = v
	}
	return ProxyEnvOf("test", vars)
}

func checkBodyWith(t *testing.T, body string, env ProxyEnv) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return CheckProxyConfig(path, env)
}

// wantNamed asserts a refusal that names setting and quotes no value.
func wantNamed(t *testing.T, what string, err error, setting string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), setting) || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("%s: err = %v, want one naming %s and no value", what, err, setting)
	}
}

// TestCheckProxyConfigRefusesGlobals pins the module globals that send a
// request elsewhere or log it: api_base overrides a local route's own address,
// set_verbose prints requests, and the semantic tool filter embeds them.
func TestCheckProxyConfigRefusesGlobals(t *testing.T) {
	for _, body := range []string{
		"litellm_settings: {api_base: null, set_verbose: false, mcp_semantic_tool_filter: null}\n",
		"litellm_settings: {api_base: \"\", set_verbose: , mcp_semantic_tool_filter: {enabled: false, embedding_model: x}}\n",
		"litellm_settings: {mcp_semantic_tool_filter: {}}\nrouter_settings: {set_verbose: true}\n",
		"router_settings: {debug_level: DEBUG, set_verbose: false}\n",
	} {
		if err := checkBodyWith(t, body, dbEnv(nil)); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
	for setting, bodies := range map[string][]string{
		"litellm_settings.api_base":    {"api_base: http://SECRET", "api_base: os.environ/SECRET", "api_base: [SECRET]"},
		"litellm_settings.set_verbose": {"set_verbose: true", "set_verbose: True", `set_verbose: "false"`, "set_verbose: 1", "set_verbose: SECRET"},
		"litellm_settings.mcp_semantic_tool_filter": {
			"mcp_semantic_tool_filter: {enabled: true, embedding_model: SECRET}", "mcp_semantic_tool_filter: {enabled: SECRET}",
			"mcp_semantic_tool_filter: SECRET", "mcp_semantic_tool_filter: [SECRET]",
		},
	} {
		for _, b := range bodies {
			wantNamed(t, b, checkBodyWith(t, "litellm_settings:\n  "+b+"\n", dbEnv(nil)), setting)
		}
	}
	wantNamed(t, "router debug", checkBodyWith(t, "router_settings: {set_verbose: true, debug_level: DEBUG}\n", dbEnv(nil)), "router_settings.set_verbose")
}

// TestCheckProxyConfigRefusesDebugLogging pins every way debug logging, which
// prints prompts, is turned on: the variables as LiteLLM reads them, in the
// environment or config.yaml, and the command's flags.
func TestCheckProxyConfigRefusesDebugLogging(t *testing.T) {
	const quiet = "model_list: []\n"
	for name, values := range map[string][]string{
		"DEBUG":          {"", "0", "false", "False", "f", "no", "n", "off", " OFF "},
		"DETAILED_DEBUG": {"", "0", "false"},
		"LITELLM_LOG":    {"", "INFO", "ERROR", "warning"},
	} {
		for _, v := range values {
			if err := checkBodyWith(t, quiet, dbEnv(map[string]string{name: v})); err != nil {
				t.Errorf("%s=%q: %v", name, v, err)
			}
		}
	}
	for name, values := range map[string][]string{
		"DEBUG":          {"1", "true", "True", "t", "yes", "y", "on", "SECRET"},
		"DETAILED_DEBUG": {"1", "TRUE", "on"},
		"LITELLM_LOG":    {"DEBUG", "debug", "Debug"},
	} {
		for _, v := range values {
			wantNamed(t, name+"="+v, checkBodyWith(t, quiet, dbEnv(map[string]string{name: v})), name)
		}
	}
	if err := checkBodyWith(t, "environment_variables: {LITELLM_LOG: INFO}\n", dbEnv(nil)); err != nil {
		t.Errorf("LITELLM_LOG INFO in config: %v", err)
	}
	for _, v := range []string{"DEBUG", "debug", "os.environ/SECRET", "[SECRET]"} {
		wantNamed(t, v, checkBodyWith(t, "environment_variables: {LITELLM_LOG: "+v+"}\n", dbEnv(nil)), "environment_variables.LITELLM_LOG")
	}
	for flag, args := range map[string][]string{
		"--debug":          {"/bin/litellm", "--debug"},
		"--detailed_debug": {"/bin/sh", "-c", "exec litellm --port 4000 --detailed_debug;"},
	} {
		env := dbEnv(nil)
		env.args = args
		wantNamed(t, flag, checkBodyWith(t, quiet, env), flag)
	}
	env := dbEnv(nil)
	env.args = []string{"/bin/litellm", "--config", "/x/debug.yaml", "--port", "4000"}
	if err := checkBodyWith(t, quiet, env); err != nil {
		t.Errorf("the normal command: %v", err)
	}
}

// TestCheckProxyConfigDatabase pins that the database LiteLLM writes to must be
// one on this Mac, and that one wt cannot determine refuses: the local key
// needs a database, and the proxy stores request data in it.
func TestCheckProxyConfigDatabase(t *testing.T) {
	url := func(u string) string { return "general_settings: {database_url: \"" + u + "\"}\n" }
	env := func(vars map[string]string) ProxyEnv { return ProxyEnvOf("test", vars) }
	for _, u := range []string{
		"postgresql://u:pw@localhost:5432/litellm", "postgres://127.0.0.1/db", "postgresql://u@[::1]:5432/db",
		"postgresql://u@localhost/db?schema=x", "postgresql:///db?host=/var/run/postgresql", "postgresql://u@localhost/db?host=/tmp",
	} {
		if err := checkBodyWith(t, url(u), env(nil)); err != nil {
			t.Errorf("config %s: %v", u, err)
		}
		if err := checkBodyWith(t, "model_list: []\n", env(map[string]string{"DATABASE_URL": u})); err != nil {
			t.Errorf("env %s: %v", u, err)
		}
	}
	for _, u := range []string{
		"postgresql://u:pw@SECRET.example.com/db", "postgresql://u@192.168.1.5/db", "postgresql://u@localhost,SECRET/db",
		"postgresql://u@localhost/db?host=SECRET", "postgresql://u@localhost/db?hostaddr=10.0.0.1", "postgresql:///db?Host=/tmp",
		"postgresql:///db", "mysql://localhost/db", "host=localhost dbname=SECRET", "postgresql://u@localhost/db#SECRET",
	} {
		wantNamed(t, u, checkBodyWith(t, url(u), env(nil)), "general_settings.database_url")
		wantNamed(t, u, checkBodyWith(t, "model_list: []\n", env(map[string]string{"DATABASE_URL": u})), "DATABASE_URL")
	}
	const local = "postgresql://localhost/db"
	const remote = "postgresql://SECRET.example.com/db"
	for name, body := range map[string]string{
		"os.environ": "general_settings: {database_url: os.environ/MY_DB}\n",
		"parts":      "model_list: []\n",
	} {
		vars := map[string]string{"MY_DB": local}
		if name == "parts" {
			vars = map[string]string{"DATABASE_HOST": "localhost:5432", "DATABASE_USERNAME": "u", "DATABASE_NAME": "d"}
		}
		if err := checkBodyWith(t, body, env(vars)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, tc := range []struct {
		name, body, want string
		vars             map[string]string
	}{
		{"nothing", "model_list: []\n", "cannot be determined", nil},
		{"blank", "general_settings: {database_url: \"\"}\n", "cannot be determined", nil},
		{"unset reference", "general_settings: {database_url: os.environ/MY_DB}\n", "cannot be determined", map[string]string{"DATABASE_URL": local}},
		{"not a string", "general_settings: {database_url: [SECRET]}\n", "cannot be determined", nil},
		{"host alone", "model_list: []\n", "cannot be determined", map[string]string{"DATABASE_HOST": "localhost"}},
		{"secret manager", "general_settings: {key_management_system: aws_secret_manager}\n", "cannot be determined", map[string]string{"DATABASE_URL": local}},
		{"remote reference", "general_settings: {database_url: os.environ/MY_DB}\n", "general_settings.database_url", map[string]string{"MY_DB": remote}},
		{"remote parts", "model_list: []\n", "DATABASE_HOST", map[string]string{"DATABASE_HOST": "SECRET", "DATABASE_USERNAME": "u", "DATABASE_NAME": "d"}},
		{"remote direct", url(local), "DIRECT_URL", map[string]string{"DIRECT_URL": remote}},
		{"remote replica", url(local), "DATABASE_URL_READ_REPLICA", map[string]string{"DATABASE_URL_READ_REPLICA": remote}},
		{"remote env under a local config", url(local), "DATABASE_URL", map[string]string{"DATABASE_URL": remote}},
		{"config variable", url(local) + "environment_variables: {DATABASE_URL: \"" + remote + "\"}\n", "environment_variables.DATABASE_URL", nil},
		{"config variable reference", url(local) + "environment_variables: {DIRECT_URL: os.environ/SECRET}\n", "environment_variables.DIRECT_URL", nil},
		{"config host", url(local) + "environment_variables: {DATABASE_HOST: SECRET}\n", "environment_variables.DATABASE_HOST", nil},
		{"iam", url(local), "IAM_TOKEN_DB_AUTH", map[string]string{"IAM_TOKEN_DB_AUTH": "true"}},
		{"entra", url(local), "AZURE_POSTGRESQL_AUTH", map[string]string{"AZURE_POSTGRESQL_AUTH": "1"}},
		{"config iam", url(local) + "environment_variables: {IAM_TOKEN_DB_AUTH: \"True\"}\n", "environment_variables.IAM_TOKEN_DB_AUTH", nil},
	} {
		wantNamed(t, tc.name, checkBodyWith(t, tc.body, env(tc.vars)), tc.want)
	}
	// wt's own environment, standing in for an unreadable plist, does not say
	// which database the proxy uses.
	t.Setenv("DATABASE_URL", local)
	wantNamed(t, "ambient", checkBodyWith(t, "model_list: []\n", ProxyEnv{Source: "wt", ambient: true}), "cannot be determined")
	env2 := dbEnv(nil)
	env2.args = []string{"/bin/litellm", "--iam_token_db_auth"}
	wantNamed(t, "iam flag", checkBodyWith(t, url(local), env2), "--iam_token_db_auth")
}

// TestCheckProxyPort pins that the LaunchAgent wt checked is the proxy wt
// forwards to: its port and the url's must be known and equal.
func TestCheckProxyPort(t *testing.T) {
	for _, tc := range []struct {
		name, upstream string
		args           []string
		port           string
		ok             bool
	}{
		{"the normal host", "http://localhost:4000", []string{"/bin/litellm", "--config", "/x", "--port", "4000"}, "", true},
		{"joined", "http://127.0.0.1:4001", []string{"/bin/litellm", "--port=4001"}, "", true},
		{"the default", "http://localhost:4000", []string{"/bin/litellm"}, "", true},
		{"from PORT", "http://localhost:4005", []string{"/bin/litellm"}, "4005", true},
		{"the flag beats PORT", "http://localhost:4000", []string{"/bin/litellm", "--port", "4000"}, "4005", true},
		{"url default port", "http://localhost", []string{"/bin/litellm", "--port", "80"}, "", true},
		{"another port", "http://localhost:4000", []string{"/bin/litellm", "--port", "4001"}, "", false},
		{"the last one counts", "http://localhost:4000", []string{"/bin/litellm", "--port", "4000", "--port", "4001"}, "", false},
		{"not a number", "http://localhost:4000", []string{"/bin/litellm", "--port", "SECRET"}, "", false},
		{"odd PORT", "http://localhost:4000", []string{"/bin/litellm"}, "SECRET", false},
		{"a wrapper", "http://localhost:4000", []string{"/bin/sh", "-c", "exec litellm"}, "", false},
		{"no command", "http://localhost:4000", nil, "", false},
	} {
		u, err := url.Parse(tc.upstream)
		if err != nil {
			t.Fatal(err)
		}
		env := ProxyEnvOf("test", map[string]string{"PORT": tc.port})
		env.args = tc.args
		err = CheckProxyPort(u, env)
		if (err == nil) != tc.ok || (err != nil && (!strings.Contains(err.Error(), "port") || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "400"))) {
			t.Errorf("%s: err = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
	// A plist that cannot be read says nothing about the port.
	u, _ := url.Parse("http://localhost:4000")
	if CheckProxyPort(u, ProxyEnv{Source: "wt", ambient: true}) == nil {
		t.Error("an unread LaunchAgent is accepted")
	}
	writePlist(t, "<plist><dict><key>ProgramArguments</key><array><string>/bin/litellm</string><string>--port</string><string>4000</string></array></dict></plist>")
	if err := CheckProxyPort(u, realLoadProxyEnv()); err != nil {
		t.Errorf("a read plist: %v", err)
	}
}

// TestCheckProxyConfigRefusesPayloadPrinting pins the variable that makes
// LiteLLM print every prompt and answer whenever it is not empty, "0" and
// "false" included. A null in config.yaml reaches the proxy as "None".
func TestCheckProxyConfigRefusesPayloadPrinting(t *testing.T) {
	const name = "LITELLM_PRINT_STANDARD_LOGGING_PAYLOAD"
	const quiet = "model_list: []\n"
	if err := checkBodyWith(t, quiet, dbEnv(map[string]string{name: ""})); err != nil {
		t.Errorf("empty in env: %v", err)
	}
	for _, v := range []string{"1", "true", "0", "false", "off", " ", "SECRET"} {
		wantNamed(t, v, checkBodyWith(t, quiet, dbEnv(map[string]string{name: v})), name)
	}
	if err := checkBodyWith(t, "environment_variables: {"+name+": \"\"}\n", dbEnv(nil)); err != nil {
		t.Errorf("empty in config: %v", err)
	}
	for _, v := range []string{"", "null", "1", `"0"`, "false", "SECRET", "os.environ/SECRET", "[SECRET]", "[]", "{}"} {
		body := "environment_variables: {" + name + ": " + v + "}\n"
		wantNamed(t, body, checkBodyWith(t, body, dbEnv(nil)), "environment_variables."+name)
	}
}
