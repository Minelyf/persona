package assembly

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
)

func wantDomainDefect(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		got := recover()
		if d, ok := got.(defect.Defect); !ok || !strings.Contains(d.Error(), want) {
			t.Errorf("got %v, want a defect containing %q", got, want)
		}
	}()
	f()
}

func TestDomainEntriesValidateAtRegistration(t *testing.T) {
	t.Parallel()
	var entries DomainEntries[*domainHost]
	module, loop := seam.NewModuleName("example"), seam.NewLoopName("example")
	routes := func(*domainHost) {}
	run := func(*domainHost, context.Context) {}
	wantDomainDefect(t, "assistant.registerRoutes: a ModuleName", func() { entries.Routes(seam.ModuleName{}, routes) })
	wantDomainDefect(t, "assistant.registerRoutes: the route function is nil", func() { entries.Routes(module, nil) })
	wantDomainDefect(t, "assistant.registerLoop: a LoopName", func() { entries.Loop(seam.LoopName{}, run) })
	wantDomainDefect(t, "assistant.registerLoop: the loop function is nil", func() { entries.Loop(loop, nil) })
	entries.Routes(module, routes)
	entries.Loop(loop, run)
	wantDomainDefect(t, "assistant.registerRoutes: the module name is registered twice", func() { entries.Routes(module, routes) })
	wantDomainDefect(t, "assistant.registerLoop: the loop name is registered twice", func() { entries.Loop(loop, run) })
}

type domainHost struct {
	kernel   seam.Kernel
	patterns []string
	started  chan context.Context
}

func (h *domainHost) Install(r seam.Route) { r.Accept(h) }
func (h *domainHost) VisitRoute(pattern string, _ http.HandlerFunc) {
	h.patterns = append(h.patterns, pattern)
}
func (*domainHost) Full(*http.Request) bool                 { return true }
func (*domainHost) Write(http.ResponseWriter, error, error) {}
func (*domainHost) Report(*http.Request, defect.Defect)     {}

func (h *domainHost) through(k seam.Kernel, routes func(*domainHost)) {
	h.kernel = k
	defer func() { h.kernel = seam.Kernel{} }()
	routes(h)
}

func (h *domainHost) run(ctx context.Context, loop func(*domainHost, context.Context)) { loop(h, ctx) }

func TestDomainEntriesBindEachRegistry(t *testing.T) {
	t.Parallel()
	var entries DomainEntries[*domainHost]
	patterns := assistantwire.Routes[:2]
	for i, name := range []string{"first", "second"} {
		entries.Routes(seam.NewModuleName(name), func(h *domainHost) {
			h.kernel.Route(seam.NewRoute(patterns[i], func(http.ResponseWriter, *http.Request) {}))
		})
	}
	loop := seam.NewLoopName("example")
	entries.Loop(loop, func(h *domainHost, ctx context.Context) { h.started <- ctx })
	for range 2 {
		h := &domainHost{started: make(chan context.Context, 1)}
		reg := seam.NewRegistry(h, h, h, h)
		entries.Register(reg, h.through, h.run)
		if !slices.Equal(h.patterns, patterns) || len(h.started) != 0 {
			t.Fatalf("installed %v and started %d loops before Run", h.patterns, len(h.started))
		}
		wantDomainDefect(t, `module "first" is registered twice`, func() {
			reg.Register(domainModule{seam.NewModuleName("first"), func(seam.Kernel) {}})
		})
		wantDomainDefect(t, `registered twice, by "second" and "other"`, func() {
			reg.Register(domainModule{seam.NewModuleName("other"), func(k seam.Kernel) {
				k.Route(seam.NewRoute(patterns[1], func(http.ResponseWriter, *http.Request) {}))
			}})
		})
		wantDomainDefect(t, `loop "example" is registered twice, by "assistant-loops" and "third"`, func() {
			reg.Register(domainModule{seam.NewModuleName("third"), func(k seam.Kernel) {
				k.Loop(loop, func(context.Context) {})
			}})
		})
		reg.Seal()
		reg.StartLoops(t.Context())
		select {
		case ctx := <-h.started:
			if ctx != t.Context() {
				t.Error("loop received a different context")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("loop did not start on this service")
		}
	}
}
