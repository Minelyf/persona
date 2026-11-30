package noderunner

import (
	"golang.org/x/sys/windows"
	"os"
)

func redirectStderr(f *os.File) (func(), error) {
	saved, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if err != nil {
		return nil, err
	}
	if err = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd())); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, saved) }, nil
}
