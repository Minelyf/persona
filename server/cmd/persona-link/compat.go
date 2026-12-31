package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona/server/internal/i18n"
)

// Legacy service and executable names retained for automatic migration on upgrade/install
// and read-only status/uninstall discovery before migration has run.
const (
	legacyLinkUnit       = "jarvis-link.service"
	legacyLinkLabel      = "com.jarvis.link"
	legacyNodeUnit       = "jarvisd-node.service"
	transitionalNodeUnit = "personad-node.service"
	legacyNodeLabel      = "com.jarvis.node"
	legacyTaskFile       = "jarvis-link-task.xml"
	legacyServiceExe     = "jarvis-link-service.exe"
	legacyDaemonFlag     = "--jarvisd"
	legacyHubService     = "_jarvis-hub._tcp"
	legacyLinkBinary     = "jarvis-link"
	legacyNodeBinary     = "jarvisd"
)

func compatibleFlag(a, name string) string {
	if name == "--personad" {
		if a == legacyDaemonFlag {
			return name
		}
		if v, ok := strings.CutPrefix(a, legacyDaemonFlag+"="); ok {
			return name + "=" + v
		}
	}
	return a
}

// existingPath returns canonical when present (including when a legacy alias symlinks to it),
// otherwise the first existing legacy path, else canonical.
func existingPath(canonical string, legacies ...string) string {
	if fileExists(canonical) {
		return canonical
	}
	for _, legacy := range legacies {
		if fileExists(legacy) {
			return legacy
		}
	}
	return canonical
}

func (e *env) linkUnitName() string     { return filepath.Base(e.unitPath()) }
func (e *env) residentUnitName() string { return filepath.Base(e.nodeUnitPath()) }
func (e *env) residentLabel() string {
	return strings.TrimSuffix(filepath.Base(e.nodePlistPath()), ".plist")
}

func (e *env) systemdUserDir() string {
	base := e.getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(e.home, ".config")
	}
	return filepath.Join(base, "systemd", "user")
}

func (e *env) launchAgentsDir() string {
	return filepath.Join(e.home, "Library", "LaunchAgents")
}

func (e *env) canonicalUnitPath() string {
	return filepath.Join(e.systemdUserDir(), unitName)
}

func (e *env) canonicalNodeUnitPath() string {
	return filepath.Join(e.systemdUserDir(), nodeUnitName)
}

func (e *env) canonicalNodePlistPath() string {
	return filepath.Join(e.launchAgentsDir(), nodeLabel+".plist")
}

func (e *env) canonicalLinkPlistPath() string {
	return filepath.Join(e.launchAgentsDir(), linkLabel+".plist")
}

func (e *env) canonicalBinPath() string {
	return filepath.Join(e.personaDir(), "bin", e.exeName("persona-link"))
}

func (e *env) canonicalPersonadBin() string {
	return filepath.Join(e.personaDir(), "bin", e.exeName(programPersonad))
}

func (e *env) canonicalTaskFile() string {
	return filepath.Join(e.personaDir(), "persona-link-task.xml")
}

func (e *env) canonicalServiceExePath() string {
	return filepath.Join(e.personaDir(), "bin", serviceExe)
}

// Refuse ambiguous independent installations instead of picking one and restarting it.
func (e *env) installationConflict(node bool) error {
	var dir string
	var candidates []string
	switch {
	case e.goos == "linux":
		dir = e.systemdUserDir()
		if node {
			candidates = []string{nodeUnitName, transitionalNodeUnit, legacyNodeUnit}
		} else {
			candidates = []string{unitName, legacyLinkUnit}
		}
	case e.goos == "darwin":
		dir = e.launchAgentsDir()
		if node {
			candidates = []string{nodeLabel + ".plist", legacyNodeLabel + ".plist"}
		} else {
			candidates = []string{linkLabel + ".plist", legacyLinkLabel + ".plist"}
		}
	default:
		return nil
	}
	type present struct {
		name string
		info os.FileInfo
	}
	var found []present
	for _, name := range candidates {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		same := false
		for _, prev := range found {
			if os.SameFile(prev.info, info) {
				same = true
				break
			}
		}
		if !same {
			found = append(found, present{name: name, info: info})
		}
	}
	if len(found) > 1 {
		return i18n.Err("link-compatibility.installation_conflict", i18n.Args{"current": found[0].name, "legacy": found[1].name})
	}
	return nil
}

// migrateSystemdDropins copies custom *.conf drop-ins from oldUnit.d/ to newUnit.d/,
// rewriting unit name references and skipping 90-persona-compat.conf.
func migrateSystemdDropins(oldPath, newPath, oldName, newName string) error {
	oldDir := oldPath + ".d"
	entries, err := os.ReadDir(oldDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	newDir := newPath + ".d"
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") || entry.Name() == "90-persona-compat.conf" {
			continue
		}
		dst := filepath.Join(newDir, entry.Name())
		if fileExists(dst) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(oldDir, entry.Name()))
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(string(data), oldName, newName)
		if err := os.WriteFile(dst, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// removeAliasSymlinks removes any symlink in dir pointing to target (same file) before target is deleted.
func removeAliasSymlinks(dir, target string) {
	tInfo, err := os.Stat(target)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		if p == target {
			continue
		}
		linfo, err := os.Lstat(p)
		if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if info, err := os.Stat(p); err == nil && os.SameFile(info, tInfo) {
			_ = os.Remove(p)
		}
	}
}
