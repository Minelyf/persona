package node

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSourcePermissionDeliveryRequiresInitialManagerNegotiation(t *testing.T) {
	offer := json.RawMessage(`{"manager_features":["source_permissions_v1","session_list_patch_v1"]}`)
	for _, tc := range []struct {
		name        string
		first, next json.RawMessage
		want        bool
	}{
		{"omitted", nil, offer, false},
		{"null", json.RawMessage(`null`), offer, false},
		{"empty object", json.RawMessage(`{}`), offer, false},
		{"version probe", json.RawMessage(`{"claude_version_only":true}`), offer, true},
		{"explicit opt-in", offer, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, _ := testNode(t)
			for _, params := range []json.RawMessage{tc.first, tc.next} {
				if _, err := n.handle(t.Context(), "node.info", params); err != nil {
					t.Fatal(err)
				}
			}
			if got := n.sourceSend.Load(); got == nil || *got != tc.want {
				t.Errorf("source delivery did not retain the initial handshake decision, want %v", tc.want)
			}
			if !n.managerListPatch.Load() {
				t.Fatal("the first feature list did not enable session patches")
			}
			if !tc.want {
				_, err := n.handle(t.Context(), nodeproto.SourceSend, json.RawMessage(`{}`))
				if rpcCode(err) != "source_permissions_not_negotiated" {
					t.Fatalf("source delivery should be refused, got %v", err)
				}
			}
		})
	}
}

func TestLocalHelloDefersOnlyNegotiatedClaudeVersion(t *testing.T) {
	n, _ := testNode(t)
	old := claudeVersionOf
	defer func() { claudeVersionOf = old }()
	calls := 0
	claudeVersionOf = func(context.Context) string { calls++; return "2.1.320" }
	ask := func(raw string) proto.NodeInfo {
		t.Helper()
		v, err := n.handle(t.Context(), "node.info", json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v.(proto.NodeInfo)
	}
	const feature = "deferred_claude_version_v1"
	first := ask(`{"manager_features":["deferred_claude_version_v1"]}`)
	if calls != 0 || first.ClaudeVersion != "" || !slices.Contains(first.Capabilities, feature) || first.Protocol == 0 {
		t.Fatalf("handshake ran %d shell probes or failed to negotiate", calls)
	}
	second := ask(`{"claude_version_only":true}`)
	if calls != 1 || second.ClaudeVersion != "2.1.320" || second.Hostname != "" || n.claudeV.cached() != second.ClaudeVersion {
		t.Fatalf("version refresh: calls=%d version=%q", calls, second.ClaudeVersion)
	}
	ordinary := ask("{}")
	if calls != 2 || ordinary.ClaudeVersion != "2.1.320" || slices.Contains(ordinary.Capabilities, feature) {
		t.Fatal("ordinary handshake changed")
	}
}
