package local

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

const (
	methodFileUploadBegin = "file.upload.begin"
	methodFileUploadChunk = "file.upload.chunk"
	methodFileUploadEnd   = "file.upload.end"
	methodFileUploadAbort = "file.upload.abort"
)

// UploadHost supplies path-boundary results owned by the node's write guard,
// session state and error presentation. It is the narrow other-owner port for
// the upload policy; the node is never passed into this package.
type UploadHost interface {
	RealPath(path string) (string, error)
	Writable(real string) error
	WritableTree(real string) error
	UploadWritableDir(path, cwd string, checks ...func(string) error) (shown, real string, err error)
	AssistantMigrationWritable(real string) error
	BoundaryCheck(sessionID string, requested *proto.BoundaryConstraints, cwd string) (func(string) error, bool)
	ExplainDenied(path string, err error) error
}

// UploadHost supplies path-boundary results owned by the node's write guard,
// session state and error presentation. It is the narrow other-owner port for
// the upload policy; the node is never passed into this package.
type uploadService struct {
	home    string
	dir     string
	log     func(string, ...any)
	host    UploadHost
	uploads *Uploads
}

// NewUploadService builds the policy service over an upload registry.
func newUploadService(home, dir string, logf func(string, ...any), host UploadHost, uploads *Uploads) *uploadService {
	return &uploadService{home: home, dir: dir, log: logf, host: host, uploads: uploads}
}

func (s *uploadService) logf(format string, args ...any) {
	if s.log != nil {
		s.log(format, args...)
	}
}

// CallUpload serves one file.upload.* RPC through the upload owner.
func CallUpload(uploads *Uploads, home, dir string, logf func(string, ...any), host UploadHost, method string, params json.RawMessage) (any, error) {
	return newUploadService(home, dir, logf, host, uploads).Call(method, params)
}

// UploadPathCheck returns the final-path validator for an upload.
func UploadPathCheck(home string, host UploadHost, agent bool, extra func(string) error, migration ...bool) func(string) error {
	return newUploadService(home, "", nil, host, nil).PathCheck(agent, extra, migration...)
}

func uploadReadOnlyError(path string) error {
	return &rpc.Error{Code: proto.CodeReadOnly, Message: fmt.Sprintf("%s is read-only from the phone (only folders in the home are writable)", path)}
}

func uploadFold(path string) string { return identity.FoldName(filepath.ToSlash(path)) }

func uploadHomeRel(path, home string) (string, bool) {
	if home == "" {
		return "", false
	}
	home = filepath.Clean(home)
	if rel, ok := strings.CutPrefix(path, uploadFold(home)+"/"); ok {
		return rel, true
	}
	if real, err := localpath.EvalPathLinks(home); err == nil && real != home {
		return strings.CutPrefix(path, uploadFold(real)+"/")
	}
	return "", false
}

func (s *uploadService) Abort(id string) { s.uploads.Abort(id) }
