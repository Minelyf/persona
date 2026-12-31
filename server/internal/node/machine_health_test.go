package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/sysmon"
)

// Pure HealthMonitor caching, disk-space reuse, path ordering, StartBlocking
// rules and HealthChanges rendering live in server/internal/node/machineops/health_test.go.
// These tests pin the *Node RPC refusal wiring.

var (
	outOfProcesses = proto.MachineProblem{Kind: proto.ProblemProcesses, Severity: proto.ProblemCritical, Used: 2666, Limit: 2666,
		Culprit: "Helper", CulpritCount: 900}
	lowDisk = proto.MachineProblem{Kind: proto.ProblemDisk, Severity: proto.ProblemWarning, Used: 99 << 30, Limit: 100 << 30,
		Mount: "/", Holds: []string{proto.DiskHoldsPersona, proto.DiskHoldsHome}}
)

// fakeHealth makes n read problems (and the start directory's disk problem, when disk is not empty) instead of the
// system, and counts the reads.
func fakeHealth(n *Node, problems []proto.MachineProblem, disk map[string]proto.MachineProblem) *int {
	reads := 0
	n.health.Read = func([]sysmon.HealthPath) ([]proto.MachineProblem, []proto.DiskSpace) { reads++; return problems, nil }
	n.health.ReadDisk = func(dir, _ string) (proto.MachineProblem, bool) { p, ok := disk[dir]; return p, ok }
	return &reads
}

// A start is refused, with the problem's numbers for the hub to word, when processes are at their limit; the node
// remembers the start's directory for the next samples.
func TestSessionStartRefusedOutOfProcesses(t *testing.T) {
	n, _ := testNode(t)
	fakeHealth(n, []proto.MachineProblem{lowDisk, outOfProcesses}, nil)
	cwd := t.TempDir()
	_, err := nodeCall(t, n, "session.start", map[string]any{"cwd": cwd, "prompt": "hello"})
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.MachineUnhealthy {
		t.Fatalf("want a %s refusal, got %v", proto.MachineUnhealthy, err)
	}
	var data map[string]any
	if json.Unmarshal(re.Data, &data) != nil || data["reason"] != string(proto.ProblemProcesses) || data["used"] != float64(2666) ||
		data["limit"] != float64(2666) || data["culprit"] != "Helper" || data["delivered"] != "none" {
		t.Fatalf("refusal data = %s", re.Data)
	}
	if !strings.Contains(re.Message, "2666") || !strings.Contains(re.Message, "Helper") {
		t.Fatalf("refusal words = %q", re.Message)
	}
	ws := n.health.WorkspaceDirs()
	if len(ws) != 1 || ws[0] != filepath.Clean(cwd) {
		t.Fatalf("workspaces = %q", ws)
	}
}

// startHealthRefusal returns nil when no problem blocks a start and wraps blocking problems in a coded rpc.Error.
func TestStartHealthRefusalCodedRPCError(t *testing.T) {
	ctx := context.Background()
	n, _ := testNode(t)
	fakeHealth(n, []proto.MachineProblem{lowDisk}, nil)
	if err := machineops.StartRefusal(ctx, n.health.StartBlocking(ctx, "/data/app", time.Now(), n.home, n.dir, n.logf)); err != nil {
		t.Fatalf("warnings must not refuse start: %v", err)
	}
	fakeHealth(n, []proto.MachineProblem{{Kind: proto.ProblemOpenFiles, Severity: proto.ProblemCritical, Used: 1010, Limit: 1024}}, nil)
	err := machineops.StartRefusal(ctx, n.health.StartBlocking(ctx, "", time.Now(), n.home, n.dir, n.logf))
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.MachineUnhealthy {
		t.Fatalf("expected coded refusal, got %v", err)
	}
	var data map[string]any
	if json.Unmarshal(re.Data, &data) != nil || data["reason"] != string(proto.ProblemOpenFiles) {
		t.Fatalf("refusal data = %s", re.Data)
	}
}
