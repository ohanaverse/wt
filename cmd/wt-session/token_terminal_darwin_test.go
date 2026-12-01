//go:build darwin

package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"unsafe"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"golang.org/x/sys/unix"
)

// openImportPTY allocates a pseudo-terminal whose slave can be passed as a
// real --from-file path. The test keeps both ends open so an early refusal does
// not turn the queued input into a hang or an EOF.
func openImportPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCPTYGRANT, 0); errno != 0 {
		t.Fatalf("grant PTY: %v", errno)
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCPTYUNLK, 0); errno != 0 {
		t.Fatalf("unlock PTY: %v", errno)
	}
	var name [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		t.Fatalf("name PTY slave: %v", errno)
	}
	i := bytes.IndexByte(name[:], 0)
	if i < 0 {
		t.Fatal("PTY slave name is not NUL-terminated")
	}
	slave, err = os.OpenFile(string(name[:i]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, slave
}

// TestTokenImportRefusesATerminalFromFile pins the opened-file TTY guard:
// --from-file naming a real PTY refuses before consuming its queued input.
// Why: /dev/stdin, /dev/fd/0 and /dev/tty are real paths, and reopening one
// must not bypass the no-echo rule and leak a typed token into a transcript.
func TestTokenImportRefusesATerminalFromFile(t *testing.T) {
	_, tokPath, _ := importRig(t, impTok)
	before := mustRead(t, tokPath)
	master, slave := openImportPTY(t)
	input := []byte(impTok + "\n")
	wire := append([]byte(nil), input...)
	wire = append(wire, '\x04') // canonical EOF after the line, so old code finishes
	if n, err := master.Write(wire); err != nil || n != len(wire) {
		t.Fatalf("queue PTY input: n = %d, err = %v", n, err)
	}
	stubStdinTTY(t, false)
	root := rootCmdWith(testHooks())
	root.SetIn(failReader{t})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"token", "import", "--from-file", slave.Name()})
	err := root.Execute()
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--from-file path is a terminal") ||
		!strings.Contains(err.Error(), "wt token import < FILE") {
		t.Errorf("err = %v, want the opened-terminal refusal and both remedies", err)
	}
	if mustRead(t, tokPath) != before {
		t.Error("the opened-terminal refusal changed the token file")
	}
	// FIONREAD is Darwin's IOC_OUT-sized-int ioctl ('f', 127). It reports the
	// unread byte count without consuming the queue, including the Ctrl-D byte.
	const fionread = 0x4004667f
	queued, readErr := unix.IoctlGetInt(int(slave.Fd()), fionread)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if queued != len(wire) {
		t.Errorf("the importer consumed terminal input: %d of %d bytes remain", queued, len(wire))
	}
}
