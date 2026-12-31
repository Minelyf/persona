package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/link"
)

func accessCmd(e *env, args []string) error {
	path := e.configPath()
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "clear":
		if err := link.ClearAccess(path); err != nil {
			return err
		}
	case len(args) == 3 && args[0] == "set":
		if e.stdinIsTerminal() {
			return link.NewTextError("link-cli.access_input", nil)
		}
		const limit = 8192
		data, err := io.ReadAll(io.LimitReader(e.stdin, limit+1))
		lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
		if err != nil || len(data) > limit || len(lines) != 2 {
			return link.NewTextError("link-cli.access_input", nil)
		}
		if err := link.SetAccess(path, args[1], args[2], lines[0], lines[1]); err != nil {
			return err
		}
	default:
		return errUsage
	}
	c, err := link.Read(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	origin := ""
	if c != nil {
		origin = c.AccessOrigin()
	}
	if origin != "" {
		fmt.Fprintln(e.stdout, terminalText("link-cli.access_origin", i18n.Args{"origin": origin}))
	} else {
		fmt.Fprintln(e.stdout, terminalText("link-cli.access_unset"))
	}
	return nil
}
