package invokehttp

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/nwverse/persona/server/internal/extension"
)

// Begin runs the pre-forward decision for an extension route and writes the refusal itself. The caller forwards only
// for PassAllow/PassNone.
func Begin(w http.ResponseWriter, r *http.Request, reg *extension.Registry, role, caller, id, rest string) (int, Target) {
	tg, ok := ParseTarget(r.URL.EscapedPath())
	if !ok {
		tg = RouteTarget(id, rest)
	}
	return Guard(w, r, reg, role, caller, tg, false, true), tg
}

// Started rechecks the decision after the extension program started; false means the call must not be forwarded.
func Started(w http.ResponseWriter, r *http.Request, reg *extension.Registry, role, caller string, tg Target, current bool) bool {
	return Guard(w, r, reg, role, caller, tg, true, current) == PassAllow
}

// ProgramFailure writes extension_not_called for an allowed invoke call whose program is missing or failed to start.
// It reports whether it answered, so the caller returns instead of its ordinary not-found/bad-gateway response.
func ProgramFailure(w http.ResponseWriter, gate int, id string, startErr error) bool {
	if gate != PassAllow {
		return false
	}
	if startErr != nil {
		NotCalled(w, fmt.Errorf("plugin %s could not be started: %w", id, startErr))
		return true
	}
	NotCalled(w, errors.New("registered endpoint has no running program"))
	return true
}
