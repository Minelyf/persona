package local

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/nwverse/persona/server/internal/localpath"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Files sent from the phone to an agent (docs/protocol/protocol.md "Sending files"): the hub streams the upload in chunks
// (file.upload.begin / chunk / end; one JSON line per chunk, never the whole file), and the machineops/local Files owner
// writes it to a hidden part file in the temp directory and, once every byte is there, renames it to the original name plus
// a timestamp. Apps that know dest=attachment (#8361) send chat files to be kept instead (beginAttachment), and the
// message carries each path in a <persona-file> tag. Upload state and locking live in machineops/local; this file keeps
// only the node-side destination policy, path guards and the method dispatch.

// beginInto opens an upload into a folder of the home (dest=dir) under the file's own name, shortened as a numbered
// copy's is when the file system cannot take it. With no conflict policy a taken name is refused here already, before
// any byte is sent.
func (s *uploadService) beginInto(dir, cwd, name, conflict string, size, limit int64) (string, error) {
	return s.beginIntoAs(dir, cwd, name, conflict, size, limit, false)
}

func (s *uploadService) uploadBoundaryCheck(sessionID string, reqBC *proto.BoundaryConstraints, reqCwd string) (func(string) error, bool) {
	if s.host == nil {
		return nil, false
	}
	return s.host.BoundaryCheck(sessionID, reqBC, reqCwd)
}

func (s *uploadService) uploadPathCheck(agent bool) func(string) error {
	return s.uploadPathCheckWith(agent, nil)
}

// uploadPathCheckWith returns the final-path validator for an upload: resolves parent symlinks and Windows 8.3 short
// names before checking writableTree, agentWritable (dest=path), and any active session boundary check.
func (s *uploadService) uploadPathCheckWith(agent bool, extra func(string) error, migration ...bool) func(string) error {
	return func(p string) error {
		p = AbsLocal(p)
		parent, err := s.host.RealPath(AbsLocal(filepath.Dir(p)))
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || parent == "") {
			return s.host.ExplainDenied(p, err)
		}
		resolved := localpath.LongPath(filepath.Join(parent, filepath.Base(p)))
		if len(migration) > 0 && migration[0] {
			if err := s.host.AssistantMigrationWritable(resolved); err != nil {
				return err
			}
		} else if err := s.host.WritableTree(resolved); err != nil {
			return err
		}
		if agent {
			if err := AgentStartupWritable(resolved, s.home, s.host); err != nil {
				return err
			}
		}
		if extra != nil {
			if err := extra(p); err != nil {
				return err
			}
		}
		return nil
	}
}

// beginIntoAs is beginInto for a file, or with unpack for a folder's zip to unpack under name: a taken name is then
// refused unless conflict says otherwise (keep: "name 2"; replace: merged into the folder of that name, never in
// place of a file or a link).
func (s *uploadService) beginIntoAs(dir, cwd, name, conflict string, size, limit int64, unpack bool) (string, error) {
	return s.beginIntoWithPolicy(dir, cwd, name, conflict, size, limit, unpack, false, nil)
}

func (s *uploadService) beginIntoWithPolicy(dir, cwd, name, conflict string, size, limit int64, unpack, agent bool,
	extra func(string) error, migration ...bool) (string, error) {
	allowMigration := len(migration) > 0 && migration[0]
	if err := ValidateUploadConflict(conflict); err != nil {
		return "", err
	}
	var shown, real string
	var err error
	dirCheck := s.host.Writable
	if allowMigration {
		dirCheck = s.host.AssistantMigrationWritable
	}
	shown, real, err = s.host.UploadWritableDir(dir, cwd, dirCheck)
	if err != nil {
		return "", err
	}
	clean := CleanUploadNameForOS(name, runtime.GOOS == "windows")
	if _, err := os.Lstat(filepath.Join(real, clean)); osproc.NameTooLong(err, clean) {
		stem, ext := SplitUploadName(clean)
		clean = CleanUploadNameForOS(stem+ext, runtime.GOOS == "windows")
		if _, err := os.Lstat(filepath.Join(real, clean)); osproc.NameTooLong(err, clean) {
			return "", err // still too long for this file system (a lower limit, or the whole path)
		}
	}
	dst := localpath.LongPath(filepath.Join(real, clean))
	clean = filepath.Base(dst)
	check := s.uploadPathCheckWith(agent, extra, allowMigration)
	if err := check(dst); err != nil {
		return "", err
	}
	if st, err := os.Lstat(dst); err == nil {
		switch {
		case conflict == "":
			return "", errExists(clean)
		case conflict == proto.UploadConflictReplace && !unpack && st.IsDir():
			return "", errExists(clean)
		case conflict == proto.UploadConflictReplace && unpack && !st.IsDir(): // a file, or a link (Lstat: never followed)
			return "", errNotAFolder(clean)
		}
	}
	id, err := s.uploads.BeginIn(real, clean, size, limit, false)
	if err != nil {
		return "", err
	}
	s.uploads.Configure(id, true, shown, conflict, unpack, check,
		allowMigration && conflict != proto.UploadConflictReplace)
	return id, nil
}

// errNotAFolder: a folder is to be merged into name, which is a file or a link.
func errNotAFolder(name string) error {
	data, _ := json.Marshal(map[string]any{"name": name})
	return &rpc.Error{Code: proto.CodeExists, Message: fmt.Sprintf("%s already exists and is not a folder", name), Data: data}
}

// expandTarget is a target path as an upload names it ("~", "~/…" or absolute) with ~ the home, clean.
func (s *uploadService) expandTarget(target string) (string, error) {
	if strings.TrimSpace(target) == "" || (target != "~" && !strings.HasPrefix(target, "~/") && !filepath.IsAbs(target)) {
		return "", fmt.Errorf("the path must be absolute or start with ~/: %q", target)
	}
	if s.home == "" {
		return "", uploadReadOnlyError(target)
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		return filepath.Join(s.home, strings.TrimPrefix(target, "~")), nil
	}
	return filepath.Clean(target), nil
}

// makeWritableDir makes the folder want (absolute) and those missing on the way, only where a client may write:
// checked before anything is made, with the links of the part that exists resolved (realPath answers the rest as
// named), so a folder out of bounds is never created, not even empty.
func (s *uploadService) makeWritableDir(want string, migration ...bool) error {
	real, err := s.host.RealPath(AbsLocal(want))
	if err != nil && (!errors.Is(err, fs.ErrNotExist) || real == "") {
		return s.host.ExplainDenied(want, err)
	}
	if len(migration) > 0 && migration[0] {
		err = s.host.AssistantMigrationWritable(real)
	} else {
		err = s.host.Writable(real)
	}
	if err != nil {
		return err
	}
	return os.MkdirAll(real, 0o755)
}

// agentStartupPaths are what the shell, the desktop or git run by themselves, relative to the home (folded): an
// Agent's transfer (dest=path) never writes one, nor a folder holding one, so a file sent to another computer does
// not become a program that runs there. The write guard already keeps ~/.ssh, ~/Library (LaunchAgents) and Persona's
// own folders out.
var agentStartupPaths = []string{
	".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin",
	".zlogout", ".cshrc", ".tcshrc", ".login", ".logout", ".xprofile", ".xinitrc", ".xsession", ".gitconfig",
	".config/autostart", ".config/systemd", ".config/fish", ".config/environment.d", ".config/git", ".local/share/systemd",
	".config/powershell", "documents/powershell", "documents/windowspowershell",
}

// agentWritable refuses an Agent's transfer target (absolute, clean) that is, is in or holds one of
// agentStartupPaths.
func AgentStartupWritable(target, home string, host UploadHost) error {
	target = AbsLocal(target)
	real, err := host.RealPath(target)
	if err != nil && (!errors.Is(err, fs.ErrNotExist) || real == "") {
		// Replacing a broken symlink loop at target itself does not follow the final link; validate its parent
		// directory and check the unfollowed path against agentStartupPaths.
		if errors.Is(err, localpath.ErrTooManyLinks) {
			if st, lerr := os.Lstat(target); lerr == nil && st.Mode()&fs.ModeSymlink != 0 {
				parent, perr := host.RealPath(AbsLocal(filepath.Dir(target)))
				if perr != nil && (!errors.Is(perr, fs.ErrNotExist) || parent == "") {
					return host.ExplainDenied(target, perr)
				}
				real = filepath.Join(parent, filepath.Base(target))
			} else {
				return host.ExplainDenied(target, err)
			}
		} else {
			return host.ExplainDenied(target, err)
		}
	}
	for _, p := range []string{uploadFold(target), uploadFold(real)} {
		rel, ok := uploadHomeRel(p, home)
		if !ok {
			continue
		}
		for _, s := range agentStartupPaths {
			if rel == s || strings.HasPrefix(rel, s+"/") || strings.HasPrefix(s, rel+"/") {
				return &rpc.Error{Code: proto.CodeReadOnly, Message: fmt.Sprintf("%s is a file the shell or the desktop runs by itself; files sent between computers do not go there", target)}
			}
		}
	}
	return nil
}

// beginAt opens an upload to the path target (dest=path, an Agent's transfer): "~/" or absolute; an existing folder
// (or one named with a final "/") takes it under name, anything else is its new path. makeDirs makes the folders
// missing on the way; unpack and conflict are beginIntoAs's.
func (s *uploadService) beginAt(target, name, conflict string, size int64, makeDirs, unpack bool, extra func(string) error,
	migration ...bool) (string, error) {
	allowMigration := len(migration) > 0 && migration[0]
	if err := ValidateUploadConflict(conflict); err != nil {
		return "", err
	}
	if err := ValidateUploadSize(size, proto.MaxAgentTransferBytes); err != nil {
		return "", err
	}
	want, err := s.expandTarget(target)
	if err != nil {
		return "", err
	}
	want = AbsLocal(want)
	folder := strings.HasSuffix(target, "/") || target == "~"
	if real, err := s.host.RealPath(want); err == nil {
		if st, err := os.Stat(real); err == nil && st.IsDir() {
			folder = true
		}
	}
	dir, base := want, name
	if !folder {
		dir, base = filepath.Dir(want), filepath.Base(want)
	}
	if err := s.uploadPathCheckWith(true, extra, allowMigration)(filepath.Join(dir, CleanUploadNameForOS(base, runtime.GOOS == "windows"))); err != nil {
		return "", err
	}
	if makeDirs {
		if err := s.makeWritableDir(dir, allowMigration); err != nil {
			return "", err
		}
	}
	return s.beginIntoWithPolicy(dir, "", base, conflict, size, proto.MaxAgentTransferBytes, unpack, true, extra, allowMigration)
}

// beginInbox opens an upload into the machine's receive folder (dest=inbox, docs/protocol/file-transfer.md): dir is the
// folder the hub's config names for this machine ("": proto.DefaultInboxDir), "~/" or absolute, and only a folder the
// phone may write to (writeguard.go). It is made when missing. The file keeps its name; a taken one gets " 2",
// " 3"… (conflict keep), so nothing there is ever replaced.
func (s *uploadService) beginInbox(dir, name string, size int64, unpack bool, extra func(string) error) (string, error) {
	if dir == "" {
		dir = proto.DefaultInboxDir
	}
	if strings.TrimSpace(dir) == "" || (dir != "~" && !strings.HasPrefix(dir, "~/") && !filepath.IsAbs(dir)) {
		return "", fmt.Errorf("the receive folder must be absolute or start with ~/: %q", dir)
	}
	if s.home == "" {
		return "", uploadReadOnlyError(dir)
	}
	want, err := s.expandTarget(dir)
	if err != nil {
		return "", err
	}
	if err := ValidateUploadSize(size, proto.MaxInboxUploadBytes); err != nil {
		return "", err
	}
	want = AbsLocal(want)
	if err := s.uploadPathCheckWith(false, extra)(filepath.Join(want, CleanUploadNameForOS(name, runtime.GOOS == "windows"))); err != nil {
		return "", err
	}
	// writableDir checks again once it exists.
	if err := s.makeWritableDir(want); err != nil {
		return "", err
	}
	return s.beginIntoWithPolicy(want, "", name, proto.UploadConflictKeep, size, proto.MaxInboxUploadBytes, unpack, false, extra)
}

// attachmentDir is where a chat attachment is kept (dest=attachment): beside the pictures the chat sent that day
// (saveImages), in the node's own folder, which agents may read (agentsandbox.go) and nothing sweeps.
func attachmentDir(nodeDir string, now time.Time) string {
	return filepath.Join(nodeDir, "uploads", now.Format("2006-01-02"))
}

// beginAttachment opens an upload of a file sent with a chat message, kept for good (dest=attachment): its own name
// in attachmentDir, a taken one numbered " 2", " 3"… so nothing there is ever replaced.
func (s *uploadService) beginAttachment(name string, size int64, now time.Time) (string, error) {
	dir := attachmentDir(s.dir, now)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	clean := CleanUploadNameForOS(name, runtime.GOOS == "windows")
	if _, err := os.Lstat(filepath.Join(dir, clean)); osproc.NameTooLong(err, clean) {
		stem, ext := SplitUploadName(clean)
		clean = CleanUploadNameForOS(stem+ext, runtime.GOOS == "windows")
	}
	id, err := s.uploads.BeginIn(dir, clean, size, proto.MaxUploadBytes, false)
	if err != nil {
		return "", err
	}
	s.uploads.Configure(id, true, dir, proto.UploadConflictKeep, false, nil, false)
	return id, nil
}

// uploadCall serves the file.upload.* methods.
func (s *uploadService) Call(method string, params json.RawMessage) (any, error) {
	var p struct {
		UploadID            string                     `json:"upload_id"`
		Name                string                     `json:"name"`
		Dest                string                     `json:"dest"`
		HealthDir           string                     `json:"health_dir"`
		Dir                 string                     `json:"dir"`
		Cwd                 string                     `json:"cwd"`
		Conflict            string                     `json:"conflict"`
		Path                string                     `json:"path"`
		MakeDirs            bool                       `json:"make_dirs"`
		AssistantMigration  bool                       `json:"assistant_migration"`
		SHA256              string                     `json:"sha256"`
		Unpack              bool                       `json:"unpack"`
		SessionID           string                     `json:"session_id"`
		BoundaryConstraints *proto.BoundaryConstraints `json:"boundary_constraints,omitempty"`
		Size                int64                      `json:"size"`
		Offset              int64                      `json:"offset"`
		Data                []byte                     `json:"data"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	switch method {
	case methodFileUploadBegin:
		var id string
		var err error
		extra, bcActive := s.uploadBoundaryCheck(p.SessionID, p.BoundaryConstraints, p.Cwd)
		bcChecked := false
		switch p.Dest {
		case "":
			id, err = s.uploads.BeginIn(os.TempDir(), p.Name, p.Size, proto.MaxUploadBytes, false)
		case proto.UploadDestTerminal:
			dir := TerminalUploadDir(s.dir, time.Now())
			if err = os.MkdirAll(dir, 0o700); err == nil {
				id, err = s.uploads.BeginIn(dir, p.Name, p.Size, proto.MaxTerminalUploadBytes, true)
			}
		case proto.UploadDestFile:
			dir := FileUploadDir(s.dir, time.Now())
			if err = os.MkdirAll(dir, 0o700); err == nil {
				id, err = s.uploads.BeginIn(dir, p.Name, p.Size, proto.MaxFileUploadBytes, true)
			}
		case proto.UploadDestHealth:
			var dir string
			if dir, err = HealthReportsDirOf(s.home, p.HealthDir); err == nil {
				if err = os.MkdirAll(dir, 0o700); err == nil {
					id, err = s.uploads.BeginIn(dir, p.Name, p.Size, proto.MaxUploadBytes, false)
				}
			}
		case proto.UploadDestDir:
			bcChecked = bcActive
			id, err = s.beginIntoWithPolicy(p.Dir, p.Cwd, p.Name, p.Conflict, p.Size, proto.MaxDirUploadBytes, p.Unpack, false, extra)
		case proto.UploadDestInbox:
			bcChecked = bcActive
			id, err = s.beginInbox(p.Dir, p.Name, p.Size, p.Unpack, extra)
		case proto.UploadDestPath:
			bcChecked = bcActive
			id, err = s.beginAt(p.Path, p.Name, p.Conflict, p.Size, p.MakeDirs, p.Unpack, extra, p.AssistantMigration)
		case proto.UploadDestAttachment:
			id, err = s.beginAttachment(p.Name, p.Size, time.Now())
		default:
			err = fmt.Errorf("unknown upload destination %q", p.Dest)
		}
		if err == nil && p.Unpack && p.Dest != proto.UploadDestDir && p.Dest != proto.UploadDestInbox && p.Dest != proto.UploadDestPath {
			s.uploads.Abort(id)
			err = fmt.Errorf("unpack is for dest=path, dir or inbox, not %q", p.Dest)
		}
		if err == nil && p.SHA256 != "" {
			if err = s.uploads.Expect(id, p.SHA256); err != nil {
				s.uploads.Abort(id)
			}
		}
		if err != nil {
			return nil, err
		}
		res := map[string]any{"upload_id": id, "chunk_bytes": proto.UploadChunkBytes}
		if p.Dest == proto.UploadDestDir || p.Dest == proto.UploadDestInbox || p.Dest == proto.UploadDestFile || p.Dest == proto.UploadDestAttachment ||
			p.Dest == proto.UploadDestPath {
			res["dest"] = p.Dest // the hub checks it: a node from before dest=dir would quietly use the temp directory
		}
		if p.AssistantMigration {
			res["assistant_migration"] = true
		}
		if p.SHA256 != "" {
			res["sha256"] = true // checked at the end: a node from before would keep bytes that do not match
		}
		if p.Unpack {
			res["unpack"] = true // a node from before would keep the zip as a file
		}
		if p.Dest == proto.UploadDestHealth && p.HealthDir != "" {
			res["health_dir"] = p.HealthDir // the same for another manager's health space
		}
		if bcChecked {
			res[proto.ParamBoundaryConstraints] = true
		}
		return res, nil
	case methodFileUploadChunk:
		got, err := s.uploads.Chunk(p.UploadID, p.Offset, p.Data)
		if err != nil {
			return nil, err
		}
		return map[string]any{"received": got}, nil
	case methodFileUploadEnd:
		f, err := s.uploads.EndFile(p.UploadID, time.Now())
		if err != nil {
			return nil, err
		}
		s.logf("file from the phone: %s (%d bytes)", f.Path, f.Size)
		return f, nil
	case methodFileUploadAbort:
		s.uploads.Abort(p.UploadID)
		return map[string]any{"ok": true}, nil
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// PathCheck returns the final-path validator for an upload.
func (s *uploadService) PathCheck(agent bool, extra func(string) error, migration ...bool) func(string) error {
	return s.uploadPathCheckWith(agent, extra, migration...)
}
