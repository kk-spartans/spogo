package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/steipete/spogo/internal/cli"
	"github.com/steipete/spogo/internal/daemon"
)

var exitFunc = os.Exit

func main() {
	exitFunc(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out io.Writer, errOut io.Writer) int {
	mode := daemon.Mode(args)
	if mode != daemon.ModeOff && daemon.ShouldProxy(args) {
		code, handled := daemon.Call(daemon.DefaultSocketPath(), args, out, errOut)
		if handled {
			return code
		}
		if mode == daemon.ModeOn {
			_, _ = fmt.Fprintln(errOut, "spogo: daemon requested but not reachable")
			return 1
		}
	}
	return cli.RunArgs(context.Background(), args, out, errOut, nil)
}
