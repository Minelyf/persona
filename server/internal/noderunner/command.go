package noderunner

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// Command is an internal entry point. Child arguments follow --; it is not
// included in public help and is never selected by legacy node spawning.
func Command(ctx context.Context, args []string, version string) error {
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("data-dir", "", "private runtime data directory")
	logs := fs.String("log-dir", "", "private diagnostic log directory")
	conv := fs.String("conv", "", "conversation id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *logs == "" {
		return errors.New("runner requires data-dir and log-dir")
	}
	if _, _, err := paths(*dir, *conv); err != nil {
		return err
	}
	w, err := openDiagnostics(*logs, *conv)
	if err != nil {
		return err
	}
	defer w.Close()
	// Redirect Go's stderr stream, including child-independent diagnostics. The
	// detached launcher must not pass through node stderr. Drain before returning.
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	restore, err := redirectStderr(write)
	if err != nil {
		read.Close()
		write.Close()
		return err
	}
	old := os.Stderr
	oldLog := log.Writer()
	log.SetOutput(write)
	os.Stderr = write
	drained := make(chan struct{})
	go func() { _, _ = io.Copy(w, read); read.Close(); close(drained) }()
	err = Run(ctx, Options{dataDir: *dir, conv: *conv, binaryVersion: version, command: fs.Args()})
	if err != nil {
		_, _ = io.WriteString(write, err.Error()+"\n")
	}
	os.Stderr = old
	log.SetOutput(oldLog)
	restore()
	write.Close()
	<-drained
	return err
}

// diagnostics keeps at most two 4 MiB files per conversation. Writes larger
// than the budget retain their tail; no unbounded stderr append is possible.
type diagnostics struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
}

const diagnosticLimit int64 = 4 << 20

func openDiagnostics(dir, conv string) (*diagnostics, error) {
	if !validID.MatchString(conv) {
		return nil, errors.New("invalid runner conversation id")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "runner-"+conv+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := privatePath(path, false); err != nil {
		f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &diagnostics{path: path, file: f, size: st.Size()}, nil
}
func (w *diagnostics) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(b)
	if int64(len(b)) > diagnosticLimit {
		b = b[len(b)-int(diagnosticLimit):]
	}
	if w.size+int64(len(b)) > diagnosticLimit {
		if err := w.file.Close(); err != nil {
			return 0, err
		}
		if err := os.Remove(w.path + ".1"); err != nil && !os.IsNotExist(err) {
			return 0, err
		}
		if err := os.Rename(w.path, w.path+".1"); err != nil {
			return 0, err
		}
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return 0, err
		}
		if err := privatePath(w.path, false); err != nil {
			f.Close()
			return 0, err
		}
		w.file = f
		w.size = 0
	}
	written, err := w.file.Write(b)
	w.size += int64(written)
	if err != nil {
		return 0, err
	}
	return n, nil
}
func (w *diagnostics) Close() error { w.mu.Lock(); defer w.mu.Unlock(); return w.file.Close() }
