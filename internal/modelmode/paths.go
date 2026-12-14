package modelmode

import "path/filepath"

// DefaultListen is the address the model server listens on by default.
const DefaultListen = "127.0.0.1:8787"

// DefaultLocalTokenPath is where the local plan creates the model server's
// token: <config home>/wt-model/server.token.
func DefaultLocalTokenPath(configHome string) string {
	return filepath.Join(configHome, "wt-model", "server.token")
}

// DefaultTokenDir is the directory of named client tokens a server started
// without --token-dir reads: <config home>/wt-model/tokens, the default
// cmd/wt-model's resolveTokenDir gives under the same home. The host-only
// token is the file host in it.
func DefaultTokenDir(configHome string) string {
	return filepath.Join(configHome, "wt-model", "tokens")
}

// ServeRecordPath is wt-model serve's runtime record under configHome:
// <config home>/wt-model/serve.json, where servestate.Default keeps it.
func ServeRecordPath(configHome string) string {
	return filepath.Join(configHome, "wt-model", "serve.json")
}

// RemoteTokenPath is the one file a pasted remote token is written to:
// <config home>/agent-wt/remote-model-server.token.
func RemoteTokenPath(configHome string) string {
	return filepath.Join(configHome, "agent-wt", "remote-model-server.token")
}
