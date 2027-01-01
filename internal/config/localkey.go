// The local key: a second LiteLLM key, whose metadata stops the proxy storing
// prompt bodies, kept in its own 0600 file in the wt-model home beside the
// main key (local_key_file in [litellm], litellm-local.key by default).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/wt/internal/tokenfile"
)

// defaultLocalKeyFile is the local key file's name when local_key_file is
// absent.
const defaultLocalKeyFile = "litellm-local.key"

// LocalProxyKey reads the local key. It is "" with no error only when there
// is no key file; a file tokenfile.Load refuses (loose, empty, unreadable), a
// home config.toml that cannot be read and a local_key_file naming the main
// key's file are errors. It never returns the main key in the local key's
// place.
func LocalProxyKey() (string, error) {
	home := ProxyHomePath()
	if home == "" {
		return "", nil
	}
	// No home directory: no key, and no place for the lock file.
	if _, err := os.Stat(filepath.Dir(home)); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	var key string
	err := WithFileLockShared(home+".lock", func() error {
		path, err := localKeyPath(home)
		if err != nil {
			return err
		}
		k, err := tokenfile.Load(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		key = k
		return nil
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

// LocalProxyKeyPath is the file the local key is read from and written to.
func LocalProxyKeyPath() (string, error) {
	home := ProxyHomePath()
	if home == "" {
		return "", errors.New("no config home (HOME and XDG_CONFIG_HOME are unset)")
	}
	return localKeyPath(home)
}

// SetLocalProxyKey writes the local key, mode 0600, under the lock SetProxy
// writes with. It writes only the key file: creating a [litellm] table in
// config.toml would end the legacy pair's fallback.
func SetLocalProxyKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("cannot store an empty local key")
	}
	home := ProxyHomePath()
	if home == "" {
		return errors.New("cannot store the local key: no config home (HOME and XDG_CONFIG_HOME are unset)")
	}
	return WithFileLock(home+".lock", func() error {
		path, err := localKeyPath(home)
		if err != nil {
			return err
		}
		target, err := writeTarget(path)
		if err != nil {
			return err
		}
		return WriteFileAtomic(target, []byte(key), 0o600)
	})
}

// localKeyPath resolves the local key's file from the home config.toml at
// home, and refuses one that is the main key's file. A dangling config.toml
// link is an error, not a home with the default name.
func localKeyPath(home string) (string, error) {
	target, err := writeTarget(home)
	if err != nil {
		return "", err
	}
	doc, _, err := decodeProxyHome(target)
	if err != nil {
		return "", err
	}
	var lit proxyHomeLitellm
	if doc.Litellm != nil {
		lit = *doc.Litellm
	}
	path, err := homeKeyPath("local_key_file", lit.LocalKeyFile, defaultLocalKeyFile)
	if err != nil {
		return "", err
	}
	main, err := proxyKeyPath(lit)
	if err != nil {
		return "", err
	}
	if sameFile(path, main) {
		return "", fmt.Errorf("local_key_file in %s names the main key's file %s; name another file", home, main)
	}
	return path, nil
}

// sameFile reports whether a and b are one file, by name or through links.
func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, xerr := os.Stat(a)
	y, yerr := os.Stat(b)
	return xerr == nil && yerr == nil && os.SameFile(x, y)
}
