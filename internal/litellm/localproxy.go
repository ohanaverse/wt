package litellm

// The rest of the local-only check of the proxy's setup: what it is started
// with, where its database is and which port it serves. Every doubt refuses,
// and no error quotes a value.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// names is every variable name set for the proxy, sorted.
func (e ProxyEnv) names() []string {
	var out []string
	if e.ambient {
		for _, kv := range os.Environ() {
			name, _, _ := strings.Cut(kv, "=")
			out = append(out, name)
		}
	} else {
		for name := range e.vars {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// value is name's value for the proxy, "" when unset.
func (e ProxyEnv) value(name string) string {
	v, _ := e.Lookup(name)
	return v
}

// flagOn reports whether click or LiteLLM would not read v as off. A value
// neither recognizably on nor off counts as on.
func flagOn(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "f", "no", "n", "off":
		return false
	}
	return true
}

// refusedFlags are the proxy's command flags a local-only request must not
// meet: debug logging prints prompts, and token auth puts the database in a
// cloud.
var refusedFlags = []string{"--debug", "--detailed_debug", "--iam_token_db_auth", "--azure_postgresql_auth"}

// checkCommand is an error when the LaunchAgent's command carries one of
// refusedFlags, as an argument or as a word of a shell's command line.
func checkCommand(env ProxyEnv) error {
	for _, arg := range env.args {
		for _, word := range strings.Fields(arg) {
			if word = strings.Trim(word, `"';&|()`); slices.Contains(refusedFlags, word) {
				return fmt.Errorf("litellm: the proxy's LaunchAgent starts it with %s", word)
			}
		}
	}
	return nil
}

// printPayloadEnv makes LiteLLM 1.116.0 print every prompt and answer when it
// is not empty, whatever it says (litellm_core_utils/litellm_logging.py).
const printPayloadEnv = "LITELLM_PRINT_STANDARD_LOGGING_PAYLOAD"

// checkNoDebug is an error when debug logging, which prints prompts, is on the
// way LiteLLM 1.116.0 reads it: LITELLM_LOG=DEBUG in any case
// (proxy/proxy_server.py), the click flags' DEBUG and DETAILED_DEBUG variables
// (proxy/proxy_cli.py), litellm_settings.set_verbose, and a router told to log
// at DEBUG. printPayloadEnv is one too. LITELLM_LOG and printPayloadEnv are
// read from env and from config.yaml's environment_variables. A null there
// counts only for printPayloadEnv, which the proxy sets to "None"; a null
// LITELLM_LOG is accepted.
func checkNoDebug(root *yaml.Node, env ProxyEnv) error {
	if v := setting(root, "environment_variables.LITELLM_LOG"); v != nil &&
		(v.Kind != yaml.ScalarNode || strings.EqualFold(strings.TrimSpace(v.Value), "debug") || strings.HasPrefix(v.Value, environRef)) {
		return errors.New("litellm: config.yaml sets environment_variables.LITELLM_LOG to debug logging, or to a value wt cannot check")
	}
	if strings.EqualFold(strings.TrimSpace(env.value("LITELLM_LOG")), "debug") {
		return fmt.Errorf("litellm: LITELLM_LOG in %s turns debug logging on", env.Source)
	}
	for _, name := range []string{"DEBUG", "DETAILED_DEBUG"} {
		if flagOn(env.value(name)) {
			return fmt.Errorf("litellm: %s in %s turns debug logging on", name, env.Source)
		}
	}
	if env.value(printPayloadEnv) != "" {
		return fmt.Errorf("litellm: %s in %s prints prompts", printPayloadEnv, env.Source)
	}
	if v := mapGet(mapGet(root, "environment_variables"), printPayloadEnv); v != nil &&
		(v.Kind != yaml.ScalarNode || isNull(v) || v.Value != "") {
		return fmt.Errorf("litellm: config.yaml sets environment_variables.%s, which prints prompts", printPayloadEnv)
	}
	if !offOrNull(mapGet(mapGet(root, "litellm_settings"), "set_verbose")) {
		return errors.New("litellm: config.yaml sets litellm_settings.set_verbose, which logs requests")
	}
	router := mapGet(root, "router_settings")
	if level := mapGet(router, "debug_level"); level != nil && strings.EqualFold(level.Value, "debug") && !offOrNull(mapGet(router, "set_verbose")) {
		return errors.New("litellm: config.yaml sets router_settings.set_verbose with debug_level DEBUG, which logs requests")
	}
	return nil
}

// setting is the config value at the dotted path under root, nil when it is
// absent or null.
func setting(root *yaml.Node, path string) *yaml.Node {
	v := root
	for _, key := range strings.Split(path, ".") {
		v = mapGet(v, key)
	}
	if v == nil || isNull(v) {
		return nil
	}
	return v
}

// offOrNull reports whether a config value is absent, null or false.
func offOrNull(v *yaml.Node) bool {
	return v == nil || isNull(v) || (v.Tag == "!!bool" && strings.EqualFold(v.Value, "false"))
}

// checkGlobals is an error when a litellm_settings global would send a
// request elsewhere: api_base replaces a route's own address for ollama_chat
// (llms/ollama/chat/transformation.py), and the MCP semantic tool filter, once
// enabled, sends the prompt to an embedding model.
func checkGlobals(root *yaml.Node) error {
	if v := setting(root, "litellm_settings.api_base"); v != nil && (v.Kind != yaml.ScalarNode || v.Value != "") {
		return errors.New("litellm: config.yaml sets litellm_settings.api_base, which replaces a local model's own address")
	}
	if v := setting(root, "litellm_settings.mcp_semantic_tool_filter"); v != nil {
		if v.Kind != yaml.MappingNode || !offOrNull(mapGet(v, "enabled")) {
			return errors.New("litellm: config.yaml enables litellm_settings.mcp_semantic_tool_filter, which sends prompts to an embedding model")
		}
	}
	return nil
}

// databaseEnvNames are the variables whose value is a database LiteLLM writes
// request data to or reads from.
var databaseEnvNames = []string{proxyDatabaseEnv, "DIRECT_URL", "DATABASE_URL_READ_REPLICA"}

var tokenAuthNames = []string{"IAM_TOKEN_DB_AUTH", "AZURE_POSTGRESQL_AUTH"}

var errDatabaseUnknown = errors.New("litellm: the database LiteLLM uses cannot be determined from config.yaml or the proxy's environment; local-only requests need one on this Mac, for the local key")

// checkLocalDatabase is an error unless every database the proxy could use is
// on this Mac and one of them is known. It answers for the proxy, so wt's own
// WT_LITELLM_DATABASE_URL and shell (DatabaseURL) do not count. It does not
// pick the winner among them: each one named must be local.
func checkLocalDatabase(root *yaml.Node, env ProxyEnv) error {
	remote := func(where string) error {
		return fmt.Errorf("litellm: %s does not name a database on this Mac", where)
	}
	// A secret manager can answer for any variable.
	managed := setting(root, "general_settings.key_management_system") != nil
	// Without the proxy's environment its variables are not known.
	readable := !env.ambient && !managed
	known := false

	n := setting(root, "general_settings.database_url")
	configured := n != nil
	if configured {
		var err error
		if known, err = configuredDatabase(n, env, readable); err != nil {
			return err
		}
	}
	for _, name := range databaseEnvNames {
		if v := strings.TrimSpace(env.value(name)); v != "" {
			if !localDatabaseURL(v) {
				return remote(name + " in " + env.Source)
			}
			known = known || (name == proxyDatabaseEnv && readable)
		}
	}
	// LiteLLM builds the url from the parts only when nothing else names one.
	if _, set := env.Lookup(proxyDatabaseEnv); !set && !configured && readable {
		if host := env.value("DATABASE_HOST"); host != "" && env.value("DATABASE_USERNAME") != "" && env.value("DATABASE_NAME") != "" {
			if !localDatabaseHost(host) {
				return remote("DATABASE_HOST in " + env.Source)
			}
			known = true
		}
	}
	for _, name := range tokenAuthNames {
		if flagOn(env.value(name)) {
			return fmt.Errorf("litellm: %s in %s puts the database in a cloud", name, env.Source)
		}
	}
	// config.yaml's environment_variables replace the process's own.
	vars := mapGet(root, "environment_variables")
	for _, name := range append(slices.Clone(databaseEnvNames), "DATABASE_HOST") {
		v := mapGet(vars, name)
		if v == nil || isNull(v) || (v.Kind == yaml.ScalarNode && v.Value == "") {
			continue
		}
		local := localDatabaseURL
		if name == "DATABASE_HOST" {
			local = localDatabaseHost
		}
		if v.Kind != yaml.ScalarNode || !local(strings.TrimSpace(v.Value)) {
			return remote("environment_variables." + name)
		}
	}
	for _, name := range tokenAuthNames {
		if v := mapGet(vars, name); v != nil && !isNull(v) && (v.Kind != yaml.ScalarNode || flagOn(v.Value)) {
			return fmt.Errorf("litellm: environment_variables.%s puts the database in a cloud", name)
		}
	}
	if !known {
		return errDatabaseUnknown
	}
	return nil
}

// configuredDatabase judges general_settings.database_url: known is true when
// it names a database on this Mac and false when it is blank. readable says
// whether env can answer for an os.environ/ reference.
func configuredDatabase(n *yaml.Node, env ProxyEnv, readable bool) (known bool, err error) {
	if n.Kind != yaml.ScalarNode {
		return false, errDatabaseUnknown
	}
	v := strings.TrimSpace(n.Value)
	if strings.HasPrefix(v, environRef) {
		if !readable {
			return false, errDatabaseUnknown
		}
		v = strings.TrimSpace(env.value(strings.ReplaceAll(v, environRef, "")))
		if v == "" {
			return false, errDatabaseUnknown
		}
	}
	if v == "" {
		return false, nil
	}
	if !localDatabaseURL(v) {
		return false, errors.New("litellm: general_settings.database_url does not name a database on this Mac")
	}
	return true, nil
}

// localDatabaseURL reports whether raw is a Postgres url whose every host is
// this Mac: a loopback address, or a unix socket named by ?host=.
func localDatabaseURL(raw string) bool {
	if strings.Contains(raw, "#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	socket := false
	for key, values := range query {
		// A host in the query replaces the url's own.
		if k := strings.ToLower(key); k != "host" && k != "hostaddr" {
			continue
		}
		for _, v := range values {
			switch {
			case strings.HasPrefix(v, "/"):
				socket = socket || key == "host"
			case !localDatabaseHost(v):
				return false
			}
		}
	}
	if u.Host == "" {
		return socket
	}
	return localDatabaseHost(u.Host)
}

// localDatabaseHost is LoopbackBase for a bare host, with or without a port.
func localDatabaseHost(host string) bool {
	if host == "::1" {
		return true
	}
	return !strings.ContainsAny(host, "/?#@") && LoopbackBase("http://"+host)
}

// CheckProxyPort is an error unless the LaunchAgent wt checked serves the port
// of upstream: otherwise another LiteLLM, whose command and environment were
// not checked, answers there. A LaunchAgent that cannot be read, or whose
// command does not show its port (a wrapper with no --port), refuses.
func CheckProxyPort(upstream *url.URL, env ProxyEnv) error {
	unknown := errors.New("litellm: the port the proxy's LaunchAgent serves cannot be determined (it needs a readable XML plist that runs litellm with --port)")
	if upstream == nil || env.ambient || len(env.args) == 0 {
		return unknown
	}
	want := upstream.Port()
	if want == "" {
		want = map[string]string{"http": "80", "https": "443"}[upstream.Scheme]
	}
	named, port := false, ""
	for i, a := range env.args {
		if v, ok := strings.CutPrefix(a, "--port="); ok {
			named, port = true, v
		} else if a == "--port" && i+1 < len(env.args) {
			named, port = true, env.args[i+1]
		}
	}
	if !named {
		if filepath.Base(env.args[0]) != "litellm" {
			return unknown
		}
		// click reads PORT, and listens on 4000 without it.
		if port = env.value("PORT"); port == "" {
			port = "4000"
		}
	}
	if _, err := strconv.Atoi(port); err != nil {
		return unknown
	}
	if port != want {
		return errors.New("litellm: the port the proxy's LaunchAgent serves is not the port of the LiteLLM url ([litellm] url)")
	}
	return nil
}
