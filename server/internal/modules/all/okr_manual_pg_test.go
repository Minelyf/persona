//go:build !persona_without_task_workspace && !persona_core_only

package all

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/kernel"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/modules/task-workspace"
)

var pgOkrTemplate = sync.OnceValues(func() (string, error) {
	ctx := context.Background()
	u, err := dbtest.Template(ctx, os.Getenv(dbtest.Env))
	if err != nil {
		return "", err
	}
	d, err := db.Open(ctx, u, db.ManagerSet)
	if err != nil {
		return "", err
	}
	d.Close()
	return db.DatabaseName(u), nil
})

func pgOkrDB(t *testing.T) *db.DB {
	t.Helper()
	base := os.Getenv(dbtest.Env)
	if base == "" {
		t.Skip("PERSONA_TEST_DATABASE_URL not set")
	}
	template, err := pgOkrTemplate()
	if err != nil {
		t.Fatal(err)
	}
	u, err := dbtest.Copy(t.Context(), base, template)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dbtest.Return(dbtest.ForTest(context.Background(), t.Name()), base, u); err != nil {
			t.Logf("dbtest: database not reused: %v", err)
		}
	})
	d, err := db.Open(t.Context(), u, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

// pgOkrSpaceRecords binds the kernel record engine to the task-workspace
// module space, exactly as the manager host does for a loaded module.
type pgOkrSpaceRecords struct {
	space   modapi.RecordSpace
	backend modapi.RecordBackend
}

func (r pgOkrSpaceRecords) Get(ctx context.Context, q modapi.RecordGetQuery) (modapi.RecordGetResult, error) {
	return r.backend.GetRecords(ctx, r.space, q)
}
func (r pgOkrSpaceRecords) Scan(ctx context.Context, q modapi.RecordScanQuery) (modapi.RecordScanResult, error) {
	return r.backend.ScanRecords(ctx, r.space, q)
}
func (r pgOkrSpaceRecords) Commit(ctx context.Context, b modapi.RecordCommitRequest) (modapi.RecordCommitResult, error) {
	return r.backend.CommitRecords(ctx, r.space, b)
}

type pgOkrConfig struct {
	modapi.WorkspaceConfigPort
	mu   sync.Mutex
	dirs []modapi.WorkspaceDirection
}

func (c *pgOkrConfig) CheckTarget(http.ResponseWriter, *http.Request) bool { return true }
func (c *pgOkrConfig) WriteError(w http.ResponseWriter, _ error) {
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}
func (c *pgOkrConfig) Direction(_ context.Context, id modapi.WorkspaceDirectionID) (modapi.WorkspaceDirection, error) {
	for _, d := range c.dirs {
		if d.ID == id {
			return d, nil
		}
	}
	return modapi.WorkspaceDirection{}, errors.New("direction not visible")
}
func (c *pgOkrConfig) Directions(context.Context) ([]modapi.WorkspaceDirection, error) {
	return c.dirs, nil
}

type pgOkrTodos struct {
	modapi.TodoPort
	config modapi.WorkspaceConfigPort
}

func (t *pgOkrTodos) WorkspaceConfig() modapi.WorkspaceConfigPort { return t.config }
func (t *pgOkrTodos) WorkspaceOrchestration() modapi.WorkspaceOrchestrationPort {
	return struct {
		modapi.WorkspaceOrchestrationPort
	}{}
}
func (t *pgOkrTodos) WorkspaceGovernance() modapi.WorkspaceGovernancePort {
	return struct{ modapi.WorkspaceGovernancePort }{}
}

type pgOkrPrompts struct{}

func (pgOkrPrompts) ToolPrompt(name string) (string, modapi.ToolSchema) {
	return name, modapi.ToolSchema(`{"type":"object"}`)
}
func (pgOkrPrompts) Translate(_, key string, _ map[string]any) string { return key }

type pgOkrHost struct {
	modapi.Host
	mux     *http.ServeMux
	records modapi.RecordsPort
	todos   modapi.TodoPort
	jobs    map[string]func(context.Context) error
}

func (h *pgOkrHost) AddHubRoute(pattern string, handler http.HandlerFunc) error {
	h.mux.HandleFunc(pattern, handler)
	return nil
}
func (h *pgOkrHost) AddBackgroundJob(name string, run func(context.Context) error) error {
	if h.jobs == nil {
		h.jobs = map[string]func(context.Context) error{}
	}
	h.jobs[name] = run
	return nil
}
func (h *pgOkrHost) AddMCPTool(modapi.MCPTool) error            { return nil }
func (h *pgOkrHost) AddSetting(modapi.Setting) error            { return nil }
func (h *pgOkrHost) Logf(string, ...any)                        {}
func (h *pgOkrHost) Prompts() modapi.PromptPort                 { return pgOkrPrompts{} }
func (h *pgOkrHost) OwnerUtterances() modapi.OwnerUtterancePort { return nil }
func (h *pgOkrHost) Tasks() modapi.TaskPort                     { return nil }
func (h *pgOkrHost) Todos() modapi.TodoPort                     { return h.todos }
func (h *pgOkrHost) Records() modapi.RecordsPort                { return h.records }

type pgOkrEnv struct {
	t         *testing.T
	server    *httptest.Server
	host      *pgOkrHost
	direction string
	tenure    string
	key       string
	db        *db.DB
}

func newPgOkrEnv(t *testing.T, name string) *pgOkrEnv {
	t.Helper()
	database := pgOkrDB(t)

	direction := "pg-" + name
	tenure := "term"
	dirs := []modapi.WorkspaceDirection{{
		ID: modapi.WorkspaceDirectionID(direction), TenureID: modapi.WorkspaceTenureID(tenure),
	}}
	config := &pgOkrConfig{dirs: dirs}
	backend := kernel.NewRecordBackend("pg-okr-test", func() platform.Store { return database })
	records := pgOkrSpaceRecords{
		space: modapi.RecordSpace{
			ModuleID:    "task-workspace",
			Collections: []string{"okr_state", "okr_observations", "okr_evidence", "okr_rollups"},
		},
		backend: backend,
	}
	host := &pgOkrHost{
		mux:     http.NewServeMux(),
		records: records,
		todos:   &pgOkrTodos{config: config},
	}
	if err := (taskworkspace.Module{}).Register(host); err != nil {
		t.Fatalf("register module: %v", err)
	}

	env := &pgOkrEnv{
		t: t, server: httptest.NewServer(host.mux), host: host,
		direction: direction, tenure: tenure, key: "b/" + direction + "/" + tenure, db: database,
	}
	t.Cleanup(env.server.Close)
	return env
}

func (e *pgOkrEnv) url(path string) string {
	return e.server.URL + modapi.TaskWorkspacePath + "/okr/directions/" + e.direction + path
}

func (e *pgOkrEnv) raw(method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, e.url(path), reader)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set(assistantwire.RoleHeader, "full")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var decoded map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&decoded)
	return resp.StatusCode, decoded
}

// TestPostgresOkrLegacyRecordsRemainReadOnly seeds rows in the four retired
// collections directly and proves the retained read-only board GET never
// writes, updates or removes them. The write/collection endpoints are gone.
func TestPostgresOkrLegacyRecordsRemainReadOnly(t *testing.T) {
	e := newPgOkrEnv(t, "readonly")
	ctx := t.Context()
	collections := []string{"okr_state", "okr_observations", "okr_evidence", "okr_rollups"}

	var ops []modapi.RecordOperation
	for ci, collection := range collections {
		for i := range 3 {
			key := fmt.Sprintf("legacy/%d/%d", ci, i)
			data, err := json.Marshal(map[string]any{"series_id": "old", "value": i})
			if err != nil {
				t.Fatal(err)
			}
			ops = append(ops, modapi.RecordOperation{
				Op:         modapi.RecordOpPut,
				Collection: modapi.RecordCollection(collection),
				Key:        modapi.RecordLogicalKey(key),
				Expected:   0,
				Data:       data,
			})
		}
	}
	if _, err := e.host.records.Commit(ctx, modapi.RecordCommitRequest{Ops: ops}); err != nil {
		t.Fatalf("seed legacy records: %v", err)
	}
	before := map[string]map[string][]byte{}
	for _, collection := range collections {
		before[collection] = scanPgOkrCollection(t, e, collection)
	}

	status, body := e.raw(http.MethodGet, "", nil)
	if status != http.StatusOK {
		t.Fatalf("read-only board status %d: %v", status, body)
	}

	for _, collection := range collections {
		after := scanPgOkrCollection(t, e, collection)
		if !reflect.DeepEqual(before[collection], after) {
			t.Fatalf("collection %s changed after read: before=%v after=%v", collection, before[collection], after)
		}
	}
}

// TestPostgresOkrCollectionEndpointsAndJobRemoved proves the old OKR write
// HTTP surface and the reconcile background job are gone. Schedule execution
// isolation itself is covered in the assistant/schedule package.
func TestPostgresOkrCollectionEndpointsAndJobRemoved(t *testing.T) {
	e := newPgOkrEnv(t, "removed")

	if _, ok := e.host.jobs["okr-collection-reconcile"]; ok {
		t.Fatal("okr-collection-reconcile job still registered")
	}

	removed := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/cycles"},
		{http.MethodPut, "/controls"},
		{http.MethodPost, "/collection/authorize"},
		{http.MethodPost, "/collection/run"},
		{http.MethodPost, "/observations"},
		{http.MethodPost, "/artifacts"},
		{http.MethodGet, "/history"},
		{http.MethodGet, "/guidance"},
		{http.MethodPost, "/proposals"},
		{http.MethodPost, "/proposals/current/decide"},
		{http.MethodPost, "/cycles/cycle/rollover"},
		{http.MethodPost, "/guidance/unmute"},
		{http.MethodPost, "/guidance"},
	}
	for _, tc := range removed {
		status, body := e.raw(tc.method, tc.path, map[string]any{})
		if status != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404 (%v)", tc.method, tc.path, status, body)
		}
	}

	// The single retained read endpoint still exists.
	status, _ := e.raw(http.MethodGet, "", nil)
	if status != http.StatusOK {
		t.Fatalf("retained GET board status %d, want 200", status)
	}
}

func scanPgOkrCollection(t *testing.T, e *pgOkrEnv, collection string) map[string][]byte {
	t.Helper()
	result, err := e.host.records.Scan(t.Context(), modapi.RecordScanQuery{
		Collection: modapi.RecordCollection(collection),
		Order:      modapi.RecordScanSortAsc,
		Limit:      modapi.RecordScanLimit,
	})
	if err != nil {
		t.Fatalf("scan %s: %v", collection, err)
	}
	rows := make(map[string][]byte, len(result.Records))
	for _, record := range result.Records {
		rows[string(record.Key)] = append([]byte(nil), record.Data...)
	}
	return rows
}
