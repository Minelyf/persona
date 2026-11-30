package noderunner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/noderunner/runnerproto"
	"github.com/nwverse/persona/server/internal/osproc"
)

// Options is the host's private launch configuration. Construct it with NewOptions.
type Options struct {
	dataDir, conv, binaryVersion string
	command                      []string
	orphanTimeout                time.Duration
}

func NewOptions(dataDir, conv, version string, command []string) Options {
	return Options{dataDir: dataDir, conv: conv, binaryVersion: version, command: append([]string(nil), command...)}
}

// WithOrphanTimeout customizes the idle-only orphan hook for the host owner.
func (o Options) WithOrphanTimeout(d time.Duration) Options { o.orphanTimeout = d; return o }

type host struct {
	meta     runnerproto.Metadata
	journal  *journal
	child    *exec.Cmd
	stdin    io.WriteCloser
	inputMu  sync.Mutex
	mu       sync.Mutex
	control  net.Conn
	idle     bool
	detached time.Time
	stop     chan struct{}
	stopOnce sync.Once
}

func (h *host) requestStop() { h.stopOnce.Do(func() { close(h.stop) }) }

// Run owns the CLI pipes and its private rendezvous until graceful shutdown.
// It never reads or writes conversation business state.
func Run(ctx context.Context, o Options) error {
	socket, metaPath, err := paths(o.dataDir, o.conv)
	if err != nil {
		return err
	}
	if len(o.command) == 0 {
		return errors.New("runner requires a child command")
	}
	root := filepath.Dir(socket)
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if err = privatePath(root, true); err != nil {
		return err
	}
	id := osproc.Identify(os.Getpid())
	if id.Start == "" {
		return errors.New("runner process identity unavailable")
	}
	// Never unlink an existing endpoint: another runner may own this conversation.
	ln, err := osproc.Listen("unix", socket)
	if err != nil {
		return err
	}
	// Keep the rendezvous name reserved until metadata and spill cleanup finish.
	// Automatic unlink on Close would let a replacement bind during client drain,
	// then an old cleanup could accidentally remove that replacement's socket.
	if unix, ok := ln.(*osproc.UnixListener); ok {
		unix.SetUnlinkOnClose(false)
	}
	defer ln.Close()
	defer os.Remove(socket)
	if err = os.Chmod(socket, 0600); err != nil {
		return err
	}
	j, err := newJournal(filepath.Join(root, o.conv+".events"), MaxLogBytes)
	if err != nil {
		return err
	}
	defer os.RemoveAll(j.dir)
	h := &host{meta: runnerproto.Metadata{Conv: o.conv, PID: os.Getpid(), StartTime: id.Start, RunnerProtocol: runnerproto.Protocol, BinaryVersion: o.binaryVersion, Socket: socket}, journal: j, stop: make(chan struct{}), detached: time.Now()}
	h.child = exec.Command(o.command[0], o.command[1:]...)
	h.child.SysProcAttr = osproc.GroupAttr()
	h.stdin, err = h.child.StdinPipe()
	if err != nil {
		return err
	}
	defer h.stdin.Close()
	stdout, err := h.child.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr, err := h.child.StderrPipe()
	if err != nil {
		return err
	}
	defer stderr.Close()
	if err = h.child.Start(); err != nil {
		return err
	}
	// Keep Wait after both pipe readers finish: exec.Wait otherwise closes pipes
	// before their last output has been consumed.
	pipeErrors := make(chan error, 2)
	var readers sync.WaitGroup
	readPipe := func(stream string, r io.Reader) {
		defer readers.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			if err := j.append(stream, sc.Bytes()); err != nil {
				pipeErrors <- fmt.Errorf("runner %s journal: %w", stream, err)
				h.requestStop()
				return
			}
		}
		if sc.Err() != nil {
			pipeErrors <- fmt.Errorf("runner %s reader: %w", stream, sc.Err())
			h.requestStop()
		}
	}
	readers.Add(2)
	go readPipe("stdout", stdout)
	go readPipe("stderr", stderr)
	exited := make(chan error, 1)
	go func() { readers.Wait(); err := h.child.Wait(); j.finish(err); exited <- err }()
	defer func() { _ = osproc.StopGroup(h.child.Process.Pid, true) }()
	data, err := json.Marshal(h.meta)
	if err != nil {
		return err
	}
	mf, err := os.OpenFile(metaPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		h.requestStop()
	} else {
		_, err = mf.Write(data)
		if ce := mf.Close(); err == nil {
			err = ce
		}
		defer os.Remove(metaPath)
	}
	if err != nil {
		_ = osproc.StopGroup(h.child.Process.Pid, true)
		<-exited
		return err
	}
	var clients sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			clients.Add(1)
			go func() { defer clients.Done(); h.serve(c) }()
		}
	}()
	if o.orphanTimeout <= 0 {
		o.orphanTimeout = 24 * time.Hour
	}
	tick := time.NewTicker(min(o.orphanTimeout, time.Minute))
	defer tick.Stop()
	var result error
	running := true
	for running {
		select {
		case result = <-exited:
			running = false
		case <-ctx.Done():
			h.requestStop()
		case <-tick.C:
			h.mu.Lock()
			orphan := h.control == nil && h.idle && time.Since(h.detached) >= o.orphanTimeout
			h.mu.Unlock()
			if orphan {
				h.requestStop()
			}
		case <-h.stop:
			_ = h.stdin.Close()
			_ = osproc.StopGroup(h.child.Process.Pid, false)
			select {
			case result = <-exited:
			case <-time.After(5 * time.Second):
				_ = osproc.StopGroup(h.child.Process.Pid, true)
				result = <-exited
			}
			running = false
		}
	}
	ln.Close()
	<-acceptDone
	// Writers have deadlines, so a stalled or unauthenticated client cannot hold
	// cleanup forever. An attached reader receives all final output before exit.
	clients.Wait()
	for {
		select {
		case err := <-pipeErrors:
			result = errors.Join(result, err)
		default:
			return result
		}
	}
}

func (h *host) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	dec := json.NewDecoder(io.LimitReader(c, maxFrame))
	var hello runnerproto.Handshake
	if err := dec.Decode(&hello); err != nil {
		return
	}
	var writeMu sync.Mutex
	send := func(e runnerproto.Event) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return json.NewEncoder(c).Encode(e)
	}
	identity := osproc.ProcIdentity{Start: hello.StartTime}
	if hello.Conv != h.meta.Conv || hello.PID != h.meta.PID || hello.StartTime != h.meta.StartTime || hello.Protocol != runnerproto.Protocol || !identity.StillIs(hello.PID) {
		_ = send(runnerproto.Event{Type: runnerproto.EventError, Message: "runner identity or protocol mismatch"})
		return
	}
	if _, _, _, err := h.journal.read(hello.LastSeq); err != nil {
		_ = send(runnerproto.Event{Type: runnerproto.EventError, Message: err.Error()})
		return
	}
	h.mu.Lock()
	if h.control != nil {
		h.control.Close()
	}
	h.control = c
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.control == c {
			h.control = nil
			h.detached = time.Now()
		}
		h.mu.Unlock()
	}()
	_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
	if send(runnerproto.Event{Type: runnerproto.EventReady}) != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		// Bound each control frame, rather than the lifetime of a persistent stream.
		sc := bufio.NewScanner(io.MultiReader(dec.Buffered(), c))
		sc.Buffer(make([]byte, 4096), maxFrame)
		for sc.Scan() {
			if len(sc.Bytes()) == 0 {
				continue
			}
			var r runnerproto.Request
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				_ = send(runnerproto.Event{Type: runnerproto.EventError, Message: "invalid control frame"})
				return
			}
			_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
			var err error
			switch r.Type {
			case runnerproto.RequestInput:
				h.mu.Lock()
				h.idle = false
				h.mu.Unlock()
				h.inputMu.Lock()
				_, err = h.stdin.Write(r.Data)
				h.inputMu.Unlock()
			case runnerproto.RequestHeartbeat:
				err = send(runnerproto.Event{Type: runnerproto.EventHeartbeat})
			case runnerproto.RequestIdle:
				h.mu.Lock()
				h.idle = r.Idle
				h.mu.Unlock()
			case runnerproto.RequestExitIdle:
				h.mu.Lock()
				idle := h.idle
				h.mu.Unlock()
				if idle {
					h.requestStop()
				} else {
					err = errors.New("runner child is busy")
				}
			case runnerproto.RequestSignal:
				switch r.Signal {
				case "term":
					err = osproc.StopGroup(h.child.Process.Pid, false)
				case "kill":
					err = osproc.StopGroup(h.child.Process.Pid, true)
				default:
					err = errors.New("unsupported runner signal")
				}
			default:
				err = errors.New("unsupported runner request")
			}
			if err != nil {
				if send(runnerproto.Event{Type: runnerproto.EventError, Message: err.Error()}) != nil {
					return
				}
			}
		}
	}()
	cursor := hello.LastSeq
	for {
		events, wake, ended, err := h.journal.read(cursor)
		if err != nil {
			_ = send(runnerproto.Event{Type: runnerproto.EventError, Message: err.Error()})
			return
		}
		for _, e := range events {
			if send(e) != nil {
				return
			}
			cursor = e.Seq
		}
		if len(events) > 0 {
			continue
		}
		if ended {
			_ = send(runnerproto.Event{Type: runnerproto.EventExit, Message: h.journal.exitStatus()})
			return
		}
		select {
		case <-done:
			return
		case <-wake:
		}
	}
}

func ReadMetadata(path string) (runnerproto.Metadata, error) {
	var m runnerproto.Metadata
	b, e := os.ReadFile(path)
	if e == nil {
		e = json.Unmarshal(b, &m)
	}
	if e == nil && (m.RunnerProtocol != runnerproto.Protocol || m.StartTime == "" || m.PID < 2) {
		e = fmt.Errorf("invalid runner metadata")
	}
	return m, e
}
