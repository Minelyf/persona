package osproc

import (
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRunnerCommandWindows(t *testing.T) {
	cmd := RunnerCommand("runner.exe", []string{"space argument", "--flag"}, "runner")
	if !reflect.DeepEqual(cmd.Args, []string{"runner.exe", "space argument", "--flag"}) {
		t.Fatalf("args: %q", cmd.Args)
	}
	want := uint32(windows.CREATE_BREAKAWAY_FROM_JOB | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW)
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags != want {
		t.Fatalf("attributes: %+v", cmd.SysProcAttr)
	}
}
