package main

import (
	"context"
	"io"
	"os/exec"
	"testing"
	"time"
)

func TestEventConsumerDrainsAfterCLIExit(t *testing.T) {
	useCLIStub(t, `printf 'final event\n'; printf 'final diagnostic\n' >&2`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, resolveLarkCliBin())
	stdout, stderr, stdin, err := startEventConsumer(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	defer stdout.Close()
	defer stderr.Close()
	// Force the adverse scheduling order without sleeps. Both small final
	// lines fit in their pipes before either reader gets a turn.
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []struct {
		r    io.Reader
		want string
	}{{stdout, "final event\n"}, {stderr, "final diagnostic\n"}} {
		got, err := io.ReadAll(io.LimitReader(stream.r, 128))
		if err != nil || string(got) != stream.want {
			t.Fatalf("after exit: got %q, %v, want %q", got, err, stream.want)
		}
	}
}

func TestEventConsumerSkipsOversizedLineAndContinues(t *testing.T) {
	useCLIStub(t, `
head -c 4194305 /dev/zero | tr '\0' 'x'
printf '\n'
printf '{"ok":false,"error":{"subtype":"failed_precondition"}}\n'
`)
	bot := newFeishuBot(nil, defaultExtConfig(), nil)
	bot.stopped = false
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if notSubscribed := bot.runEventConsumerOnce(ctx, "im.message.receive_v1"); !notSubscribed {
		t.Fatalf("consumer stopped before reading the following valid event (lastError=%q)", bot.Status().LastError)
	}
}
