package guard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"xpanel/pkg/agentproto"
)

// CLIMain is "xpanel-agent guard off|on|status|undo <id>|undo-all|trust-panel".
func CLIMain(args []string) {
	if err := cli(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func cli(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := agentproto.NewClient(agentproto.DefaultSocket)
	var st agentproto.GuardStatus
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "off": // works even when the agent hangs
		if err := SetOff(true); err != nil {
			return err
		}
		fmt.Println("Guard stopped. Actions already taken stay until they expire: xpanel-agent guard undo-all")
		return nil
	case "on":
		return SetOff(false)
	case "undo":
		if len(args) == 2 {
			return c.Call(ctx, agentproto.ActionGuardUndo, agentproto.GuardRef{ID: args[1]}, nil)
		}
	case "undo-all", "status":
		if err := c.Call(ctx, agentproto.ActionGuardStatus, nil, &st); err != nil {
			return err
		}
		if cmd == "status" {
			fmt.Printf("enabled=%v mode=%s off=%v paused=%v\n", st.Config.Enabled, st.Config.Mode, st.Off, st.Paused)
		}
		var errs []error
		for _, a := range st.Active {
			fmt.Println(a.ID, a.Kind, strings.Join(strings.Fields(a.IP+" "+a.User+" "+a.Domain+" "+a.Unit+" "+a.Sender+" "+a.Key), " "))
			if cmd == "undo-all" {
				errs = append(errs, c.Call(ctx, agentproto.ActionGuardUndo, agentproto.GuardRef{ID: a.ID}, nil))
			}
		}
		return errors.Join(errs...)
	case "trust-panel": // the installer, before it restarts the agent
		var b Baseline
		file := filepath.Join(stateDir, "baseline.json")
		if !readJSON(file, &b) {
			return nil
		}
		b.Version = "installer" // the agent takes the new programs over at start
		return writeJSON(file, b)
	}
	return errors.New("usage: xpanel-agent guard off | on | status | undo <id> | undo-all")
}
