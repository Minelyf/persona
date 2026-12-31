package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/transcript"
)

// Record exactly what the manager sent. The terminal assigns its own UUID and
// may write well after the manager accepted the input (e.g. a startup dialog).
func TestShareAppInputAppearsOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delay  time.Duration
		inputs int
	}{
		{"delayed", 121 * time.Second, 1},
		{"clock skew", -6 * time.Second, 1},
		{"identical submissions", 5 * time.Minute, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openAssistantShareTestDB(t)
			ctx := t.Context()
			const machine, session = "synthetic-input", "synthetic-session"
			d, caller, _, call := setupAssistantShareDevices(t, store, "synthetic-issuer", "manager", testShareUUID(t))
			auth := devicewire.ShareAuthority{Issuer: caller.Issuer, Machine: machine, Generation: "generation"}
			d.cfg.ShareAuthorities[machine] = auth
			mc, nc := net.Pipe()
			node, manager := rpc.New("node", nc), rpc.New("manager", mc)
			defer node.Close(nil)
			defer manager.Close(nil)
			d.byID[machine] = &Machine{cfg: MachineConfig{ID: machine}, d: d, peer: manager,
				info: proto.NodeInfo{Protocol: nodeproto.Version, Capabilities: nodeproto.Announced}}

			var data bytes.Buffer
			var incarnation, parent string
			for i := range tc.inputs {
				sub := devicewire.Submission{ID: devicewire.SubmissionID(testShareUUID(t)), Kind: devicewire.SubmissionKindHumanInput, OriginalText: "Same input"}
				p := devicewire.NodeCall{MachineID: machine, Method: "session.start", Caller: &caller, Authority: &auth, Submission: &sub}
				params := json.RawMessage(`{"prompt":"Same input","async":false}`)
				if i > 0 {
					p.Method = "session.send"
					params = json.RawMessage(`{"session_id":"synthetic-session","text":"Same input"}`)
				}
				raw, receipt, _, err := d.prepareShareCall(ctx, p, params)
				if err != nil || receipt == "" {
					t.Fatalf("prepare %s: missing receipt or error %v", p.Method, err)
				}
				var sent struct {
					Creation    string `json:"creation_id"`
					Incarnation string `json:"incarnation"`
					Prompt      string `json:"prompt"`
					Text        string `json:"text"`
				}
				if err := json.Unmarshal(raw, &sent); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					incarnation = sent.Incarnation
					state := db.NodeSession{Launcher: "claude", Cwd: "/work", StartedAt: time.Now().UTC(), CreationID: sent.Creation, Incarnation: incarnation}
					if err := store.PutNodeSession(ctx, machine, session, state); err != nil {
						t.Fatal(err)
					}
				}
				d.finishShareCall(ctx, p, raw, receipt, json.RawMessage(`{"session":{"session_id":"synthetic-session"}}`), nil)
				rows, err := store.ShareSubmissions(ctx, machine, session, incarnation)
				if err != nil || len(rows) != i+1 || rows[i].State != "delivered" {
					t.Fatalf("expected %d delivered receipts, got %d, err=%v", i+1, len(rows), err)
				}
				at := rows[i].Created.Add(tc.delay + time.Duration(i)*2*time.Second)
				fmt.Fprintf(&data, `{"type":"user","uuid":"native-%d","parentUuid":%q,"origin":{"kind":"human"},"timestamp":%q,"message":{"role":"user","content":%q}}
{"type":"assistant","uuid":"reply-%d","parentUuid":"native-%d","timestamp":%q,"message":{"role":"assistant","content":"Reply"}}
{"type":"system","subtype":"turn_duration","uuid":"end-%d","parentUuid":"reply-%d"}
`, i, parent, at.Format(time.RFC3339Nano), sent.Prompt+sent.Text, i, i, at.Add(time.Second).Format(time.RFC3339Nano), i, i)
				parent = fmt.Sprintf("end-%d", i)
			}
			node.OnRequest = func(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
				var req devicewire.ShareProjectionRequest
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
				return transcript.ProjectShareBytes(ctx, data.Bytes(), "synthetic-source", req.Incarnation, req.Previous)
			}
			go node.Serve(ctx, nc)
			go manager.Serve(ctx, mc)
			base := "/api/v1/sessions/" + machine + "/" + session
			code, cat, _, _ := call(caller, nil, "GET", base+"/share-catalog", nil)
			if code != 200 || cat["can_share"] != true {
				t.Fatalf("catalog: %d %v", code, cat["reason"])
			}
			policy := sharePolicy{Operation: "create", SnapshotID: cat["snapshot_id"].(string), SnapshotVersion: cat["snapshot_version"].(string), Selection: &devicewire.ShareSelection{Mode: "all"}, Days: 3}
			code, preview, _, _ := call(caller, nil, "POST", base+"/share-preview", policy)
			if code != 200 {
				t.Fatalf("preview: %d", code)
			}
			req := shareCreateRequest{RequestID: testShareUUID(t), Machine: machine, Session: session, SnapshotID: policy.SnapshotID, SnapshotVersion: policy.SnapshotVersion, Selection: *policy.Selection, Days: 3}
			code, created, _, _ := call(caller, nil, "POST", "/api/v1/agent-shares", req)
			if code != 201 {
				t.Fatalf("create: %d", code)
			}
			token := strings.TrimPrefix(created["public_url"].(string), d.cfg.SharePublicOrigin+"/share/")
			code, public, _, _ := call(devicewire.Caller{Kind: devicewire.CallerKindAnonymous}, nil, "GET", "/api/public/agent-shares/"+token, nil)
			want := float64(2 * tc.inputs)
			if code != 200 || cat["total_messages"] != want || preview["selected_count"] != want || public["total_messages"] != want {
				t.Fatalf("catalog=%v preview=%v public=%v (HTTP %d), want %.0f", cat["total_messages"], preview["selected_count"], public["total_messages"], code, want)
			}
			messages := public["messages"].([]any)
			if len(messages) != 2*tc.inputs {
				t.Fatalf("public message count = %d, want %.0f", len(messages), want)
			}
			for i, item := range messages {
				m := item.(map[string]any)
				role, text := "user", "Same input"
				if i%2 == 1 {
					role, text = "assistant", "Reply"
				}
				if m["role"] != role || m["text"] != text {
					t.Fatalf("public message %d: want %s with original display text", i, role)
				}
			}
			for _, response := range []any{cat, preview, public} {
				raw, err := json.Marshal(response)
				if err != nil || bytes.Contains(raw, []byte("pshare1_")) || bytes.Contains(raw, []byte("input_tag")) {
					t.Fatal("private correlation data reached a share response")
				}
			}
		})
	}
}

func TestShareReceiptRequiresExactAssociation(t *testing.T) {
	const tag devicewire.ShareInputTag = "pshare1_0123456789abcdef0123456789abcdef"
	receipt := db.ShareSubmissionReceipt{ID: "one", State: "delivered", Sequence: 8, Text: "Same input", InputTag: tag}
	native := devicewire.ShareProjectionMessage{
		Identity: "native", FirstSeen: 13, InputTag: tag,
		Message: devicewire.PublicShareMessage{Role: devicewire.PublicShareRoleUser, Text: "Wrapped input"},
	}
	independent := devicewire.ShareProjectionMessage{Identity: "other", Message: devicewire.PublicShareMessage{Role: devicewire.PublicShareRoleUser, Text: receipt.Text}}
	project := func(t *testing.T, state string, messages ...devicewire.ShareProjectionMessage) devicewire.ShareProjection {
		t.Helper()
		p := devicewire.ShareProjection{Messages: messages, Frontier: devicewire.ShareFrontier{FirstSeen: map[string]int64{native.Identity: native.FirstSeen}}}
		r := receipt
		r.State = state
		if err := deduplicateShareReceipts(&p, []db.ShareSubmissionReceipt{r}); err != nil {
			t.Fatal(err)
		}
		if p.Frontier.SubmissionSequence != r.Sequence || p.Frontier.FirstSeen[native.Identity] != native.FirstSeen {
			t.Fatal("lost a source frontier")
		}
		return p
	}
	t.Run("only the exact pair uses the sanitized original", func(t *testing.T) {
		p := project(t, "delivered", independent, native)
		if len(p.Messages) != 2 || p.Messages[0].Identity != independent.Identity ||
			!p.Messages[1].Submission || p.Messages[1].Identity != shareHash([]byte("submission:"+receipt.ID)) ||
			p.Messages[1].FirstSeen != receipt.Sequence || p.Messages[1].Message.Text != receipt.Text {
			t.Fatalf("wrong association: %+v", p.Messages)
		}
	})
	t.Run("no text fallback", func(t *testing.T) {
		for _, other := range []devicewire.ShareInputTag{"", "pshare1_ffffffffffffffffffffffffffffffff"} {
			m := independent
			m.InputTag = other
			p := project(t, "delivered", m)
			if len(p.Messages) != 2 || p.Messages[0].Identity != independent.Identity || p.Messages[0].InputTag != "" {
				t.Fatal("an unrelated native input was lost or retained private metadata")
			}
		}
	})
	t.Run("pending pair stays behind the future frontier", func(t *testing.T) {
		p := project(t, "pending", native)
		var s sealedShare
		applyShareFuture(&s, p)
		settled := project(t, "delivered", native)
		if len(p.Messages) != 0 || !s.Excluded[native.Identity] || len(settled.Messages) != 1 || settled.Messages[0].FirstSeen > s.WindowSequence {
			t.Fatal("settlement moved a historical input into a live window")
		}
		for _, state := range []string{"unknown", "failed"} {
			p := project(t, state, native)
			if len(p.Messages) != 1 || p.Messages[0].Submission || p.Messages[0].Message.Text != native.Message.Text {
				t.Fatal("an unconfirmed receipt replaced native content")
			}
		}
	})
	t.Run("copied tag fails closed", func(t *testing.T) {
		copied := native
		copied.Identity = "copy"
		p := devicewire.ShareProjection{Messages: []devicewire.ShareProjectionMessage{native, copied}}
		if err := deduplicateShareReceipts(&p, []db.ShareSubmissionReceipt{receipt}); err == nil || err.Error() != "source_changed" {
			t.Fatalf("replayed tag: %v", err)
		}
	})
}

func TestShareInputTagPreservesTerminalCommands(t *testing.T) {
	for _, text := range []string{"", "   ", " /compact", "!echo example"} {
		input, _ := json.Marshal(text)
		fields := map[string]json.RawMessage{"Text": input}
		if tag := tagShareInput(fields, "session.send", "session", "input"); tag != "" || !bytes.Equal(fields["Text"], input) {
			t.Fatalf("rewrote %q", text)
		}
	}
}
