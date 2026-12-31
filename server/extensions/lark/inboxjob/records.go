package inboxjob

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/extensions/lark/syncstore"
)

// Collection is what the manifest's storage permission names. It has the host's config, the last account, and each account's things and
// progress as JSON cut into parts: "things/<account>/<part>". An account that comes back goes on where it was.
const Collection = "inbox"

const (
	configKey  = "config"
	accountKey = "account"
	partBytes  = 70 << 10 // as syncstore's: two fit one of the SDK's frames
)

var names = map[string]string{inboxread.ThingsKey: "things", inboxread.ProgressKey: "progress"}

// records is the collector's StateStore in the host's structured records, for one revision of the config and one account.
type records struct {
	host     Host
	config   int64
	account  string
	signedIn func(context.Context) (string, error) // the account signed in now
}

func (r *records) name(key string) string { return names[key] + "/" + r.account }

// mine refuses another account than the records'. lark-cli can be signed in again at any time, also during a round.
func (r *records) mine(ctx context.Context) error {
	now, err := r.signedIn(ctx)
	if err == nil && (now == "" || now != r.account) {
		err = errAccount
	}
	return err
}

type part struct {
	key      string
	revision int64
	data     []byte
}

func (r *records) Setting(ctx context.Context, key string, value any) (bool, error) {
	if r.account == "" {
		return false, errAccount
	}
	doc, _, err := read(ctx, r.host, r.name(key))
	if err != nil || doc == nil {
		return false, err
	}
	return true, json.Unmarshal(doc, value)
}

// PutSetting replaces a value in one commit, which a config changed since refuses.
func (r *records) PutSetting(ctx context.Context, key string, value any) error {
	if err := r.mine(ctx); err != nil {
		return err
	}
	doc, err := json.Marshal(value)
	if err != nil {
		return err
	}
	have, err := parts(ctx, r.host, r.name(key))
	if err != nil {
		return err
	}
	ops, err := replace(r.name(key), have, doc)
	if err != nil {
		return err
	}
	return commit(ctx, r.host, append(ops, ext.RecordCheck(Collection, configKey, r.config)))
}

// replace makes doc the value that has the parts have.
func replace(name string, have []part, doc []byte) (ops []wire.RecordOperation, err error) {
	for i := 0; len(doc) > 0; i++ {
		data := doc[:min(len(doc), partBytes)]
		doc = doc[len(data):]
		p := part{key: fmt.Sprintf("%s/%04d", name, i)}
		if len(have) > 0 {
			p, have = have[0], have[1:]
		}
		if p.revision > 0 && bytes.Equal(p.data, data) {
			continue
		}
		op, err := ext.RecordPut(Collection, p.key, p.revision, []byte(p.key), data)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	for _, p := range have {
		ops = append(ops, ext.RecordRemove(Collection, p.key, p.revision))
	}
	return ops, nil
}

func commit(ctx context.Context, host syncstore.Records, ops []wire.RecordOperation) error {
	if len(ops) == 0 {
		return nil
	}
	request, err := host.StorageRequest(ctx)
	if err == nil {
		_, err = host.RecordsCommit(ctx, ext.RecordBatch{RequestID: request.RequestID, Ops: ops})
	}
	return err
}

// read is a whole value, nil for one never written, with its parts.
func read(ctx context.Context, host syncstore.Records, name string) (doc []byte, have []part, err error) {
	have, err = parts(ctx, host, name)
	for _, p := range have {
		doc = append(doc, p.data...)
	}
	return doc, have, err
}

// parts are a value's parts in order.
func parts(ctx context.Context, host syncstore.Records, name string) ([]part, error) {
	var out []part
	for lower, more := name+"/", true; more; {
		page, err := host.RecordsScan(ctx, wire.RecordsScanParams{Collection: Collection, Order: "sort_asc", Limit: ext.RecordScanLimit,
			LowerB64: base64.StdEncoding.EncodeToString([]byte(lower)), UpperB64: base64.StdEncoding.EncodeToString([]byte(name + "0"))}) // '0' follows '/'
		if err != nil {
			return nil, err
		}
		for _, record := range page.Records {
			data, revision, err := decode(record)
			if err != nil {
				return nil, err
			}
			out = append(out, part{record.Key, revision, data})
			lower = record.Key + "\x00"
		}
		more = page.HasMore && len(page.Records) > 0
	}
	return out, nil
}

func decode(r wire.StorageRecord) (data []byte, revision int64, err error) {
	if revision, err = strconv.ParseInt(r.Revision, 10, 64); err != nil {
		return nil, 0, err
	}
	data, err = base64.StdEncoding.DecodeString(r.DataB64)
	return data, revision, err
}
