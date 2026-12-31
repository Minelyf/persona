package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// retainedPreferenceStore models extension_retained_settings for the registry plan tests. The database package
// covers the real query and its same-transaction deletion; this store only makes the source selection observable.
type retainedPreferenceStore struct {
	*identityStore
	retained map[string]retainedPreference
	consumed []string
}

type retainedPreference struct {
	config      json.RawMessage
	installedAt time.Time
}

func newRetainedPreferenceStore() *retainedPreferenceStore {
	return &retainedPreferenceStore{
		identityStore: &identityStore{memStore: newMemStore()},
		retained:      map[string]retainedPreference{},
	}
}

func (s *retainedPreferenceStore) PrepareExtensionReinstall(_ context.Context, row *Record) error {
	ret, ok := s.retained[row.ID]
	if !ok {
		return nil
	}
	row.ExpectedRetention = ret.installedAt
	row.Config = append(json.RawMessage(nil), ret.config...)
	return nil
}

// DeleteExtensionRecordRetainingData completes the other half of StorageRetentionStore; the registry only calls
// PrepareExtensionReinstall during these reinstall plans.
func (s *retainedPreferenceStore) DeleteExtensionRecordRetainingData(context.Context, Record, bool) error {
	return nil
}

func (s *retainedPreferenceStore) PutExtensionPlan(ctx context.Context, rows []Record) error {
	if err := s.memStore.PutExtensionPlan(ctx, rows); err != nil {
		return err
	}
	for _, row := range rows {
		if row.Source != SourceInstalled || row.ExpectedRetention.IsZero() {
			continue
		}
		if _, ok := s.retained[row.ID]; ok {
			delete(s.retained, row.ID)
			s.consumed = append(s.consumed, row.ID)
		}
	}
	return nil
}

const retainedVoiceOldSchema = `{
  "type":"object",
  "properties":{
    "url":{"type":"string","title":"Service URL"},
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

const retainedVoiceNewSchema = `{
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

func retainedVoiceChange(schema string, fixedKey bool) func(map[string]any) {
	return func(m map[string]any) {
		m["configuration"] = json.RawMessage(schema)
		if fixedKey {
			m["secrets"] = []any{map[string]any{"name": "key", "title": "API Key"}}
		} else {
			m["secrets"] = []any{}
		}
	}
}

// retainedVoiceShell registers the built-in and persists its stopped shell configuration, then reloads so the
// registry validates against exactly that row.
func retainedVoiceShell(t *testing.T, store *retainedPreferenceStore, config string) (*Registry, *dormantMarket) {
	t.Helper()
	builtin := dormantBuiltin(t, retainedVoiceChange(retainedVoiceOldSchema, true))
	r := NewRegistry(t.TempDir(), store, rot13{}, 202611100000)
	if err := r.AddBuiltin(builtin, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	r.AllowBuiltinHandoff(dormantID)
	if err := r.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	shell := r.Snapshot(dormantID).Record
	shell.Source = SourceBuiltin
	shell.Enabled = false
	shell.Config = json.RawMessage(config)
	shell.InstalledAt = time.Now().UTC().Truncate(time.Microsecond)
	shell.UpdatedAt = shell.InstalledAt
	store.rows[dormantID] = shell
	if err := r.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r, officialTestMarket(t)
}

func retainedVoiceUpgrade(t *testing.T, r *Registry, mk *dormantMarket) *Extension {
	t.Helper()
	pv, err := mk.preview(t, r, dormantID, dormantManifest("1.0.0", retainedVoiceChange(retainedVoiceNewSchema, false)))
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	next, err := r.Upgrade(t.Context(), dormantID, pv.ID, pv.Digest, "test")
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	return next
}

func savedConfigMap(t *testing.T, p *Extension) map[string]json.RawMessage {
	t.Helper()
	var got map[string]json.RawMessage
	if err := json.Unmarshal(p.Record.Config, &got); err != nil {
		t.Fatalf("saved config %s: %v", p.Record.Config, err)
	}
	return got
}

func requireJSONValue(t *testing.T, got map[string]json.RawMessage, key, want string) {
	t.Helper()
	raw, ok := got[key]
	if !ok {
		t.Fatalf("%s missing from %v", key, got)
	}
	if !sameJSON(raw, json.RawMessage(want)) {
		t.Fatalf("%s = %s, want %s", key, raw, want)
	}
}

func retainedEntries(t *testing.T, got map[string]json.RawMessage, key string) []map[string]any {
	t.Helper()
	raw, ok := got[key]
	if !ok {
		t.Fatalf("%s missing from %v", key, got)
	}
	var entries []map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	return entries
}

func TestReinstallRestoresRetainedPreferencesAfterEmptyShellMigration(t *testing.T) {
	store := newRetainedPreferenceStore()
	store.retained[dormantID] = retainedPreference{
		installedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		config: json.RawMessage(`{
			"owner":"Owner",
			"notes":"Notes",
			"models":["m1","m2"],
			"tts_sample_rate":24000,
			"tts_send_language":true
		}`),
	}
	r, mk := retainedVoiceShell(t, store, `{}`)
	next := retainedVoiceUpgrade(t, r, mk)
	got := savedConfigMap(t, next)
	requireJSONValue(t, got, "owner", `"Owner"`)
	requireJSONValue(t, got, "notes", `"Notes"`)
	requireJSONValue(t, got, "models", `["m1","m2"]`)
	requireJSONValue(t, got, "tts_sample_rate", `24000`)
	requireJSONValue(t, got, "tts_send_language", `true`)
	if len(got) != 5 {
		t.Fatalf("unexpected extra config keys: %v", got)
	}
	if _, ok := store.retained[dormantID]; ok {
		t.Fatal("retained settings row was not consumed")
	}
	if len(store.consumed) != 1 || store.consumed[0] != dormantID {
		t.Fatalf("consumed retained rows = %v", store.consumed)
	}
}

func TestReinstallPrefersEditedShellOverRetainedPreferences(t *testing.T) {
	store := newRetainedPreferenceStore()
	store.retained[dormantID] = retainedPreference{
		installedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		config:      json.RawMessage(`{"owner":"Retained Owner","notes":"Retained Notes"}`),
	}
	// The shell was edited while the successor was uninstalled. Its url migrates into the candidate entry list.
	r, mk := retainedVoiceShell(t, store, `{"url":"wss://shell.example.com/v1/live","owner":"Shell Owner","notes":"Shell Notes"}`)
	next := retainedVoiceUpgrade(t, r, mk)
	got := savedConfigMap(t, next)
	requireJSONValue(t, got, "owner", `"Shell Owner"`)
	requireJSONValue(t, got, "notes", `"Shell Notes"`)
	services := retainedEntries(t, got, "services")
	if len(services) != 1 || services[0]["_id"] != "key" || services[0]["url"] != "wss://shell.example.com/v1/live" {
		t.Fatalf("shell migration did not win: %#v", services)
	}
	if _, ok := got["url"]; ok {
		t.Fatalf("migrated fixed field survived: %v", got)
	}
	if _, ok := store.retained[dormantID]; ok {
		t.Fatal("retained settings row was not consumed")
	}
}

func TestReinstallPrefersSecretOnlyShellMigrationOverRetainedPreferences(t *testing.T) {
	store := newRetainedPreferenceStore()
	store.retained[dormantID] = retainedPreference{
		installedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		config:      json.RawMessage(`{"owner":"Retained Owner","notes":"Retained Notes"}`),
	}
	// The shell config itself is empty, but a fixed secret was saved on the shell before reinstall.
	// The x-from migration materializes a services entry for that secret, which must win over the older retained snapshot.
	r, mk := retainedVoiceShell(t, store, `{}`)
	if err := r.SetSecret(t.Context(), dormantID, "key", "shell-api-key", "test"); err != nil {
		t.Fatalf("set fixed secret: %v", err)
	}
	next := retainedVoiceUpgrade(t, r, mk)
	got := savedConfigMap(t, next)
	services := retainedEntries(t, got, "services")
	if len(services) != 1 || services[0]["_id"] != "key" {
		t.Fatalf("secret-only shell migration did not win: %#v", services)
	}
	if _, ok := got["owner"]; ok {
		t.Fatalf("older retained preference overwrote secret-only shell migration: %v", got)
	}
	if _, ok := store.retained[dormantID]; ok {
		t.Fatal("retained settings row was not consumed")
	}
}

func TestReinstallFiltersRetainedPreferencesAgainstNewSchema(t *testing.T) {
	store := newRetainedPreferenceStore()
	store.retained[dormantID] = retainedPreference{
		installedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		config: json.RawMessage(`{
			"owner":"Owner",
			"notes":"Notes",
			"models":["m1"],
			"tts_sample_rate":16000,
			"tts_send_language":false,
			"usage_machine":"machine-1",
			"account":"private-account",
			"publish":true,
			"removed_preference":"gone",
			"api_key":"never-retain",
			"services":[{"_id":"key","url":"wss://secret.example.com/v1/live"}]
		}`),
	}
	r, mk := retainedVoiceShell(t, store, `{}`)
	next := retainedVoiceUpgrade(t, r, mk)
	got := savedConfigMap(t, next)
	for _, excluded := range []string{"usage_machine", "account", "publish", "removed_preference", "api_key", "services", "url"} {
		if _, ok := got[excluded]; ok {
			t.Fatalf("excluded key %q survived: %v", excluded, got)
		}
	}
	requireJSONValue(t, got, "owner", `"Owner"`)
	requireJSONValue(t, got, "notes", `"Notes"`)
	requireJSONValue(t, got, "models", `["m1"]`)
	requireJSONValue(t, got, "tts_sample_rate", `16000`)
	requireJSONValue(t, got, "tts_send_language", `false`)
}

func TestOrdinaryEntryMigrationUnchangedWithoutRetention(t *testing.T) {
	ctx := t.Context()
	store := newMemStore()
	r := NewRegistry(t.TempDir(), store, rot13{}, 202611100000)
	oldDir := t.TempDir()
	writePackage(t, oldDir, dormantManifest("1.0.0", retainedVoiceChange(retainedVoiceOldSchema, true)))
	pv, err := r.Preview(ctx, "dir:"+oldDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Install(ctx, pv.ID, pv.Digest, "test"); err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(`{"url":"wss://ordinary.example.com/v1/live","owner":"Owner","notes":"Notes"}`)
	if err := r.SetConfig(ctx, dormantID, config, "test"); err != nil {
		t.Fatal(err)
	}
	newDir := t.TempDir()
	writePackage(t, newDir, dormantManifest("1.1.0", retainedVoiceChange(retainedVoiceNewSchema, false)))
	up, err := r.Preview(ctx, "dir:"+newDir, dormantID)
	if err != nil {
		t.Fatal(err)
	}
	if !up.migrating {
		t.Fatal("expected the x-from migration path")
	}
	next, err := r.Upgrade(ctx, dormantID, up.ID, up.Digest, "test")
	if err != nil {
		t.Fatal(err)
	}
	got := savedConfigMap(t, next)
	requireJSONValue(t, got, "owner", `"Owner"`)
	requireJSONValue(t, got, "notes", `"Notes"`)
	services := retainedEntries(t, got, "services")
	if len(services) != 1 || services[0]["_id"] != "key" || services[0]["url"] != "wss://ordinary.example.com/v1/live" {
		t.Fatalf("ordinary migration changed: %#v", services)
	}
}

// TestVoiceEmptyShellReinstallRestoresFiveRetainedPreferences uses the published 1.3.1 manifest and the current
// marketplace manifest with all three x-from entry migrations, matching the reported v0.30.0 reproduction.
func TestVoiceEmptyShellReinstallRestoresFiveRetainedPreferences(t *testing.T) {
	ctx := t.Context()
	oldRaw, err := os.ReadFile(voiceOldManifest)
	if err != nil {
		t.Fatal(err)
	}
	oldManifest, err := Parse(oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	newRaw, err := os.ReadFile("../../../extensions/voice/persona-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	newManifest, err := Parse(newRaw)
	if err != nil {
		t.Fatal(err)
	}

	store := newRetainedPreferenceStore()
	store.retained["voice"] = retainedPreference{
		installedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		config: json.RawMessage(`{
			"owner":"Owner",
			"notes":"Notes",
			"models":["m1","m2"],
			"tts_sample_rate":24000,
			"tts_send_language":true
		}`),
	}
	r := NewRegistry(t.TempDir(), store, rot13{}, 202701010000)
	if err := r.AddBuiltin(oldManifest, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	r.AllowBuiltinHandoff("voice")
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	shell := r.Snapshot("voice").Record
	shell.Source, shell.Enabled, shell.Config = SourceBuiltin, false, json.RawMessage(`{}`)
	shell.InstalledAt = time.Now().UTC().Truncate(time.Microsecond)
	shell.UpdatedAt = shell.InstalledAt
	store.rows["voice"] = shell
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}

	pkgDir := voicePackageDir(t, newRaw)
	entries, err := os.ReadDir(filepath.Join(pkgDir, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{ManifestFile: string(newRaw)}
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(pkgDir, "bin", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files["bin/"+entry.Name()] = string(body)
	}
	archive := tarGz(t, files)
	sum := sha256.Sum256(archive)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) }))
	t.Cleanup(srv.Close)
	mk := officialTestMarket(t)
	spec, err := ParseMarket(mk.spec)
	if err != nil {
		t.Fatal(err)
	}
	entry := MarketEntry{Manifest: newRaw, Parsed: newManifest, Packages: []MarketPackage{{
		URL: srv.URL + "/voice.tar.gz", SHA256: hex.EncodeToString(sum[:]),
	}}}
	payload, err := json.Marshal(MarketIndex{MarketVersion: 1, Name: "Example", Extensions: []MarketEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	verified, err := ParseCatalog(mk.sign(payload), mk.key)
	if err != nil {
		t.Fatal(err)
	}
	pv, err := r.PreviewMarket(ctx, &Market{Spec: spec, Client: srv.Client(), TrustedKey: mk.key}, mk.id, &verified.Index.Extensions[0], "voice")
	if err != nil {
		t.Fatalf("voice upgrade preview: %v", err)
	}
	if !pv.migrating {
		t.Fatal("expected the real voice manifest to declare x-from migrations")
	}
	next, err := r.Upgrade(ctx, "voice", pv.ID, pv.Digest, "test")
	if err != nil {
		t.Fatalf("voice reinstall: %v", err)
	}
	got := savedConfigMap(t, next)
	requireJSONValue(t, got, "owner", `"Owner"`)
	requireJSONValue(t, got, "notes", `"Notes"`)
	requireJSONValue(t, got, "models", `["m1","m2"]`)
	requireJSONValue(t, got, "tts_sample_rate", `24000`)
	requireJSONValue(t, got, "tts_send_language", `true`)
	if len(got) != 5 {
		t.Fatalf("unexpected voice config keys: %v", got)
	}
	if _, ok := store.retained["voice"]; ok {
		t.Fatal("voice retained row was not consumed")
	}
}
