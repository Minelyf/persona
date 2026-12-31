package inboxjob

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	larkwire "github.com/nwverse/persona/server/extensions/lark/internal/wire"
	"github.com/nwverse/persona/server/extensions/lark/syncstore"
)

// What the host does with the extension's records (docs/extensions/lark-migration.md "Switching the Inbox"). The
// extension's own program never calls these.

// Kept is what one account's collection keeps: the collector's two values, nil for one never saved.
type Kept = larkwire.InboxKept

// ReadKept is what the records have for account.
func ReadKept(ctx context.Context, host syncstore.Records, account string) (out Kept, err error) {
	things, _, err1 := read(ctx, host, (&records{account: account}).name(inboxread.ThingsKey))
	progress, _, err2 := read(ctx, host, (&records{account: account}).name(inboxread.ProgressKey))
	return Kept{Things: things, Progress: progress}, errors.Join(err1, err2)
}

// LastAccount is the account that was collected for last, empty for none. It may be signed out by now.
func LastAccount(ctx context.Context, host syncstore.Records) (string, error) {
	have, err := one(ctx, host, accountKey)
	return string(have.data), err
}

// collectsFor notes account as the last one, unless it is.
func collectsFor(ctx context.Context, host syncstore.Records, account string, also ...wire.RecordOperation) error {
	have, err := one(ctx, host, accountKey)
	if err != nil || have.revision > 0 && string(have.data) == account {
		return err
	}
	op, err := ext.RecordPut(Collection, accountKey, have.revision, []byte(accountKey), []byte(account))
	if err != nil {
		return err
	}
	return commit(ctx, host, append(also, op))
}

// Keep replaces what the records have for account, at once, and notes it as the last one. Other accounts' stay as they are.
func Keep(ctx context.Context, host syncstore.Records, account string, kept Kept) error {
	if account == "" {
		return errAccount
	}
	var all []wire.RecordOperation
	for key, doc := range map[string][]byte{inboxread.ThingsKey: kept.Things, inboxread.ProgressKey: kept.Progress} {
		name := (&records{account: account}).name(key)
		have, err := parts(ctx, host, name)
		if err != nil {
			return err
		}
		ops, err := replace(name, have, doc)
		if err != nil {
			return err
		}
		all = append(all, ops...)
	}
	if err := commit(ctx, host, all); err != nil {
		return err
	}
	return collectsFor(ctx, host, account)
}

// Admit has the extension collect under cfg, and answers the config's revision. The same config is left as it is.
func Admit(ctx context.Context, host syncstore.Records, cfg Config) (int64, error) {
	doc, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	for {
		have, err := one(ctx, host, configKey)
		if err != nil {
			return 0, err
		}
		if have.revision > 0 && string(have.data) == string(doc) {
			return have.revision, nil
		}
		op, err := ext.RecordPut(Collection, configKey, have.revision, []byte(configKey), doc)
		if err == nil {
			err = commit(ctx, host, []wire.RecordOperation{op})
		}
		if err != nil {
			return 0, err
		}
	}
}

// Dismiss takes the config with that revision away, 0 for any. The extension then collects and shows nothing.
func Dismiss(ctx context.Context, host syncstore.Records, revision int64) error {
	have, err := one(ctx, host, configKey)
	if err != nil || have.revision == 0 || revision != 0 && revision != have.revision {
		return err
	}
	return commit(ctx, host, []wire.RecordOperation{ext.RecordRemove(Collection, configKey, have.revision)})
}

// one is the record key, with revision 0 for none.
func one(ctx context.Context, host syncstore.Records, key string) (part, error) {
	got, err := host.RecordsGet(ctx, wire.RecordsGetParams{Collection: Collection, Keys: []string{key}})
	if err != nil || len(got.Results) == 0 || !got.Results[0].Found || got.Results[0].Record == nil {
		return part{}, err
	}
	data, revision, err := decode(*got.Results[0].Record)
	return part{key, revision, data}, err
}
