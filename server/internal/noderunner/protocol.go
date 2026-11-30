// Package noderunner hosts a headless process independently of the node control plane.
// It is internal infrastructure; no node capability is advertised until adoption is wired.
//
//persona:layer application
package noderunner

import (
	"errors"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/lazyre"
)

const MaxLogBytes int64 = 64 << 20
const maxFrame = 2 << 20

var validID = lazyre.New(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func paths(dir, conv string) (string, string, error) {
	if !validID.MatchString(conv) {
		return "", "", errors.New("invalid runner conversation id")
	}
	root := filepath.Join(dir, "run", "runners")
	return filepath.Join(root, conv+".sock"), filepath.Join(root, conv+".json"), nil
}
