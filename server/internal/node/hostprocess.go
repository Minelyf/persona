package node

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/node/machineops/local/portscan"
)

// proc is the process projection several node domains read (herdr, agy, usage).
// The process table and listener enumeration rules themselves live in
// machineops/local/portscan.
type proc struct {
	ppid int
	tty  string
	cmd  string
}

// procChildren is each process's children, in pid order.
func procChildren(procs map[int]proc) map[int][]int {
	children := map[int][]int{}
	for pid, p := range procs {
		if p.ppid > 0 && p.ppid != pid {
			children[p.ppid] = append(children[p.ppid], pid)
		}
	}
	for _, c := range children {
		slices.Sort(c)
	}
	return children
}

type listener struct {
	pid  int
	port int
	addr string // what it is bound to: 127.0.0.1, 0.0.0.0, ::, ::1, a LAN address
	cmd  string
}

// listProcs enumerates processes through the portscan owner and projects them
// onto the shared node DTO used by the terminal and usage domains.
func listProcs(ctx context.Context) (map[int]proc, error) {
	procs, err := portscan.ListProcs(ctx, updateProcessArgv)
	if err != nil {
		return nil, err
	}
	out := make(map[int]proc, len(procs))
	for pid, p := range procs {
		out[pid] = proc{ppid: p.PPID(), tty: p.TTY(), cmd: p.Cmd()}
	}
	return out, nil
}

func lsofListeners(ctx context.Context, pids []int) ([]listener, error) {
	ls, err := portscan.LsofListeners(ctx, pids)
	if err != nil {
		return nil, err
	}
	return fromPortscanListeners(ls), nil
}

func procfsListeners(root string, pids []int) []listener {
	return fromPortscanListeners(portscan.ProcfsListeners(root, pids))
}

func fromPortscanListeners(in []portscan.Listener) []listener {
	out := make([]listener, 0, len(in))
	for _, l := range in {
		out = append(out, listener{pid: l.PID(), port: l.Port(), addr: l.Addr(), cmd: l.Cmd()})
	}
	return out
}
