//go:build unix

package scores

import (
	"os"
	"syscall"
)

// openNoBlock opens path for reading without waiting: a named pipe swapped in
// after the stat would otherwise block the open until a writer appears, with
// the loader's mutex held. O_NONBLOCK changes nothing for a regular file, and
// the caller's Fstat refuses anything that is not one before the first read.
func openNoBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
