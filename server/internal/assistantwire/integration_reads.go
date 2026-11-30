package assistantwire

import "context"

// These in-process records carry the owning extension manager's settings metadata to the assistant projection.
// The HTTP contract is defined separately by the integrations projection schema.
type IntegrationExtensionRead struct {
	ID                IntegrationResourceID
	Name              string
	Origin            IntegrationOrigin
	Availability      IntegrationAvailability
	Contributions     map[string][]string
	ChannelConnectors []string
	ReadOnly          bool
}

type IntegrationConnectorRead struct {
	ID             IntegrationResourceID
	Name           string
	Availability   IntegrationAvailability
	OwnerExtension IntegrationResourceID // the extension that registered this connector, if one did
	Builtin        bool                  // the host owns this registration
	StoresData     bool
}

type IntegrationSubscriptionRead struct {
	ID           IntegrationResourceID
	Name         string
	Connector    IntegrationResourceID
	Extension    IntegrationResourceID
	Availability IntegrationAvailability
	Push         bool
	AlertState   IntegrationSubscriptionAlertState
	AlertMessage string
}

type IntegrationServiceRead struct {
	ID            IntegrationResourceID
	Name          string
	ModuleFeature string
	// Registered children of this service. Older subscriptions can refer to the connector while it is off.
	Channel              IntegrationResourceID
	Connector            IntegrationResourceID
	Capability           IntegrationFilterCapability
	Availability         IntegrationAvailability
	CredentialsReadOnly  bool
	InboxAndSync         bool
	ExternalSources      bool
	LegacyConnectorAlias bool // the HTTP service also owns the old connector address without a connector registration
}

// IntegrationServiceRegistration describes ownership without probing a service. Its metadata includes any
// module-off state, which determines whether a service occupies its legacy channel address.
type IntegrationServiceRegistration struct {
	IntegrationServiceRead
	Probe func(context.Context) (IntegrationAvailability, bool)
}

func (r IntegrationServiceRegistration) Read(ctx context.Context) IntegrationServiceRead {
	v := r.IntegrationServiceRead
	if r.Probe != nil {
		v.Availability, v.CredentialsReadOnly = r.Probe(ctx)
	}
	return v
}
