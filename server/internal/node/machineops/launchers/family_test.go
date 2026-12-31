package launchers

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
)

// A managed row that declares an alias resolves to the family the alias belongs to.
func TestResolveLauncherPlanCanonicalizesManagedAlias(t *testing.T) {
	n := testConfig(t.TempDir(), t.TempDir())
	r := &agentexec.Registry{}
	if err := agentexec.RegisterBuiltins(r); err != nil {
		t.Fatal(err)
	}

	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "my-codex", Agent: "codex-cli", BaseURL: "https://example.invalid"}})
	plan, err := n.Resolver(r, "", n.Probe).Plan(context.Background(), proto.Launcher{Name: "my-codex"}, agentexec.HealthProbe)
	if err != nil || plan.Adapter.Family != agentexec.FamilyCodex {
		t.Fatalf("family=%q err=%v", plan.Adapter.Family, err)
	}
}
