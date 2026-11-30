package devices

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/nodeproto"
)

type personaFilterTestStore struct{ dirsStore }

func (s personaFilterTestStore) OlderPersonaStarts(_ context.Context, machine string) ([]string, error) {
	return []string{machine + "-old-start"}, nil
}

func supportPersonaFilter(m *Machine) {
	m.mu.Lock()
	m.info.Protocol = nodeproto.Version
	m.info.Capabilities = []string{nodeproto.PersonaStartedSessionsOnly}
	m.mu.Unlock()
}

func TestPersonaSessionFilterOverridesAllMachineDefaults(t *testing.T) {
	d, store, first, _ := dirsHub(t)
	d.opts.Store = personaFilterTestStore{dirsStore{store}}
	second := newMachine(d, MachineConfig{ID: "other", PersonaStartedSessionsOnly: true})
	if first.personaSessionFilter(t.Context()) || !second.personaSessionFilter(t.Context()) {
		t.Fatal("unset manager preference should keep the two file defaults")
	}
	for _, m := range []*Machine{first, second} {
		f := connectDirsNode(t, m)
		supportPersonaFilter(m)
		if err := d.opts.Store.PutSetting(t.Context(), personaSessionFilterKey, true); err != nil {
			t.Fatal(err)
		}
		m.applyPersonaSessionFilter(t.Context())
		m.configureNode(t.Context(), m.peer, nil, true)
		if err := d.opts.Store.PutSetting(t.Context(), personaSessionFilterKey, false); err != nil {
			t.Fatal(err)
		}
		m.applyPersonaSessionFilter(t.Context())
		f.mu.Lock()
		const key = "persona_started_sessions_only"
		wantOlder := `["` + m.cfg.ID + `-old-start"]`
		if len(f.configure) != 3 || string(f.configure[0][key]) != "true" || string(f.configure[0]["older_persona_starts"]) != wantOlder ||
			string(f.configure[1][key]) != "true" || string(f.configure[2][key]) != "false" {
			t.Errorf("%s live and reconnect configurations = %v", m.cfg.ID, f.configure)
		}
		f.mu.Unlock()
	}
}

// The switch is the manager's (#18480, moved from the hub): GET / PUT keep it in the manager's settings, a PUT reaches
// its connected computers at once and tells the apps, and a device without full credentials cannot change it.
func TestPersonaSessionFilterRoutes(t *testing.T) {
	d, store, m, _ := dirsHub(t)
	d.opts.Store = personaFilterTestStore{dirsStore{store}}
	f := connectDirsNode(t, m)
	supportPersonaFilter(m)
	mux := d.Handler(http.NotFoundHandler())
	const path = "/api/v1/machines/persona-session-filter"
	if code, body := call(t, mux, "GET", path, ""); code != http.StatusOK || body["configured"] != false || body["on"] != false {
		t.Fatalf("unset filter = %d %v", code, body)
	}
	if code, _ := call(t, mux, "PUT", path, `{}`); code != http.StatusBadRequest {
		t.Fatalf("missing on = %d", code)
	}
	req := httptest.NewRequest("PUT", path, strings.NewReader(`{"on":true}`))
	req.Header.Set(assistantwire.RoleHeader, "answer")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an answer-only device changed the filter: %d", rec.Code)
	}
	for i, choice := range []struct {
		json string
		on   bool
	}{{`{"on":true}`, true}, {`{"on":false}`, false}} {
		if code, body := call(t, mux, "PUT", path, choice.json); code != http.StatusOK || body["configured"] != true || body["on"] != choice.on {
			t.Fatalf("save filter = %d %v", code, body)
		}
		if code, body := call(t, mux, "GET", path, ""); code != http.StatusOK || body["configured"] != true || body["on"] != choice.on {
			t.Fatalf("saved filter = %d %v", code, body)
		}
		eventually(t, 2*time.Second, "the computer configured with the switch", func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.configure) == i+1 && string(f.configure[i]["persona_started_sessions_only"]) == map[bool]string{true: "true", false: "false"}[choice.on]
		})
		if got := d.host().broadcastsOf("persona_session_filter"); len(got) != i+1 {
			t.Fatalf("apps told %d times, want %d", len(got), i+1)
		}
	}
}
