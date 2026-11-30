package assistant

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/extmgr"
)

// The projection reads the settings of the manager in this process. The request can select an owner at the hub,
// while every ref here is stamped with the identity this assistant was started with.
type integrationReads interface {
	IntegrationExtensions(context.Context) ([]assistantwire.IntegrationExtensionRead, error)
	IntegrationChannels(context.Context) ([]channel.View, error)
	IntegrationConnectors(context.Context) ([]assistantwire.IntegrationConnectorRead, error)
	IntegrationSubscriptions(context.Context) ([]assistantwire.IntegrationSubscriptionRead, error)
	IntegrationServices(context.Context) []assistantwire.IntegrationServiceRead
	IntegrationServiceRegistrations(context.Context) []assistantwire.IntegrationServiceRegistration
	IntegrationConfiguration(context.Context, string) ([]string, error)
}

var _ integrationReads = (*extmgr.Manager)(nil)

type integrationRoutes struct{ s *Service }

func (integrationRoutes) Name() seam.ModuleName { return seam.NewModuleName("integrations-projection") }

func (x integrationRoutes) Register(k seam.Kernel) {
	for _, route := range []struct {
		pattern string
		serve   http.HandlerFunc
	}{
		{assistantwire.IntegrationsCatalogRoute, x.catalog},
		{assistantwire.IntegrationsDetailRoute, x.detail},
	} {
		k.Route(seam.NewRoute(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			// The underlying settings reads are for full-access clients. A composite read keeps that boundary.
			if !k.Full(r) {
				apierr.Write(w, http.StatusForbidden, errors.New(http.StatusText(http.StatusForbidden)))
				return
			}
			route.serve(w, withRequestLang(r))
		}))
	}
}

func (x integrationRoutes) catalog(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), integrationReadTimeout)
	defer cancel()
	reads := x.reader()
	reads.load(ctx, integrationCollectionReads|readIntegrationServiceStatus)
	apierr.WriteJSON(w, newIntegrationBook(reads.manager, reads.input).catalog())
}

func (x integrationRoutes) detail(w http.ResponseWriter, r *http.Request) {
	key := integrationKey{kind: assistantwire.IntegrationKind(r.PathValue("kind")), id: assistantwire.IntegrationResourceID(r.PathValue("id"))}
	if !key.kind.Valid() {
		apierr.Write(w, http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound)))
		return
	}
	reads := x.reader()
	ctx, cancel := context.WithTimeout(r.Context(), integrationReadTimeout)
	book, availability := reads.detail(ctx, key)
	cancel()
	if node := book.nodes[book.canonical(key)]; node != nil {
		sections := book.sections(r.Context(), node, x.s.integrationReads)
		apierr.WriteJSON(w, assistantwire.IntegrationDetail{Item: book.displayItem(node), Sections: sections,
			Availability: book.detailAvailability(node, availability)})
		return
	}
	if book.failed(key.kind) {
		apierr.WriteCode(w, http.StatusServiceUnavailable, "unavailable", errors.New(http.StatusText(http.StatusServiceUnavailable)))
		return
	}
	apierr.Write(w, http.StatusNotFound, errors.New(http.StatusText(http.StatusNotFound)))
}

// Each source reads independently with a shorter deadline than the hub relay. The connector and channel readers
// pass the deadline to their status calls.
const integrationReadTimeout = 4 * time.Second

const (
	readIntegrationExtensions uint8 = 1 << iota
	readIntegrationChannels
	readIntegrationConnectors
	readIntegrationSubscriptions
	readIntegrationServiceRegistrations
	readIntegrationServiceStatus
	integrationCollectionReads = readIntegrationExtensions | readIntegrationChannels | readIntegrationConnectors | readIntegrationSubscriptions
)

// integrationReader owns a request's inputs. A dependent read reuses the results of earlier reads in the same request.
type integrationReader struct {
	manager  assistantwire.IntegrationManagerID
	source   integrationReads
	loaded   uint8
	input    integrationInput
	services []assistantwire.IntegrationServiceRegistration
}

func (x integrationRoutes) reader() integrationReader {
	id := x.s.id
	if id == "" {
		id = assistantwire.AssistantID
	}
	out := integrationReader{manager: assistantwire.IntegrationManagerID(id), source: x.s.integrationReads}
	if out.source == nil {
		out.input = integrationInput{extensionsErr: errIntegrationRead, channelsErr: errIntegrationRead,
			connectorsErr: errIntegrationRead, subscriptionsErr: errIntegrationRead}
	}
	return out
}

func (r *integrationReader) load(ctx context.Context, wanted uint8) {
	needed := wanted &^ r.loaded
	r.loaded |= needed
	if r.source == nil {
		return
	}
	var reads sync.WaitGroup
	if needed&readIntegrationExtensions != 0 {
		reads.Go(func() { r.input.extensions, r.input.extensionsErr = r.source.IntegrationExtensions(ctx) })
	}
	if needed&readIntegrationChannels != 0 {
		reads.Go(func() { r.input.channels, r.input.channelsErr = r.source.IntegrationChannels(ctx) })
	}
	if needed&readIntegrationConnectors != 0 {
		reads.Go(func() { r.input.connectors, r.input.connectorsErr = r.source.IntegrationConnectors(ctx) })
	}
	if needed&readIntegrationSubscriptions != 0 {
		reads.Go(func() { r.input.subscriptions, r.input.subscriptionsErr = r.source.IntegrationSubscriptions(ctx) })
	}
	if needed&readIntegrationServiceStatus != 0 {
		reads.Go(func() { r.input.services = r.source.IntegrationServices(ctx) })
	} else if needed&readIntegrationServiceRegistrations != 0 {
		reads.Go(func() {
			r.services = r.source.IntegrationServiceRegistrations(ctx)
			r.input.services = make([]assistantwire.IntegrationServiceRead, 0, len(r.services))
			for _, service := range r.services {
				r.input.services = append(r.input.services, service.IntegrationServiceRead)
			}
		})
	}
	reads.Wait()
}

func (r *integrationReader) detail(ctx context.Context, key integrationKey) (*integrationBook, uint8) {
	lookup := r.lookup(ctx, key)
	root := lookup.canonical(key)
	if lookup.nodes[root] == nil {
		return lookup, r.loaded
	}
	// An alias opens the same view as its owner. Read the sources that can contribute sections or alerts to that owner.
	switch root.kind {
	case assistantwire.IntegrationKindExtension:
		needed := integrationCollectionReads | readIntegrationServiceRegistrations
		r.load(ctx, needed)
		return newIntegrationBook(r.manager, r.input), needed
	case assistantwire.IntegrationKindService:
		return r.serviceDetail(ctx, root.id)
	case assistantwire.IntegrationKindConnector:
		r.load(ctx, readIntegrationSubscriptions)
		input := r.input
		input.connectors = integrationMatching(input.connectors, func(v assistantwire.IntegrationConnectorRead) bool { return v.ID == root.id })
		input.subscriptions = integrationMatching(input.subscriptions, func(v assistantwire.IntegrationSubscriptionRead) bool {
			return !v.Push && v.Connector == root.id
		})
		return newIntegrationBook(r.manager, input), r.loaded
	default:
		return lookup, r.loaded
	}
}

// lookup resolves the requested address before reading anything solely needed to render its owner.
func (r *integrationReader) lookup(ctx context.Context, key integrationKey) *integrationBook {
	switch key.kind {
	case assistantwire.IntegrationKindService, assistantwire.IntegrationKindChannel, assistantwire.IntegrationKindConnector:
		r.load(ctx, readIntegrationServiceRegistrations)
		services := newIntegrationBook(r.manager, r.input)
		if key.kind == assistantwire.IntegrationKindService || services.nodes[key] != nil {
			return services
		}
	}
	var input integrationInput
	switch key.kind {
	case assistantwire.IntegrationKindExtension:
		r.load(ctx, readIntegrationExtensions)
		input = r.input
		input.extensions = integrationMatching(input.extensions, func(v assistantwire.IntegrationExtensionRead) bool { return v.ID == key.id })
	case assistantwire.IntegrationKindChannel:
		r.load(ctx, readIntegrationChannels)
		input = r.input
		input.channels = integrationMatching(input.channels, func(v channel.View) bool {
			return assistantwire.IntegrationResourceID(v.ID) == key.id
		})
	case assistantwire.IntegrationKindConnector:
		r.load(ctx, readIntegrationConnectors)
		input = r.input
		input.connectors = integrationMatching(input.connectors, func(v assistantwire.IntegrationConnectorRead) bool { return v.ID == key.id })
	case assistantwire.IntegrationKindSubscription, assistantwire.IntegrationKindPushSource:
		r.load(ctx, readIntegrationSubscriptions)
		push := key.kind == assistantwire.IntegrationKindPushSource
		subscriptions := integrationMatching(r.input.subscriptions, func(v assistantwire.IntegrationSubscriptionRead) bool {
			return v.ID == key.id && v.Push == push
		})
		if !push && r.input.subscriptionsErr == nil && len(subscriptions) != 0 {
			r.load(ctx, readIntegrationConnectors|readIntegrationServiceRegistrations)
		}
		input = r.input
		input.subscriptions = subscriptions
		input.connectors = integrationMatching(input.connectors, func(v assistantwire.IntegrationConnectorRead) bool {
			for _, subscription := range subscriptions {
				if v.ID == subscription.Connector {
					return true
				}
			}
			return false
		})
	}
	lookup := newIntegrationBook(r.manager, input)
	if lookup.usesExtensionOwnership {
		r.load(ctx, readIntegrationExtensions)
		input.extensions, input.extensionsErr = r.input.extensions, r.input.extensionsErr
		return newIntegrationBook(r.manager, input)
	}
	return lookup
}

func (r *integrationReader) serviceDetail(ctx context.Context, id assistantwire.IntegrationResourceID) (*integrationBook, uint8) {
	var needed uint8
	var connector assistantwire.IntegrationResourceID
	var probe sync.WaitGroup
	for i, service := range r.services {
		if service.ID != id {
			continue
		}
		connector = service.Connector
		if connector != "" {
			needed = readIntegrationSubscriptions
			if !service.LegacyConnectorAlias {
				needed |= readIntegrationConnectors
			}
		}
		probe.Go(func() { r.input.services[i] = service.Read(ctx) })
		break
	}
	r.load(ctx, needed)
	probe.Wait()
	input := integrationInput{services: r.input.services}
	if needed&readIntegrationConnectors != 0 {
		input.connectorsErr = r.input.connectorsErr
		input.connectors = integrationMatching(r.input.connectors, func(v assistantwire.IntegrationConnectorRead) bool { return v.ID == connector })
	}
	if needed&readIntegrationSubscriptions != 0 {
		input.subscriptionsErr = r.input.subscriptionsErr
		input.subscriptions = integrationMatching(r.input.subscriptions, func(v assistantwire.IntegrationSubscriptionRead) bool {
			return !v.Push && v.Connector == connector
		})
	}
	return newIntegrationBook(r.manager, input), needed | readIntegrationServiceStatus
}

func integrationMatching[T any](values []T, match func(T) bool) []T {
	var out []T
	for _, value := range values {
		if match(value) {
			out = append(out, value)
		}
	}
	return out
}
