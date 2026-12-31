package larkcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/extensions/lark/syncstore"
	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/larksyncwire"
	adapter "github.com/nwverse/persona/server/internal/modules/lark/larkcli"
	"github.com/nwverse/persona/server/internal/prompts"
)

// The Inbox changes hands (docs/extensions/lark-migration.md "Switching the Inbox"). The old side stops and the new one
// gets what was read and how far, together with the saved owner. Watch then runs the new side: it only goes by the owner,
// so a hub that ended anywhere in between goes on with whichever side the database names.

var (
	errSignedOut = errors.New("lark-cli Inbox: sign in to lark-cli first: whose messages were read is not known")
	errChanged   = errors.New("lark-cli Inbox: the copy differs from its source")
)

// switchStore is a settings store whose Inbox can change hands. *db.DB is one.
type switchStore interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	capabilitywire.TenureReader
	ChangeCapabilityOwnerWithSettings(ctx context.Context, capability string, held capabilitywire.Tenure, to capabilitywire.Owner, extension capabilitywire.SuccessorID, keys []string,
		change func(now map[string]json.RawMessage) (map[string]any, error)) (capabilitywire.Tenure, error)
}

// inboxKeys are the settings that change hands with the Inbox.
var inboxKeys = []string{inboxread.ThingsKey, inboxread.ProgressKey, accountKey}

// SwitchInbox makes to the collector. An error before the new owner is saved leaves the old one at work. Asking again for
// the one that has it already only sees to it that the extension's program runs.
func (c *Connector) SwitchInbox(ctx context.Context, to capabilitywire.Owner) error {
	store, ok := c.owner.store.(switchStore)
	if !ok || c.owner.next == nil {
		return capabilitywire.ErrNoSuccessor
	}
	held, err := c.tenure(ctx)
	if err != nil {
		return err
	}
	var id capabilitywire.SuccessorID
	if to == capabilitywire.OwnerExtension {
		if id, err = c.owner.next.Ready(ctx); err != nil && held.Owner == to {
			_, err = c.owner.next.Start(ctx)
		}
	}
	if err != nil || held.Owner == to {
		return err
	}
	release, err := c.owner.turns.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	if held, err = c.tenure(ctx); err != nil || held.Owner == to {
		return err
	}
	var stopped bool
	if to == capabilitywire.OwnerExtension {
		err = c.handOver(ctx, store, held, id, &stopped)
	} else {
		err = c.takeBack(ctx, store, held, &stopped)
	}
	if !stopped {
		return err // nothing was stopped or copied; leave the running extension exactly as it was
	}
	// The program also does other things for the hub. An extension that is switched off has none, and the Inbox can still
	// come back from it.
	_, startErr := c.owner.next.Start(context.WithoutCancel(ctx))
	if errors.Is(startErr, capabilitywire.ErrNoSuccessor) && to == capabilitywire.OwnerBuiltin {
		startErr = nil
	}
	return errors.Join(err, startErr)
}

// handOver files what the collector kept under its account in the extension's records, and makes the extension the owner if
// the collector saved nothing since.
func (c *Connector) handOver(ctx context.Context, store switchStore, held capabilitywire.Tenure, to capabilitywire.SuccessorID, stopped *bool) error {
	have := map[string]json.RawMessage{}
	for _, key := range inboxKeys {
		var raw json.RawMessage
		if found, err := store.Setting(ctx, key, &raw); err != nil {
			return err
		} else if found {
			have[key] = raw
		}
	}
	kept := inboxjob.Kept{Things: []byte(have[inboxread.ThingsKey]), Progress: []byte(have[inboxread.ProgressKey])}
	var account string
	if raw := have[accountKey]; raw != nil {
		if err := json.Unmarshal(raw, &account); err != nil {
			return err
		}
	}
	if account == "" && (kept.Things != nil || kept.Progress != nil) { // saved by a version that did not say whose it is
		var err error
		if account, err = c.accountNow(ctx); err != nil {
			return err
		}
	}
	*stopped = true
	host, err := c.owner.next.Stop(ctx)
	if err != nil {
		return err
	}
	records := syncstore.OfHost(host)
	if err := inboxjob.Dismiss(ctx, records, 0); err != nil {
		return err
	}
	if account != "" {
		if err := inboxjob.Keep(ctx, records, account, kept); err != nil {
			return err
		}
		if copied, err := inboxjob.ReadKept(ctx, records, account); err != nil {
			return err
		} else if string(copied.Things) != string(kept.Things) || string(copied.Progress) != string(kept.Progress) {
			return errChanged
		}
	}
	_, err = store.ChangeCapabilityOwnerWithSettings(ctx, larksyncwire.CapabilityInbox, held, capabilitywire.OwnerExtension, to, inboxKeys,
		func(now map[string]json.RawMessage) (map[string]any, error) {
			if !sameValues(now, have) {
				return nil, errChanged
			}
			return nil, nil
		})
	return err
}

// accountNow is the account signed in at this moment.
func (c *Connector) accountNow(ctx context.Context) (string, error) {
	auth, err := c.runner.FreshAuthStatus(ctx)
	if err != nil {
		switch adapter.KindOf(err) {
		case adapter.KindNotLoggedIn, adapter.KindExpired:
			return "", errSignedOut
		default:
			return "", err
		}
	}
	account := inboxjob.Account(auth)
	if account == "" {
		return "", errSignedOut
	}
	return account, nil
}

// takeBack makes the connector the owner with what the extension kept for the account signed in. Other accounts' things
// stay in the extension's records.
func (c *Connector) takeBack(ctx context.Context, store switchStore, held capabilitywire.Tenure, stopped *bool) error {
	account, identityErr := c.accountNow(ctx)
	if identityErr != nil && !errors.Is(identityErr, errSignedOut) {
		// Whose records the way back copies is unknown. Stop here, before the extension is stopped or anything is
		// copied, rather than treating an unreadable sign-in as "nobody is signed in" and using the last account's.
		return identityErr
	}
	signedOut := identityErr != nil // only errSignedOut reaches here
	*stopped = true
	host, err := c.owner.next.Stop(ctx)
	if err != nil {
		return err
	}
	records := syncstore.OfHost(host)
	if err := inboxjob.Dismiss(ctx, records, 0); err != nil {
		return err
	}
	if signedOut { // whoever comes next, the last one's is what the connector would have now
		if account, err = inboxjob.LastAccount(ctx, records); err != nil {
			return err
		}
	}
	kept, err := inboxjob.ReadKept(ctx, records, account)
	if err != nil {
		return err
	}
	values, err := asSettings(kept)
	if err != nil {
		return err
	}
	values[accountKey] = account
	_, err = store.ChangeCapabilityOwnerWithSettings(ctx, larksyncwire.CapabilityInbox, held, capabilitywire.OwnerBuiltin, "", inboxKeys,
		func(map[string]json.RawMessage) (map[string]any, error) { return values, nil })
	return err
}

// asSettings is what the extension kept in the form of the collector's settings. The text is escaped as the connector's own
// is before it is saved: a version from before handOn hands on what the settings have. Progress in the old envelope of the
// things moves to its own key, which may still have an earlier tenure's.
func asSettings(kept inboxjob.Kept) (map[string]any, error) {
	progress := map[string]json.RawMessage{}
	if kept.Things != nil {
		if err := json.Unmarshal(kept.Things, &progress); err != nil {
			return nil, fmt.Errorf("lark-cli Inbox things: %w", err)
		}
	}
	things := map[string]map[string]json.RawMessage{}
	if raw := progress["things"]; raw != nil {
		if err := json.Unmarshal(raw, &things); err != nil {
			return nil, fmt.Errorf("lark-cli Inbox things: %w", err)
		}
	}
	delete(progress, "things")
	for _, thing := range things {
		var text string
		if raw := thing["context"]; raw != nil {
			if err := json.Unmarshal(raw, &text); err != nil {
				return nil, fmt.Errorf("lark-cli Inbox things: %w", err)
			}
			thing["context"], _ = json.Marshal(prompts.ContextBody(text))
		}
	}
	out := map[string]any{inboxread.ThingsKey: map[string]any{"things": things}, inboxread.ProgressKey: progress}
	if kept.Progress != nil {
		out[inboxread.ProgressKey] = json.RawMessage(kept.Progress)
	}
	return out, nil
}

// sameValues compares settings as values: the database may write the same document in another way.
func sameValues(a, b map[string]json.RawMessage) bool {
	value := func(raw json.RawMessage) (v any) { _ = json.Unmarshal(raw, &v); return v }
	if len(a) != len(b) {
		return false
	}
	for key, raw := range a {
		if other, ok := b[key]; !ok || !reflect.DeepEqual(value(raw), value(other)) {
			return false
		}
	}
	return true
}
