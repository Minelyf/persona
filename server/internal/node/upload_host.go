package node

import (
	"crypto/rand"
	"encoding/hex"

	filelocal "github.com/nwverse/persona/server/internal/node/machineops/local"
	"github.com/nwverse/persona/server/internal/node/workspace"
)

// uploadFS bridges the upload owner's filesystem commit operations to the
// shared workspace helpers.
type uploadFS struct{}

var _ filelocal.UploadFS = uploadFS{}

func (uploadFS) RenamePart(from, to string, noReplace bool) error {
	return workspace.RenameUpload(from, to, noReplace)
}

func (uploadFS) UnpackStaging(zipPath, dir string) (string, int, int, error) {
	return workspace.UnpackStaging(zipPath, dir)
}

func (uploadFS) PlaceUnpacked(staging, dir, name, conflict string, check func(string) error) (string, error) {
	return workspace.PlaceUnpacked(staging, dir, name, conflict, check)
}

// randHex returns n random bytes encoded as lowercase hex.
func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (n *Node) uploadRegistry() *filelocal.Uploads {
	n.uploadsOnce.Do(func() {
		if n.uploads == nil {
			n.uploads = filelocal.NewUploads(uploadFS{})
		}
	})
	return n.uploads
}
