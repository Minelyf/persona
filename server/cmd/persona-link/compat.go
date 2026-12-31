package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nwverse/persona/server/internal/compat"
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

var knownLinkServiceEnvNames = []string{
	"PERSONA_HOME",
	"PERSONA_HUB_EDGE",
	"PERSONA_HUB_SOCKET",
	"PERSONA_SPLIT_PROGRAMS",
	"PERSONA_LOCAL_NODE",
	"PERSONA_NODE_PREVENT_IDLE_SLEEP",
}

func isSystemdUnitTokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '_' || b == '.' || b == '@' || b == '-'
}

func replaceUnitToken(text, oldToken, newToken string) string {
	if oldToken == "" || oldToken == newToken {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		idx := strings.Index(text[i:], oldToken)
		if idx < 0 {
			out.WriteString(text[i:])
			break
		}
		start := i + idx
		end := start + len(oldToken)
		leftOK := start == 0 || !isSystemdUnitTokenChar(text[start-1])
		rightOK := end == len(text) || !isSystemdUnitTokenChar(text[end])
		out.WriteString(text[i:start])
		if leftOK && rightOK {
			out.WriteString(newToken)
		} else {
			out.WriteString(oldToken)
		}
		i = end
	}
	return out.String()
}

func hasEnvAssignmentKey(val, key string) bool {
	needle := key + "="
	for i := 0; i < len(val); {
		idx := strings.Index(val[i:], needle)
		if idx < 0 {
			return false
		}
		start := i + idx
		if start == 0 || val[start-1] == ' ' || val[start-1] == '\t' || val[start-1] == '"' || val[start-1] == '\'' {
			return true
		}
		i = start + len(needle)
	}
	return false
}

func replaceEnvAssignmentKey(val, oldKey, newKey string) string {
	if oldKey == "" || oldKey == newKey {
		return val
	}
	needle := oldKey + "="
	var out strings.Builder
	for i := 0; i < len(val); {
		idx := strings.Index(val[i:], needle)
		if idx < 0 {
			out.WriteString(val[i:])
			break
		}
		start := i + idx
		leftOK := start == 0 || val[start-1] == ' ' || val[start-1] == '\t' || val[start-1] == '"' || val[start-1] == '\''
		out.WriteString(val[i:start])
		if leftOK {
			out.WriteString(newKey)
			out.WriteByte('=')
		} else {
			out.WriteString(needle)
		}
		i = start + len(needle)
	}
	return out.String()
}

func isSingleEnvLine(val, key string) bool {
	trimmed := strings.TrimSpace(val)
	if len(trimmed) >= 2 && ((trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"') ||
		(trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'')) {
		inner := trimmed[1 : len(trimmed)-1]
		if !strings.ContainsAny(inner, `"'`) {
			return strings.HasPrefix(inner, key+"=")
		}
	}
	if strings.ContainsAny(trimmed, " \t") {
		return false
	}
	return strings.HasPrefix(trimmed, key+"=")
}

func replaceLegacyExecBinary(val, oldBin, newBin string) string {
	if oldBin == "" || oldBin == newBin {
		return val
	}
	needle := "/bin/" + oldBin
	var out strings.Builder
	for i := 0; i < len(val); {
		idx := strings.Index(val[i:], needle)
		if idx < 0 {
			out.WriteString(val[i:])
			break
		}
		start := i + idx
		end := start + len(needle)
		rightOK := end == len(val) || val[end] == ' ' || val[end] == '\t' || val[end] == '"' || val[end] == '\''
		out.WriteString(val[i:start])
		if rightOK {
			out.WriteString("/bin/" + newBin)
		} else {
			out.WriteString(needle)
		}
		i = end
	}
	return out.String()
}

// scrubLegacySystemdUnit rewrites unit references, normalizes known Persona service environment variable
// names (deduplicating when the canonical key already appears), and replaces legacy daemon/connector
// binary names in ExecStart= lines while preserving operator EnvironmentFile= and custom env vars.
func scrubLegacySystemdUnit(text, oldName, newName string) string {
	text = replaceUnitToken(text, oldName, newName)
	type envPair struct{ oldKey, newKey string }
	pairs := make([]envPair, 0, len(knownLinkServiceEnvNames))
	for _, canonical := range knownLinkServiceEnvNames {
		cur, leg := compat.EnvNames(canonical)
		if leg != cur {
			pairs = append(pairs, envPair{oldKey: leg, newKey: cur})
		}
	}
	lines := strings.Split(text, "\n")
	presentCanonical := map[string]bool{}
	for _, line := range lines {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != "Environment" {
			continue
		}
		for _, p := range pairs {
			if hasEnvAssignmentKey(val, p.newKey) {
				presentCanonical[p.newKey] = true
			}
		}
	}
	out := make([]string, 0, len(lines))
	section := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			section = trimmed
			out = append(out, line)
			continue
		}
		if section == "[Service]" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, ";") {
			if kpart, vpart, ok := strings.Cut(line, "="); ok {
				switch strings.TrimSpace(kpart) {
				case "Environment":
					drop := false
					for _, p := range pairs {
						if hasEnvAssignmentKey(vpart, p.oldKey) {
							if presentCanonical[p.newKey] && isSingleEnvLine(vpart, p.oldKey) {
								drop = true
								break
							}
							vpart = replaceEnvAssignmentKey(vpart, p.oldKey, p.newKey)
							presentCanonical[p.newKey] = true
						}
					}
					if drop {
						continue
					}
					line = kpart + "=" + vpart
				case "ExecStart":
					vpart = replaceLegacyExecBinary(vpart, legacyNodeBinary, programPersonad)
					vpart = replaceLegacyExecBinary(vpart, legacyLinkBinary, "persona-link")
					line = kpart + "=" + vpart
				}
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func scrubLegacyPlistEnv(content string) string {
	for _, canonical := range knownLinkServiceEnvNames {
		cur, leg := compat.EnvNames(canonical)
		if leg == cur {
			continue
		}
		oldTag := "<key>" + leg + "</key>"
		newTag := "<key>" + cur + "</key>"
		if !strings.Contains(content, oldTag) {
			continue
		}
		if strings.Contains(content, newTag) {
			entryRe := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(oldTag) + `[ \t]*\r?\n?[ \t]*<string>[^<]*</string>[ \t]*\r?\n?`)
			content = entryRe.ReplaceAllString(content, "")
		} else {
			content = strings.Replace(content, oldTag, newTag, 1)
		}
	}
	return content
}

func fileModeOrDefault(path string, fallback os.FileMode) os.FileMode {
	if info, err := os.Lstat(path); err == nil {
		return info.Mode().Perm()
	}
	return fallback
}

// migrateSystemdDropins copies custom *.conf drop-ins from oldUnit.d/ to newUnit.d/,
// scrubbing unit references, known legacy env keys, and legacy binary paths while skipping 90-persona-compat.conf.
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
		src := filepath.Join(oldDir, entry.Name())
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		text := scrubLegacySystemdUnit(string(data), oldName, newName)
		if err := os.WriteFile(dst, []byte(text), fileModeOrDefault(src, 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// rewriteSiblingSystemdUnits updates systemd dependency directives in non-symlink sibling *.service units in dir
// that reference oldName (for example After=<old>.service) to newName so external unit ordering stays intact without
// leaving legacy unit symlinks behind. Preserves each file's permissions and only replaces exact unit tokens.
func rewriteSiblingSystemdUnits(dir, oldName, newName string) {
	if oldName == "" || newName == "" || oldName == newName {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".service") || name == oldName || name == newName {
			continue
		}
		path := filepath.Join(dir, name)
		linfo, err := os.Lstat(path)
		if err != nil || linfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		changed := false
		for i, line := range lines {
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch strings.TrimSpace(key) {
			case "After", "Before", "Wants", "Requires", "BindsTo", "PartOf", "Requisite", "Upholds", "Conflicts", "Service":
				if next := replaceUnitToken(val, oldName, newName); next != val {
					lines[i] = key + "=" + next
					changed = true
				}
			}
		}
		if changed {
			_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")), linfo.Mode().Perm())
		}
	}
}

// isAliasSymlink reports whether path is a symlink resolving to the same file as target.
func isAliasSymlink(path, target string) bool {
	linfo, err := os.Lstat(path)
	if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		return false
	}
	tinfo, err := os.Stat(target)
	if err != nil {
		return false
	}
	pinfo, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(pinfo, tinfo)
}

// healCanonicalSystemdService cleans residual legacy alias symlinks pointing to canonicalFile (never touching
// independent files), updates sibling *.service dependency lines when an alias symlink is removed, and scrubs
// residual legacy env/binary references inside canonicalFile and its drop-ins (preserving file modes).
// Returns true when any file or symlink changed on disk.
func healCanonicalSystemdService(e *env, canonicalFile, canonicalName string, legacyNames []string, scrubBody, scrubDropins bool) bool {
	dir := filepath.Dir(canonicalFile)
	changed := false
	for _, oldName := range legacyNames {
		if oldName == "" || oldName == canonicalName {
			continue
		}
		oldPath := filepath.Join(dir, oldName)
		if isAliasSymlink(oldPath, canonicalFile) {
			if os.Remove(oldPath) == nil {
				rewriteSiblingSystemdUnits(dir, oldName, canonicalName)
				changed = true
			}
		}
	}
	scrubText := func(text string) string {
		for _, oldName := range legacyNames {
			text = scrubLegacySystemdUnit(text, oldName, canonicalName)
		}
		if e != nil && canonicalName == nodeUnitName {
			text = rewriteLegacyNodeUnitExec(e, text)
		}
		return text
	}
	if scrubBody {
		if linfo, err := os.Lstat(canonicalFile); err == nil && linfo.Mode()&os.ModeSymlink == 0 {
			if data, err := os.ReadFile(canonicalFile); err == nil {
				if updated := scrubText(string(data)); updated != string(data) {
					if os.WriteFile(canonicalFile, []byte(updated), linfo.Mode().Perm()) == nil {
						changed = true
					}
				}
			}
		}
	}
	if scrubDropins {
		if entries, err := os.ReadDir(canonicalFile + ".d"); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") {
					continue
				}
				p := filepath.Join(canonicalFile+".d", entry.Name())
				linfo, err := os.Lstat(p)
				if err != nil || linfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
				data, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				if updated := scrubText(string(data)); updated != string(data) {
					if os.WriteFile(p, []byte(updated), linfo.Mode().Perm()) == nil {
						changed = true
					}
				}
			}
		}
	}
	return changed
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
