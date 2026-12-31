package doctor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/i18n"
)

// LegacyServiceNamesCheckName is the stable check name for unmigrated legacy service units/plists.
const LegacyServiceNamesCheckName = "legacy-service-names"

// CheckLegacyServiceNames inspects whether this machine still has unmigrated legacy service definitions
// (standalone non-alias files using pre-rename or transitional unit/label names). Returns ok=false when none remain.
func CheckLegacyServiceNames(home string) func(context.Context, i18n.Lang) (Check, bool) {
	return func(_ context.Context, lang i18n.Lang) (Check, bool) {
		return checkLegacyServiceNamesIn(runtime.GOOS, home, os.Getenv("XDG_CONFIG_HOME"), lang)
	}
}

func checkLegacyServiceNamesIn(goos, home, xdgConfigHome string, lang i18n.Lang) (Check, bool) {
	if home == "" {
		return Check{}, false
	}
	var legacy []string
	switch goos {
	case "linux":
		base := xdgConfigHome
		if base == "" {
			base = filepath.Join(home, ".config")
		}
		dir := filepath.Join(base, "systemd", "user")
		pairs := [][2]string{
			{compat.HubService + ".service", "personad.service"},
			{compat.HubSocket, "personad.socket"},
			{compat.HubService + "-node.service", "persona-node.service"},
			{"personad-node.service", "persona-node.service"},
			{compat.ConnectorBinary + ".service", "persona-link.service"},
		}
		for _, pair := range pairs {
			oldPath := filepath.Join(dir, pair[0])
			if !isStandaloneLegacyFile(oldPath, filepath.Join(dir, pair[1])) {
				continue
			}
			legacy = append(legacy, pair[0])
		}
	case "darwin":
		dir := filepath.Join(home, "Library", "LaunchAgents")
		pairs := [][2]string{
			{compat.HubLabel + ".plist", "com.persona.hub.plist"},
			{compat.NodeLabel + ".plist", "com.persona.node.plist"},
			{strings.TrimSuffix(compat.NodeLabel, ".node") + ".link.plist", "com.persona.link.plist"},
		}
		for _, pair := range pairs {
			oldPath := filepath.Join(dir, pair[0])
			if !isStandaloneLegacyFile(oldPath, filepath.Join(dir, pair[1])) {
				continue
			}
			legacy = append(legacy, strings.TrimSuffix(pair[0], ".plist"))
		}
	default:
		return Check{}, false
	}
	if len(legacy) == 0 {
		return Check{}, false
	}
	return Check{
		Name:   LegacyServiceNamesCheckName,
		Status: DoctorWarn,
		Detail: i18n.T(lang, "node-doctor.legacy_service_names_warn", i18n.Args{
			"count": len(legacy),
			"items": strings.Join(legacy, i18n.T(lang, "node-doctor.list_separator")),
		}),
		Hint:  i18n.T(lang, "node-doctor.legacy_service_names_hint"),
		Items: legacy,
	}, true
}

// isStandaloneLegacyFile returns true when oldPath exists on disk and is NOT a symlink alias to canonicalPath.
func isStandaloneLegacyFile(oldPath, canonicalPath string) bool {
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		return false
	}
	if canonInfo, err := os.Stat(canonicalPath); err == nil && os.SameFile(oldInfo, canonInfo) {
		return false
	}
	return true
}
