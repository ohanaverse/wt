package tokenfile

import (
	"io/fs"
	"os"
	"path/filepath"
)

// HostName is the name of the host-only token: the file <dir>/host. Its
// grants are pinned (header mode and admin) from the file alone; no index row
// can change them and a malformed index never restricts it.
const HostName = "host"

// IsHost reports whether name is the host token's name.
func IsHost(name string) bool { return name == HostName }

// HostGrants are the grants the host token always has.
func HostGrants() Grants { return Grants{HeaderMode: true, Admin: true} }

// HostPath returns the token file the host should use: <dir>/host when that
// path exists in any form (a broken one is returned so Load reports it rather
// than silently falling back), else defaultFile. An empty dir gives
// defaultFile.
func HostPath(defaultFile, dir string) string {
	return HostPathFS(defaultFile, dir, os.Lstat)
}

// HostPathFS is HostPath with the Lstat passed in, for a caller that reads the
// disk through its own seam (modelsetup's and modelmode's FS). The rule is
// HostPath's, unchanged: one answer to "which token does the host use".
func HostPathFS(defaultFile, dir string, lstat func(string) (fs.FileInfo, error)) string {
	if dir == "" {
		return defaultFile
	}
	p := filepath.Join(dir, HostName)
	if _, err := lstat(p); err == nil {
		return p
	}
	return defaultFile
}
