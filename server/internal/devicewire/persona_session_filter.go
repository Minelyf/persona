package devicewire

// PersonaSessionFilter is a devices manager's override of its computers' file defaults
// (machines[].persona_started_sessions_only): the Persona-only session filter, kept in the manager's settings
// (internal/devices persona_session_filter.go).
type PersonaSessionFilter string

const (
	PersonaSessionFilterDefault PersonaSessionFilter = ""
	PersonaSessionFilterOn      PersonaSessionFilter = "on"
	PersonaSessionFilterOff     PersonaSessionFilter = "off"
)

func PersonaSessionFilterOf(on bool) PersonaSessionFilter {
	if on {
		return PersonaSessionFilterOn
	}
	return PersonaSessionFilterOff
}

// The filter's routes: {on, configured}; PUT takes {on} from a device with full credentials. The hub relays them to
// the manager the request names, else the default one (#18480).
const (
	PersonaSessionFilterGetRoute = "GET /api/v1/machines/persona-session-filter"
	PersonaSessionFilterPutRoute = "PUT /api/v1/machines/persona-session-filter"
)

func init() {
	Routes = append(Routes, PersonaSessionFilterGetRoute, PersonaSessionFilterPutRoute)
}
