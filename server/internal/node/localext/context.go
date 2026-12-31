package localext

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/node/sessionexec"
	"github.com/nwverse/persona/server/internal/rpc"
)

type ownerKey struct{}

// WithOwner binds the manager owner whose skill mentions this turn resolves.
func WithOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownerKey{}, owner)
}

// OwnerFromContext returns the bound skill owner, "" when none was bound.
func OwnerFromContext(ctx context.Context) string {
	owner, _ := ctx.Value(ownerKey{}).(string)
	return owner
}

// SelectionError is the refused answer for a skill selection that cannot be
// resolved in this runtime: the same skill_unavailable error and delivered:none
// data the node has always returned.
func SelectionError(err error) error {
	data, _ := json.Marshal(map[string]any{"delivered": sessionexec.DeliveredNone})
	return &rpc.Error{Code: "skill_unavailable", Message: err.Error(), Data: data}
}
