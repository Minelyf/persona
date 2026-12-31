package launchers

import (
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/node/machineops"
)

// Config is the local environment in which a launcher is resolved. The catalog
// and the selected start profile stay live across configuration updates.
type Config struct {
	home, dir, bin, defaultDir string
	managed                    *machineops.ManagedLaunchers
	claudeStartDir             *atomic.Pointer[string]
	logger                     *log.Logger
	shell                      *Shell
	native                     bool
}

func NewConfig(home, dir, bin, defaultDir string, managed *machineops.ManagedLaunchers, start *atomic.Pointer[string], logger *log.Logger, shell *Shell) Config {
	return Config{home: home, dir: dir, bin: bin, defaultDir: defaultDir, managed: managed, claudeStartDir: start, logger: logger, shell: shell}
}

// ForNative selects a host where PowerShell profiles replace POSIX aliases.
func (n Config) ForNative(native bool) Config {
	n.native = native
	return n
}

func (n Config) logf(format string, args ...any) {
	if n.logger != nil {
		n.logger.Printf(format, args...)
	}
}

// Resolve non-existent children through their deepest existing parent.
func realPath(path string) string {
	return localpath.ResolveExisting(path, filepath.EvalSymlinks)
}

func sameScopePath(a, b string) bool {
	return realPath(filepath.Clean(localpath.StripWinExtendedPath(a))) == realPath(filepath.Clean(localpath.StripWinExtendedPath(b)))
}

// ApplyStartDirectory preserves the configured profile when a partial update
// omits it. A scoped session always uses its own profile.
func (n Config) ApplyStartDirectory(requested, scoped *string) {
	if requested == nil {
		return
	}
	dir := strings.TrimSpace(*requested)
	if scoped != nil {
		dir = *scoped
	}
	n.claudeStartDir.Store(&dir)
}
