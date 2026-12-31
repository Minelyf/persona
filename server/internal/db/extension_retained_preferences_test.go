package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
)

const retainedPreferencesDBID = "retained-preferences-db"

const retainedPreferencesDBOldSchema = `{
  "type":"object",
  "properties":{
    "url":{"type":"string","title":"Service URL"},
    "owner":{"type":"string","title":"Owner"},
    "notes":{"type":"string","title":"Notes"},
    "models":{"type":"array","title":"Models","items":{"type":"string"}},
    "tts_sample_rate":{"type":"integer","title":"Sample rate","minimum":8000,"maximum":48000},
    "tts_send_language":{"type":"boolean","title":"Send language"}
  }
}`

const retainedPreferencesDBNewSchema = `{
  "type":"object",
  "properties":{
    "services":{
      "type":"array","title":"Services","maxItems":32,
      "x-secret":{"name":"key","title":"Service key"},
      "x-from":{"url":"url"},
      "items":{"type":"object","properties":{"url":{"type":"string","title":"Service URL","format":"uri"}}}
    },
    "owner":{"type":"string","title":"Owner"},
    "notes":{"type":"string","title":"Notes"},
    "models":{"type":"array","title":"Models","items":{"type":"string"}},
    "tts_sample_rate":{"type":"integer","title":"Sample rate","minimum":8000,"maximum":48000},
    "tts_send_language":{"type":"boolean","title":"Send language"},
    "usage_machine":{"type":"string","title":"Usage machine","format":"machine"},
    "account":{"type":"string","title":"Account","section":"connection"},
    "publish":{"type":"boolean","title":"Publish","x-confirm":"Publish now?"}
  }
}`

func retainedPreferencesDBManifest(t *testing.T, version, schema string) []byte {
	t.Helper()
	m := map[string]any{
		"manifest_version": 1,
		"id":               retainedPreferencesDBID,
		"name":             "Retained preferences DB",
		"version":          version,
		"engines":          map[string]any{"plugin_protocol": 1},
		"runtime":          map[string]any{"command": map[string]any{extension.Platform(): "bin/notes"}},
		"contributes": map[string]any{"ui": []any{map[string]any{
			"id": "status", "title": "Status", "placement": "plugin_page",
		}}},
		"configuration": json.RawMessage(schema),
	}
	if version == "9.0.0" {
		// The old built-in keeps the fixed key that the new entry list migrates into services[0]._id.
		m["secrets"] = []any{map[string]any{"name": "key", "title": "API Key"}}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func seedRetainedPreferences(t *testing.T, d *DB, id, version, provider string, at time.Time, config string) {
	t.Helper()
	_, err := d.pool.Exec(t.Context(), `INSERT INTO extension_retained_settings
		(storage_id, extension_key, installed_at, provider, version, config)
		VALUES ($1,$1,$2,$3,$4,$5::jsonb)`, id, at, provider, version, config)
	if err != nil {
		t.Fatal(err)
	}
}

func overwriteRetainedPreferences(t *testing.T, d *DB, id, config string) {
	t.Helper()
	tag, err := d.pool.Exec(t.Context(), `UPDATE extension_retained_settings SET config=$2::jsonb WHERE extension_key=$1`, id, config)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("updated %d retained rows, want 1", tag.RowsAffected())
	}
}

func retainedPreferencesCount(t *testing.T, d *DB, id string) int {
	t.Helper()
	var count int
	if err := d.pool.QueryRow(t.Context(), `SELECT count(*) FROM extension_retained_settings WHERE extension_key=$1`, id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func savedPluginConfig(t *testing.T, d *DB, id string) map[string]json.RawMessage {
	t.Helper()
	var raw []byte
	if err := d.pool.QueryRow(t.Context(), `SELECT config FROM plugins WHERE id=$1`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRetainedPreferencesReinstallThroughRegistryPostgres(t *testing.T) {
	d, ctx := open(t), t.Context()
	catalog := newOrphanTestMarket(t, true)
	catalog.upgrade = retainedPreferencesDBID
	oldRaw := retainedPreferencesDBManifest(t, "9.0.0", retainedPreferencesDBOldSchema)
	builtin, err := extension.Parse(oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	r := extension.NewRegistry(t.TempDir(), d, planTestSealer{}, 202611100000)
	if err := r.AddBuiltin(builtin, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	r.AllowBuiltinHandoff(retainedPreferencesDBID)
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}

	newRaw := retainedPreferencesDBManifest(t, "1.0.0", retainedPreferencesDBNewSchema)
	first, err := catalog.preview(t, r, newRaw, "bin/notes")
	if err != nil {
		t.Fatalf("first handoff preview: %v", err)
	}
	if _, err := r.Upgrade(ctx, retainedPreferencesDBID, first.ID, first.Digest, "test"); err != nil {
		t.Fatalf("first built-in handoff: %v", err)
	}
	if err := r.SetConfig(ctx, retainedPreferencesDBID, json.RawMessage(`{"owner":"Before uninstall"}`), "test"); err != nil {
		t.Fatal(err)
	}
	if err := r.Uninstall(ctx, retainedPreferencesDBID, true, "test"); err != nil {
		t.Fatalf("keep-data uninstall: %v", err)
	}
	if count := retainedPreferencesCount(t, d, retainedPreferencesDBID); count != 1 {
		t.Fatalf("retained rows after uninstall = %d, want 1", count)
	}
	// Simulate the snapshot an older release stored before this manifest removed or reclassified fields. The
	// reinstall must filter these against the candidate schema rather than persist unknown or secret-bearing keys.
	overwriteRetainedPreferences(t, d, retainedPreferencesDBID, `{
		"owner":"Owner",
		"notes":"Notes",
		"models":["m1","m2"],
		"tts_sample_rate":24000,
		"tts_send_language":true,
		"usage_machine":"machine-1",
		"account":"private-account",
		"publish":true,
		"removed_preference":"gone",
		"api_key":"never-retain",
		"services":[{"_id":"key","url":"wss://secret.example.com/v1/live"}]
	}`)

	second, err := catalog.preview(t, r, newRaw, "bin/notes")
	if err != nil {
		t.Fatalf("reinstall preview: %v", err)
	}
	reinstalled, err := r.Upgrade(ctx, retainedPreferencesDBID, second.ID, second.Digest, "test")
	if err != nil {
		t.Fatalf("reinstall with retained preferences: %v", err)
	}
	if !reinstalled.Record.ExpectedRetention.IsZero() {
		t.Fatal("retention metadata leaked into the live record")
	}
	if count := retainedPreferencesCount(t, d, retainedPreferencesDBID); count != 0 {
		t.Fatalf("retained rows left = %d, want 0", count)
	}
	got := savedPluginConfig(t, d, retainedPreferencesDBID)
	for key, want := range map[string]string{
		"owner":             `"Owner"`,
		"notes":             `"Notes"`,
		"models":            `["m1","m2"]`,
		"tts_sample_rate":   `24000`,
		"tts_send_language": `true`,
	} {
		raw, ok := got[key]
		if !ok || !sameRetainedPreferencesJSON(raw, json.RawMessage(want)) {
			t.Fatalf("%s = %s (present=%v), want %s; all=%v", key, raw, ok, want, got)
		}
	}
	for _, key := range []string{"usage_machine", "account", "publish", "removed_preference", "api_key", "services", "url"} {
		if _, ok := got[key]; ok {
			t.Fatalf("excluded key %q persisted: %v", key, got)
		}
	}
}

func TestRetainedSettingsDeleteRollsBackWithPlanPostgres(t *testing.T) {
	d, ctx := open(t), t.Context()
	const id = "retained-preferences-tx"
	at := time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)
	row := extension.Record{
		ID: id, Source: extension.SourceInstalled, Origin: "market:example/" + id, Version: "1.0.0",
		Manifest: json.RawMessage(`{"id":"` + id + `"}`), Enabled: true, NewInstallation: true,
		InstalledAt: at, UpdatedAt: at, ExpectedRetention: at,
		Config: json.RawMessage(`{"owner":"Owner"}`),
	}
	seedRetainedPreferences(t, d, id, row.Version, row.DataProvider(), at, `{"owner":"Owner"}`)

	bad := extension.Record{
		ID: "retained-preferences-tx-bad", Source: extension.SourceInstalled, Version: "1.0.0",
		Manifest: json.RawMessage(`{"id":"retained-preferences-tx-bad"}`), Enabled: true,
		InstalledAt: at, UpdatedAt: at, ExpectedID: "missing-identity", ExpectedVersion: "1.0.0",
	}
	if err := d.PutExtensionPlan(ctx, []extension.Record{row, bad}); err == nil {
		t.Fatal("the second record should fail the plan")
	}
	if count := retainedPreferencesCount(t, d, id); count != 1 {
		t.Fatalf("failed plan consumed %d retained rows, want 1 (rollback)", count)
	}
	var plugins int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM plugins WHERE id=$1`, id).Scan(&plugins); err != nil {
		t.Fatal(err)
	}
	if plugins != 0 {
		t.Fatalf("failed plan left %d plugin rows, want 0 (rollback)", plugins)
	}

	if err := d.PutExtensionPlan(ctx, []extension.Record{row}); err != nil {
		t.Fatalf("valid plan: %v", err)
	}
	if count := retainedPreferencesCount(t, d, id); count != 0 {
		t.Fatalf("committed plan left %d retained rows, want 0", count)
	}
	got := savedPluginConfig(t, d, id)
	if raw := got["owner"]; !sameRetainedPreferencesJSON(raw, json.RawMessage(`"Owner"`)) {
		t.Fatalf("committed owner = %s", raw)
	}
}

func sameRetainedPreferencesJSON(a, b json.RawMessage) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	ab, _ := json.Marshal(av)
	bb, _ := json.Marshal(bv)
	return string(ab) == string(bb)
}
