//go:build !windows

package noderunner

import (
	"os"

	"golang.org/x/sys/unix"
)

// redirectStderr also captures runtime diagnostics written straight to fd 2.
func redirectStderr(f *os.File) (func(), error) {
	saved, err := unix.Dup(2)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(saved)
	if err = unix.Dup2(int(f.Fd()), 2); err != nil {
		unix.Close(saved)
		return nil, err
	}
	return func() {
		_ = unix.Dup2(saved, 2)
		_ = unix.Close(saved)
	}, nil
}
