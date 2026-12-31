package doctor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/i18n"
)

func TestCheckLegacyServiceNamesLinuxAndDarwin(t *testing.T) {
	t.Run("linux detects standalone legacy and transitional units but ignores alias symlinks", func(t *testing.T) {
		home := t.TempDir()
		unitDir := filepath.Join(home, ".config", "systemd", "user")
		if err := os.MkdirAll(unitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Canonical hub unit + legacy alias symlink: should NOT warn.
		if err := os.WriteFile(filepath.Join(unitDir, "personad.service"), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("personad.service", filepath.Join(unitDir, compat.HubService+".service")); err != nil {
			t.Fatal(err)
		}
		// Standalone transitional node unit + legacy link unit: should warn.
		if err := os.WriteFile(filepath.Join(unitDir, "personad-node.service"), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unitDir, compat.ConnectorBinary+".service"), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chk, ok := checkLegacyServiceNamesIn("linux", home, "", i18n.En)
		if !ok || chk.Status != DoctorWarn || chk.Name != LegacyServiceNamesCheckName {
			t.Fatalf("unexpected check: ok=%v %+v", ok, chk)
		}
		want := []string{"personad-node.service", compat.ConnectorBinary + ".service"}
		if !slices.Equal(chk.Items, want) {
			t.Fatalf("items = %v, want %v", chk.Items, want)
		}
	})

	t.Run("linux returns ok=false when only canonical units and alias symlinks exist", func(t *testing.T) {
		home := t.TempDir()
		unitDir := filepath.Join(home, ".config", "systemd", "user")
		if err := os.MkdirAll(unitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unitDir, "persona-node.service"), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("persona-node.service", filepath.Join(unitDir, "personad-node.service")); err != nil {
			t.Fatal(err)
		}
		if _, ok := checkLegacyServiceNamesIn("linux", home, "", i18n.En); ok {
			t.Fatal("expected ok=false when only alias symlink remains")
		}
	})

	t.Run("darwin detects legacy LaunchAgent plists", func(t *testing.T) {
		home := t.TempDir()
		agentsDir := filepath.Join(home, "Library", "LaunchAgents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agentsDir, compat.NodeLabel+".plist"), []byte("<plist/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		chk, ok := checkLegacyServiceNamesIn("darwin", home, "", i18n.ZhHans)
		if !ok || chk.Status != DoctorWarn || !slices.Equal(chk.Items, []string{compat.NodeLabel}) {
			t.Fatalf("unexpected darwin check: ok=%v %+v", ok, chk)
		}
		if chk.Detail == "" || chk.Hint == "" {
			t.Fatalf("expected localized detail and hint: %+v", chk)
		}
	})

	t.Run("CheckLegacyServiceNames wires cleanly into Options", func(t *testing.T) {
		fn := CheckLegacyServiceNames(t.TempDir())
		if _, ok := fn(context.Background(), i18n.En); ok {
			t.Fatal("empty home should report no legacy services")
		}
	})
}
