package machineops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	local "github.com/nwverse/persona/server/internal/node/machineops/local"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestMachineProcessKillGuardrails(t *testing.T) {
	var killed []struct {
		pid int
		sig string
	}
	deps := NewProcessKillDepsWith(
		func(_ context.Context, pid int) (proto.MachineProcess, bool, string, error) {
			switch pid {
			case 99999:
				return proto.MachineProcess{}, true, "", nil
			case 500:
				return proto.MachineProcess{}, false, "unsupported os", nil
			}
			reason := map[int]string{100: "persona_ancestor", 200: "persona_node", 201: "persona_hub"}[pid]
			return proto.MachineProcess{PID: pid, Owned: pid != 400, Protected: reason != "", ProtectedReason: reason}, true, "", nil
		},
		func(pid int, sig string) error {
			killed = append(killed, struct {
				pid int
				sig string
			}{pid: pid, sig: sig})
			return nil
		},
	)
	expectRefusal := func(params, wantCode string) {
		t.Helper()
		_, err := ProcessKillCall(context.Background(), json.RawMessage(params), deps)
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != wantCode {
			t.Fatalf("kill(%s): got err=%v, want rpc code %q", params, err, wantCode)
		}
	}
	expectRefusal(`{"pid":302,"signal":"SIGHUP"}`, proto.CodeInvalidSignal)
	expectRefusal(`{"pid":1,"signal":"SIGTERM"}`, proto.CodeProcessProtected)
	expectRefusal(`{"pid":99999,"signal":"SIGTERM"}`, proto.CodeProcessNotFound)
	expectRefusal(`{"pid":400,"signal":"SIGTERM"}`, proto.CodeProcessNotOwned)
	expectRefusal(`{"pid":200,"signal":"SIGTERM"}`, proto.CodeProcessProtected)
	expectRefusal(`{"pid":100,"signal":"SIGTERM"}`, proto.CodeProcessProtected)
	expectRefusal(`{"pid":201,"signal":"SIGKILL"}`, proto.CodeProcessProtected)
	expectRefusal(`{"pid":500,"signal":"SIGTERM"}`, proto.CodeProcessUnsupported)
	if len(killed) != 0 {
		t.Fatalf("refused kills still sent signals: %+v", killed)
	}

	out, err := ProcessKillCall(context.Background(), json.RawMessage(`{"pid":300,"signal":"SIGTERM"}`), deps)
	if err != nil {
		t.Fatalf("allowed SIGTERM failed: %v", err)
	}
	if res := out.(proto.MachineProcessKillResult); !res.Sent || res.PID != 300 || res.Signal != "SIGTERM" {
		t.Fatalf("unexpected kill result: %+v", res)
	}
	out, err = ProcessKillCall(context.Background(), json.RawMessage(`{"pid":301,"signal":"SIGKILL"}`), deps)
	if err != nil {
		t.Fatalf("allowed SIGKILL failed: %v", err)
	}
	if res := out.(proto.MachineProcessKillResult); !res.Sent || res.PID != 301 || res.Signal != "SIGKILL" {
		t.Fatalf("unexpected kill result: %+v", res)
	}
	if len(killed) != 2 || killed[0].pid != 300 || killed[0].sig != "SIGTERM" || killed[1].pid != 301 || killed[1].sig != "SIGKILL" {
		t.Fatalf("unexpected sent signals: %+v", killed)
	}
}

type serviceCall struct {
	name string
	args []string
}

func newTestServiceRunner(goos string, uid func() int, run func(context.Context, int, string, ...string) ([]byte, bool, error)) (*local.ServiceController, *[][]serviceCall) {
	var calls [][]serviceCall
	runner := local.NewServiceController(
		local.WithGOOS(goos),
		local.WithUID(uid),
		local.WithLookPath(func(bin string) (string, error) { return "/usr/bin/" + bin, nil }),
		local.WithCommandRunner(func(ctx context.Context, maxBytes int, name string, args ...string) ([]byte, bool, error) {
			calls = append(calls, append([]serviceCall{{name: name}}, toServiceArgs(args)...))
			return run(ctx, maxBytes, name, args...)
		}),
	)
	return runner, &calls
}

func toServiceArgs(args []string) []serviceCall {
	out := make([]serviceCall, len(args))
	for i, a := range args {
		out[i] = serviceCall{name: a}
	}
	return out
}

func serviceError(t *testing.T, err error, wantCode string) {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != wantCode {
		t.Fatalf("err=%v, want code %q", err, wantCode)
	}
}

func TestMachineServiceActionGuardrailsAndExecution(t *testing.T) {
	var calls [][]string
	runner := local.NewServiceController(
		local.WithGOOS("linux"),
		local.WithLookPath(func(bin string) (string, error) { return "/usr/bin/" + bin, nil }),
		local.WithCommandRunner(func(_ context.Context, _ int, name string, args ...string) ([]byte, bool, error) {
			calls = append(calls, append([]string{name}, args...))
			if name == "docker" && len(args) > 0 && args[0] == "inspect" {
				if id := args[len(args)-1]; id == "112233445566" {
					return []byte("/persona-postgres\n"), false, nil
				}
				return []byte("/my-web\n"), false, nil
			}
			return []byte("ok\n"), false, nil
		}),
	)

	_, err := ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"systemd","id":"redis.service","action":"restart","confirmed":false}`), runner)
	serviceError(t, err, "bad_request")

	_, err = ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"systemd","id":"personad-node.service","action":"stop","confirmed":true}`), runner)
	serviceError(t, err, proto.CodeServiceProtected)

	_, err = ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"docker","id":"112233445566","action":"stop","confirmed":true}`), runner)
	serviceError(t, err, proto.CodeServiceProtected)
	if len(calls) != 1 || calls[0][0] != "docker" || calls[0][1] != "inspect" {
		t.Fatalf("expected only docker inspect call before refusal, got %#v", calls)
	}

	calls = nil
	raw, err := ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"systemd","id":"redis.service","action":"restart","confirmed":true}`), runner)
	if err != nil {
		t.Fatalf("redis restart error: %v", err)
	}
	res := raw.(proto.MachineServiceActionResult)
	if !res.OK || len(calls) != 1 || strings.Join(calls[0], " ") != "systemctl --user restart -- redis.service" {
		t.Fatalf("res=%#v calls=%#v", res, calls)
	}

	calls = nil
	raw, err = ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"docker","id":"abcdef123456","action":"restart","confirmed":true}`), runner)
	if err != nil {
		t.Fatalf("docker restart error: %v", err)
	}
	res = raw.(proto.MachineServiceActionResult)
	if !res.OK || len(calls) != 2 || strings.Join(calls[1], " ") != "docker restart -- abcdef123456" {
		t.Fatalf("res=%#v calls=%#v", res, calls)
	}
}

func TestMachineServiceLaunchdAction(t *testing.T) {
	var got []string
	runner := local.NewServiceController(
		local.WithGOOS("darwin"),
		local.WithUID(func() int { return 501 }),
		local.WithLookPath(func(bin string) (string, error) { return "/bin/" + bin, nil }),
		local.WithCommandRunner(func(_ context.Context, _ int, name string, args ...string) ([]byte, bool, error) {
			got = append([]string{name}, args...)
			return nil, false, nil
		}),
	)

	_, err := ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"launchd","id":"com.persona.node","action":"restart","confirmed":true}`), runner)
	serviceError(t, err, proto.CodeServiceProtected)

	_, err = ServiceActionCall(context.Background(),
		json.RawMessage(`{"kind":"launchd","id":"homebrew.mxcl.redis","action":"restart","confirmed":true}`), runner)
	if err != nil {
		t.Fatalf("launchd restart error: %v", err)
	}
	if strings.Join(got, " ") != "launchctl kickstart -k gui/501/homebrew.mxcl.redis" {
		t.Errorf("got %q", got)
	}
}

func TestMachineServiceDockerActionFailsClosedOnInspectFailure(t *testing.T) {
	run := func(run func(context.Context, int, string, ...string) ([]byte, bool, error)) (*local.ServiceController, *[][]string) {
		var calls [][]string
		runner := local.NewServiceController(
			local.WithGOOS("linux"),
			local.WithLookPath(func(bin string) (string, error) { return "/usr/bin/" + bin, nil }),
			local.WithCommandRunner(func(ctx context.Context, maxBytes int, name string, args ...string) ([]byte, bool, error) {
				calls = append(calls, append([]string{name}, args...))
				return run(ctx, maxBytes, name, args...)
			}),
		)
		return runner, &calls
	}

	t.Run("inspect error refuses action", func(t *testing.T) {
		runner, calls := run(func(_ context.Context, _ int, name string, args ...string) ([]byte, bool, error) {
			if name == "docker" && len(args) > 0 && args[0] == "inspect" {
				return []byte("Error response from daemon: busy\n"), false, errors.New("exit status 1")
			}
			return []byte("ok\n"), false, nil
		})
		_, err := ServiceActionCall(context.Background(),
			json.RawMessage(`{"kind":"docker","id":"112233445566","action":"stop","confirmed":true}`), runner)
		if err == nil {
			t.Fatal("expected error when docker inspect fails, got nil")
		}
		if !strings.Contains(err.Error(), "busy") {
			t.Fatalf("expected inspect error detail, got %v", err)
		}
		if len(*calls) != 1 || (*calls)[0][0] != "docker" || (*calls)[0][1] != "inspect" {
			t.Fatalf("docker action must not run after inspect error; calls=%#v", *calls)
		}
	})

	t.Run("inspect timeout returns timeout rpc error without acting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runner, calls := run(func(rctx context.Context, _ int, name string, args ...string) ([]byte, bool, error) {
			if name == "docker" && len(args) > 0 && args[0] == "inspect" {
				return nil, false, rctx.Err()
			}
			return []byte("ok\n"), false, nil
		})
		_, err := ServiceActionCall(ctx,
			json.RawMessage(`{"kind":"docker","id":"112233445566","action":"stop","confirmed":true}`), runner)
		serviceError(t, err, "timeout")
		if len(*calls) != 1 || (*calls)[0][0] != "docker" || (*calls)[0][1] != "inspect" {
			t.Fatalf("docker action must not run after inspect timeout; calls=%#v", *calls)
		}
	})

	for _, rawOut := range []string{"", "\n", "/\n"} {
		t.Run("empty inspect name refuses action", func(t *testing.T) {
			runner, calls := run(func(_ context.Context, _ int, name string, args ...string) ([]byte, bool, error) {
				if name == "docker" && len(args) > 0 && args[0] == "inspect" {
					return []byte(rawOut), false, nil
				}
				return []byte("ok\n"), false, nil
			})
			_, err := ServiceActionCall(context.Background(),
				json.RawMessage(`{"kind":"docker","id":"112233445566","action":"stop","confirmed":true}`), runner)
			if err == nil {
				t.Fatal("expected error when docker inspect returns empty name")
			}
			if len(*calls) != 1 || (*calls)[0][0] != "docker" || (*calls)[0][1] != "inspect" {
				t.Fatalf("docker action must not run when inspect output is %q; calls=%#v", rawOut, *calls)
			}
		})
	}
}
