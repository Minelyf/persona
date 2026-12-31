package extension

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateInvokePath(t *testing.T) {
	valid := []string{"/outbound/send", "/a-b_c/d1", "/health-check-x"}
	for _, p := range valid {
		if err := ValidateInvokePath(p); err != nil {
			t.Errorf("ValidateInvokePath(%q): %v", p, err)
		}
	}
	invalid := []string{
		"outbound/send", "/", "/outbound/", "/outbound//send", "/outbound/./send",
		"/outbound/../send", "/Outbound/send", "/outbound%2Fsend", "/a b", "/-/install",
		"/health", "/health/x", "/transcription/tx", "/meeting-audio/ws", "/meeting-audio", "/api/v1/x",
	}
	for _, p := range invalid {
		if err := ValidateInvokePath(p); err == nil {
			t.Errorf("ValidateInvokePath(%q) accepted", p)
		}
	}
}

func TestInvokePathValidationAtManifest(t *testing.T) {
	base := `{
  "manifest_version": 1, "id": "sender", "name": "Sender", "version": "1.0.0",
  "engines": {"extension_protocol": 1},
  "contributes": {"point-owner.sender": [%s]}
}`
	good := `{"id":"default","invoke_path":"/outbound/send"}`
	if err := parseManifestForTest(t, base, good); err != nil {
		t.Fatalf("valid invoke_path rejected: %v", err)
	}
	for _, bad := range []string{
		`{"id":"default","invoke_path":"/-/x"}`,
		`{"id":"default","invoke_path":"/transcription/x"}`,
		`{"id":"default","invoke_path":"/api/v1/x"}`,
		`{"id":"default","invoke_path":"/Outbound"}`,
		`{"id":"default","invoke_path":"/outbound/"}`,
	} {
		err := parseManifestForTest(t, base, bad)
		if err == nil || !strings.Contains(err.Error(), "invoke_path") {
			t.Fatalf("invalid item %s accepted or wrong error: %v", bad, err)
		}
	}
}

func parseManifestForTest(t *testing.T, format, item string) error {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal([]byte(strings.Replace(format, "%s", item, 1)), &m); err != nil {
		t.Fatal(err)
	}
	return m.Validate()
}

const invokeOwnerJSON = `{
  "manifest_version": 1, "id": "owner", "name": "Owner", "version": "1.0.0",
  "engines": {"extension_protocol": 1},
  "exports": {"extension_points": [{"id": "sender", "version": 2, "invoke_http": true}]}
}`

const invokeSenderJSON = `{
  "manifest_version": 1, "id": "sender", "name": "Sender", "version": "1.0.0",
  "engines": {"extension_protocol": 1},
  "contributes": {"owner.sender": [{"id": "default", "invoke_path": "/outbound/send"}]}
}`

func TestInvokeDigestOnlyChangesForRegistrant(t *testing.T) {
	var owner Manifest
	if err := json.Unmarshal([]byte(invokeOwnerJSON), &owner); err != nil {
		t.Fatal(err)
	}
	var ownerPlain Manifest
	plain := strings.Replace(invokeOwnerJSON, `, "invoke_http": true`, "", 1)
	if err := json.Unmarshal([]byte(plain), &ownerPlain); err != nil {
		t.Fatal(err)
	}
	// The owner's capability line is display-only: its digest is unchanged.
	if Digest(&owner) != Digest(&ownerPlain) {
		t.Fatal("owner invoke_http export changed the consent digest")
	}
	if got := owner.InvokeHTTPPoints(); len(got) != 1 || got[0] != "sender" {
		t.Fatalf("InvokeHTTPPoints = %v", got)
	}

	var sender Manifest
	if err := json.Unmarshal([]byte(invokeSenderJSON), &sender); err != nil {
		t.Fatal(err)
	}
	keys := InvokeEndpointKeys(&sender)
	if len(keys) != 1 || !strings.HasSuffix(keys[0], "\x00/outbound/send") {
		t.Fatalf("endpoint keys = %v", keys)
	}
	changed := strings.Replace(invokeSenderJSON, "/outbound/send", "/other/send", 1)
	var senderChanged Manifest
	if err := json.Unmarshal([]byte(changed), &senderChanged); err != nil {
		t.Fatal(err)
	}
	if Digest(&sender) == Digest(&senderChanged) {
		t.Fatal("changing invoke_path did not change the digest")
	}
	added := strings.Replace(invokeSenderJSON, `{"id": "default", "invoke_path": "/outbound/send"}`,
		`{"id": "default", "invoke_path": "/outbound/send"},{"id": "backup", "invoke_path": "/outbound/backup"}`, 1)
	var senderAdded Manifest
	if err := json.Unmarshal([]byte(added), &senderAdded); err != nil {
		t.Fatal(err)
	}
	if Digest(&sender) == Digest(&senderAdded) {
		t.Fatal("adding an invoke endpoint did not change the digest")
	}
}

func TestInvokePermissionLines(t *testing.T) {
	var owner Manifest
	if err := json.Unmarshal([]byte(invokeOwnerJSON), &owner); err != nil {
		t.Fatal(err)
	}
	var sender Manifest
	if err := json.Unmarshal([]byte(invokeSenderJSON), &sender); err != nil {
		t.Fatal(err)
	}
	ownerLines := Explain(&owner)
	if !hasLine(ownerLines, "invoke_http") {
		t.Fatalf("owner explanation missing invoke_http line: %+v", ownerLines)
	}
	senderLines := Explain(&sender)
	if !hasLine(senderLines, "invoke_endpoints") {
		t.Fatalf("registrant explanation missing invoke_endpoints line: %+v", senderLines)
	}
	// Upgrade addition names the new endpoint and triggers consent comparison.
	var oldSender Manifest
	oldJSON := `{"manifest_version": 1, "id": "sender", "name": "Sender", "version": "0.9.0",
  "engines": {"extension_protocol": 1},
  "contributes": {"owner.sender": [{"id": "default"}]}}`
	if err := json.Unmarshal([]byte(oldJSON), &oldSender); err != nil {
		t.Fatal(err)
	}
	added := Added(&oldSender, &sender)
	if !hasLine(added, "invoke_endpoints") {
		t.Fatalf("Added missing invoke_endpoints: %+v", added)
	}
	if !MorePermissions(&Extension{Full: &oldSender, Record: Record{}}, &sender) {
		t.Fatal("MorePermissions should be true for a new invoke_path")
	}
	if got := newInvokeEndpoints(&oldSender, &sender); len(got) != 1 {
		t.Fatalf("newInvokeEndpoints = %v", got)
	}
}

func hasLine(lines []PermissionLine, key string) bool {
	for _, l := range lines {
		if l.Key == key {
			return true
		}
	}
	return false
}
