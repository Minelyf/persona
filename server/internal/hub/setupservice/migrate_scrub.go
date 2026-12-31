package setupservice

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nwverse/persona/server/internal/compat"
)

var knownServiceEnvNames = []string{
	"PERSONA_HOME",
	"PERSONA_HUB_EDGE",
	"PERSONA_HUB_SOCKET",
	"PERSONA_SPLIT_PROGRAMS",
	"PERSONA_LOCAL_NODE",
	"PERSONA_NODE_PREVENT_IDLE_SLEEP",
}

func isUnitTokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '_' || b == '.' || b == '@' || b == '-'
}

// replaceUnitToken replaces exact systemd unit tokens (bounded by non-unit-name characters) so a partial
// substring inside an unrelated unit name is never rewritten.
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
		leftOK := start == 0 || !isUnitTokenChar(text[start-1])
		rightOK := end == len(text) || !isUnitTokenChar(text[end])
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

func replaceEnvKey(val, oldKey, newKey string) string {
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

func hasEnvKey(val, key string) bool {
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

// isSingleEnvAssignment reports whether an Environment= value holds a single assignment for key.
func isSingleEnvAssignment(val, key string) bool {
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

func replaceLegacyBinaryPath(val, oldBin, newBin string) string {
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

// scrubLegacySystemdText rewrites legacy unit/socket tokens, normalizes known Persona service environment
// variable names (deduplicating when the canonical key already appears in the same file), and updates legacy
// daemon binary paths in ExecStart= lines while preserving operator EnvironmentFile= and custom settings.
func scrubLegacySystemdText(text, oldService, oldSocket string) string {
	text = replaceUnitToken(text, oldSocket, "personad.socket")
	text = replaceUnitToken(text, oldService+".service", "personad.service")

	type envPair struct{ oldKey, newKey string }
	pairs := make([]envPair, 0, len(knownServiceEnvNames))
	for _, canonical := range knownServiceEnvNames {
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
			if hasEnvKey(val, p.newKey) {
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
				kname := strings.TrimSpace(kpart)
				switch kname {
				case "Environment":
					drop := false
					for _, p := range pairs {
						if hasEnvKey(vpart, p.oldKey) {
							if presentCanonical[p.newKey] && isSingleEnvAssignment(vpart, p.oldKey) {
								drop = true
								break
							}
							vpart = replaceEnvKey(vpart, p.oldKey, p.newKey)
							presentCanonical[p.newKey] = true
						}
					}
					if drop {
						continue
					}
					line = kpart + "=" + vpart
				case "ExecStart":
					vpart = replaceLegacyBinaryPath(vpart, compat.DaemonBinary, "personad")
					vpart = replaceLegacyBinaryPath(vpart, compat.ConnectorBinary, "persona-link")
					line = kpart + "=" + vpart
				}
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func fileModeOrDefault(path string, fallback os.FileMode) os.FileMode {
	if info, err := os.Lstat(path); err == nil {
		return info.Mode().Perm()
	}
	return fallback
}

// rewriteSiblingUnits updates systemd dependency directives in non-symlink sibling *.service files in dir,
// preserving each file's existing permissions.
func rewriteSiblingUnits(dir string, skip []string, rewrite func(string) string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".service") {
			continue
		}
		ignored := false
		for _, s := range skip {
			if name == s {
				ignored = true
				break
			}
		}
		if ignored {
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
		updated := rewriteDependencyLines(string(data), rewrite)
		if updated != string(data) {
			_ = os.WriteFile(path, []byte(updated), linfo.Mode().Perm())
		}
	}
}

func rewriteDependencyLines(text string, rewrite func(string) string) string {
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "After", "Before", "Wants", "Requires", "BindsTo", "PartOf", "Requisite", "Upholds", "Conflicts", "Service":
			if next := rewrite(val); next != val {
				lines[i] = key + "=" + next
				changed = true
			}
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// isAliasSymlink reports whether path is a symbolic link resolving to the exact same file as target.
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

// healCanonicalSystemdHub cleans up residual legacy alias symlinks left behind by earlier migrations
// (only symlinks pointing to the canonical unit/socket, never independent files), updates sibling *.service
// dependency lines when any alias symlink was removed, and scrubs legacy env/binary references inside existing
// canonical custom drop-ins. Returns true when any file or symlink changed on disk.
func healCanonicalSystemdHub(dir, servicePath, socketPath string) bool {
	changed := false
	oldServicePath := filepath.Join(dir, compat.HubService+".service")
	oldSocketPath := filepath.Join(dir, compat.HubSocket)
	removedAlias := false
	if isAliasSymlink(oldServicePath, servicePath) {
		if os.Remove(oldServicePath) == nil {
			removedAlias = true
			changed = true
		}
	}
	if isAliasSymlink(oldSocketPath, socketPath) {
		if os.Remove(oldSocketPath) == nil {
			removedAlias = true
			changed = true
		}
	}
	rewrite := func(text string) string {
		text = replaceUnitToken(text, compat.HubSocket, "personad.socket")
		return replaceUnitToken(text, compat.HubService+".service", "personad.service")
	}
	if removedAlias {
		rewriteSiblingUnits(dir, []string{compat.HubService + ".service", "personad.service"}, rewrite)
	}
	if entries, err := os.ReadDir(servicePath + ".d"); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") || entry.Name() == CompatDropin {
				continue
			}
			p := filepath.Join(servicePath+".d", entry.Name())
			linfo, err := os.Lstat(p)
			if err != nil || linfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			scrubbed := scrubLegacySystemdText(string(data), compat.HubService, compat.HubSocket)
			if scrubbed != string(data) {
				if os.WriteFile(p, []byte(scrubbed), linfo.Mode().Perm()) == nil {
					changed = true
				}
			}
		}
	}
	return changed
}

// rewriteLegacyHubPlist updates the launchd Label and normalizes known legacy service environment keys
// in a migrated hub plist, deduplicating any legacy key whose canonical key already exists while keeping
// the program path intact for macOS TCC permissions.
func rewriteLegacyHubPlist(text, oldLabel, newLabel, root string) string {
	text = strings.Replace(text, "<string>"+oldLabel+"</string>", "<string>"+newLabel+"</string>", 1)
	for _, canonical := range knownServiceEnvNames {
		cur, leg := compat.EnvNames(canonical)
		if leg == cur {
			continue
		}
		oldTag := "<key>" + leg + "</key>"
		newTag := "<key>" + cur + "</key>"
		if !strings.Contains(text, oldTag) {
			continue
		}
		if strings.Contains(text, newTag) {
			entryRe := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(oldTag) + `[ \t]*\r?\n?[ \t]*<string>[^<]*</string>[ \t]*\r?\n?`)
			text = entryRe.ReplaceAllString(text, "")
		} else {
			text = strings.Replace(text, oldTag, newTag, 1)
		}
	}
	if !strings.Contains(text, "<key>PERSONA_HOME</key>") && strings.Contains(text, "<key>EnvironmentVariables</key>") {
		text = strings.Replace(text, "<key>EnvironmentVariables</key>\n  <dict>", "<key>EnvironmentVariables</key>\n  <dict>\n    <key>PERSONA_HOME</key><string>"+html.EscapeString(root)+"</string>", 1)
	}
	return text
}
