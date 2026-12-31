//go:build !persona_core_only && !persona_without_knowledge_history

package all

import "testing"

// The program table is populated at build time. If registration failed,
// neither the importer nor the missing-row backfill may take its place.
func TestRetiredRegistrationFailure(t *testing.T) {
	d := retiredUninstallDB(t)
	mustImport(t, d.PutSetting(t.Context(), "migrations.default_on_builtin.knowledge-history", true))
	before := importSnapshot(t, d)
	restartImport(t, d, t.TempDir())
	if importSnapshot(t, d) != before {
		t.Fatal("a compiled program was treated as retired after registration failed")
	}
}
