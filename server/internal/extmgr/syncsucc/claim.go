package syncsucc

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connector/proc"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/i18n"
)

// Rule is the generic declaration and owner rule for the one verified extension that may take
// over capabilities and the reserved hub contributions that come with them. The composition root
// supplies the extension id and the reserved contribution ids; this package never names a
// platform id. The same rule serves the connectors and the bot channel.
type Rule struct {
	decls []capabilitywire.SuccessorDecl
}

// NewRule builds the rule from the composition root's declarations. It reads no platform ids itself.
func NewRule(decls ...capabilitywire.SuccessorDecl) Rule { return Rule{decls: decls} }

func (r Rule) declared(point, id string) (capabilitywire.SuccessorDecl, bool) {
	for _, d := range r.decls {
		if d.Point == point && string(d.ContributionID) == id && id != "" {
			return d, true
		}
	}
	return capabilitywire.SuccessorDecl{}, false
}

// only is the one declaration at a point that has a single reserved contribution, as the channel's.
func (r Rule) only(point string) (out capabilitywire.SuccessorDecl, ok bool) {
	for _, d := range r.decls {
		if d.Point == point && d.ContributionID != "" {
			if ok {
				return capabilitywire.SuccessorDecl{}, false
			}
			out, ok = d, true
		}
	}
	return out, ok
}

// CapabilityFor reports the capability whose owner governs the one reserved contribution at point.
func (r Rule) CapabilityFor(point string) (string, bool) {
	d, ok := r.only(point)
	return d.Capability, ok && d.Capability != ""
}

// IDFor reports the one reserved contribution id at point, if any.
func (r Rule) IDFor(point string) (string, bool) {
	d, ok := r.only(point)
	return string(d.ContributionID), ok
}

// IDs are the reserved contribution ids at point.
func (r Rule) IDs(point string) (out []string) {
	for _, d := range r.decls {
		if d.Point == point && d.ContributionID != "" {
			out = append(out, string(d.ContributionID))
		}
	}
	return out
}

// Matches reports whether id is a reserved contribution of point.
func (r Rule) Matches(point, id string) bool {
	_, ok := r.declared(point, id)
	return ok
}

// Feeds reports the hub connector that hands on what the reserved connector id gives it.
func (r Rule) Feeds(id string) (string, bool) {
	d, ok := r.declared("connectors", id)
	return string(d.Feeds), ok && d.Feeds != ""
}

// FeedsInbox reports whether every Inbox connector of package m only feeds a hub connector, and m is the declared
// successor from a verified source. The hub connector then brings the sorting rules and the sorting that an Inbox
// extension has to come with (docs/extensions/lark-migration.md "The Inbox in the extension").
func (r Rule) FeedsInbox(m *extension.Manifest, source extension.Source, official bool) bool {
	inbox, _ := extension.InboxConnectors(m)
	for _, id := range inbox {
		if _, feeds := r.Feeds(id); !feeds || !r.Claim("connectors", id, m, source, official) {
			return false
		}
	}
	return len(inbox) > 0
}

// InstalledFeedsInbox is FeedsInbox for an installed package, from the source its record has.
func (r Rule) InstalledFeedsInbox(rec extension.Record, m *extension.Manifest) bool {
	source, official := provenanceHere(rec)
	return r.FeedsInbox(m, source, official)
}

// provenanceHere is the provenance of the program that actually runs on this host. An attached program is not the signed
// local package even though its market origin and signature are still on the record.
func provenanceHere(rec extension.Record) (extension.Source, bool) {
	if rec.Remote != nil {
		return extension.Source{}, false
	}
	return extension.ProvenanceOf(&extension.Extension{Record: rec})
}

// Claim reports whether package m, from source with the market's verifiedOfficial signature, may
// declare the reserved contribution id at point. Only the declared successor extension may claim
// it, and only a package compiled into Persona or signed by the official market is verified. A
// same-id package from a local directory, upload, remote socket, HTTPS download or a private
// market stays refused.
func (r Rule) Claim(point, id string, m *extension.Manifest, source extension.Source, official bool) bool {
	d, ok := r.declared(point, id)
	return ok && m != nil && VerifiedSource(source, official) && m.ID == string(d.ExtensionID)
}

// VerifiedSource is the provenance rule for a successor package. The manifest id and the
// contribution id alone never prove the source.
func VerifiedSource(source extension.Source, official bool) bool {
	switch source.Kind {
	case extension.SourceBuiltin:
		return true
	case "market":
		return official
	default:
		return false
	}
}

// Holder reads the saved tenure of the capability that governs point. A build that declares no successor there has only
// the built-in provider.
func (r Rule) Holder(ctx context.Context, store any, point string) (capabilitywire.Tenure, error) {
	capability, ok := r.CapabilityFor(point)
	if !ok {
		return capabilitywire.FirstTenure(), nil
	}
	return SavedOwner(ctx, store, capability)
}

// SettingReader reads one setting. *db.DB implements it.
type SettingReader interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
}

// SettingWithHolder decodes the setting key into out and reads the saved tenure of the capability that governs point, in
// one statement: a slow or failed read is the setting's own, never a second thing that can fail after it. A store without
// owners, or a build without a successor there, has only the setting and the built-in.
func (r Rule) SettingWithHolder(ctx context.Context, store SettingReader, point, key string, out any) (capabilitywire.Tenure, error) {
	st, ok := store.(interface {
		SettingWithTenure(ctx context.Context, key, capability string, out any) (capabilitywire.Tenure, error)
	})
	if capability, declared := r.CapabilityFor(point); ok && declared {
		return st.SettingWithTenure(ctx, key, capability, out)
	}
	_, err := store.Setting(ctx, key, out)
	return capabilitywire.FirstTenure(), err
}

// Switch makes to the owner of the capability that governs point after held, and answers the new tenure.
func (r Rule) Switch(ctx context.Context, store any, point string, held capabilitywire.Tenure, to capabilitywire.Owner) (capabilitywire.Tenure, error) {
	st, ok := store.(interface {
		ChangeCapabilityOwner(context.Context, string, capabilitywire.Tenure, capabilitywire.Owner, capabilitywire.SuccessorID, func(pgx.Tx) error) (capabilitywire.Tenure, error)
	})
	decl, declared := r.only(point)
	if !ok || !declared {
		return held, capabilitywire.ErrNotOwner
	}
	var extension capabilitywire.SuccessorID
	if to == capabilitywire.OwnerExtension {
		extension = decl.ExtensionID
	}
	return st.ChangeCapabilityOwner(ctx, decl.Capability, held, to, extension, func(pgx.Tx) error { return nil })
}

// Owns reports whether extID may currently serve the reserved contribution id at point under the
// saved owner and the verified registry package. Ordinary (non-reserved) ids always pass. An owner
// that cannot be read is an error, not a no: the caller decides whether to ask again or do without.
func Owns(ctx context.Context, store any, rule Rule, point, id, extID string, reg *extension.Registry) (bool, error) {
	decl, reserved := rule.declared(point, id)
	if !reserved {
		return true, nil
	}
	tenure, err := SavedOwner(ctx, store, decl.Capability)
	if err != nil {
		return false, err
	}
	return rule.MayRegister(point, id, extID, tenure, reg), nil
}

// MayRegister decides whether the contribution may be added right now: ordinary ids follow the
// ordinary rules; the reserved successor contribution is added only when the saved tenure names
// this exact extension as its owner and its local, verified package is installed, and never when
// it feeds a hub connector that stays. A record that only attaches an external program
// (Record.Remote set) is never the host-managed successor.
func (r Rule) MayRegister(point, id, extID string, held capabilitywire.Tenure, reg *extension.Registry) bool {
	decl, reserved := r.declared(point, id)
	if !reserved {
		return true
	}
	if decl.Feeds != "" || held.Extension != capabilitywire.SuccessorID(extID) {
		return false
	}
	return ExtensionProvides(string(held.Owner), extID == string(decl.ExtensionID), installedHere(extID, reg))
}

// MayFeed says whether extID's own connector id is the declared one that feeds a hub connector, from the local, verified
// package. Who has the capability is the hub connector's question: it asks at every read.
func (r Rule) MayFeed(id, extID string, reg *extension.Registry) bool {
	decl, ok := r.declared("connectors", id)
	return ok && decl.Feeds != "" && extID == string(decl.ExtensionID) && installedHere(extID, reg)
}

// installedHere says whether extID's installed package is verified and runs under this host.
func installedHere(extID string, reg *extension.Registry) bool {
	if reg == nil {
		return false
	}
	p := reg.SnapshotExact(extID)
	if p == nil {
		return false
	}
	source, official := provenanceHere(p.Record)
	return VerifiedSource(source, official)
}

// ExtensionProvides is the one owner rule for a successor contribution: the extension side
// provides it only while the saved owner is the extension and its package is verified. In every
// other state the hub side provides it, so the two never provide at once.
func ExtensionProvides(owner string, extMatch, verified bool) bool {
	return extMatch && verified && owner == "extension"
}

// MayRemove is the registry's removal callback. The extension that has any capability stays,
// because only its storage or running process may hold what the way back copies. saved reads every
// declared capability's tenure; when it cannot, no extension may go: what an extension may do now is
// no evidence, because an upgrade or a rollback can take the grant away and leave the records.
func MayRemove(saved func(context.Context) ([]capabilitywire.Tenure, error)) func(ctx context.Context, rec extension.Record) error {
	return func(ctx context.Context, rec extension.Record) error {
		states, err := saved(ctx)
		switch {
		case err != nil:
			return i18n.Err("hub-extension_uninstall.owner_unknown", i18n.Args{"id": rec.ID})
		}
		for _, state := range states {
			switch {
			case state.Owner == capabilitywire.OwnerExtension && state.Extension == "":
				return i18n.Err("hub-extension_uninstall.owner_unknown", i18n.Args{"id": rec.ID})
			case state.Owner == capabilitywire.OwnerExtension && state.Extension == capabilitywire.SuccessorID(rec.ID):
				return i18n.Err("hub-extension_uninstall.hand_back_first", i18n.Args{"id": rec.ID})
			}
		}
		return nil
	}
}

// KeepHubConnector reports that teardown must not remove the hub's own connector because the
// extension never took it: the current connector is not a process connector.
func (r Rule) KeepHubConnector(point, id string, current connector.Connector) bool {
	if !r.Matches(point, id) || current == nil {
		return false
	}
	_, isProcess := current.(*proc.Conn)
	return !isProcess
}

// HostClaim is the registry's reserved-contribution callback: host-managed tool names keep the
// composition's offer seam, and each declared successor contribution goes through its verified
// rule.
func (r Rule) HostClaim(toolOwner func(extensionID, toolID string) bool) func(m *extension.Manifest, source extension.Source, official bool, point, id string) bool {
	return func(m *extension.Manifest, source extension.Source, official bool, point, id string) bool {
		switch point {
		case "mcp_tools":
			return toolOwner != nil && toolOwner(m.ID, id)
		case "connectors", "channel":
			return r.Claim(point, id, m, source, official)
		default:
			return false
		}
	}
}
