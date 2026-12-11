package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/alecthomas/kong"
	"github.com/steipete/spogo/internal/app"
)

// PrepareFunc lets callers inject dependencies (for example a warm client
// owned by the daemon) into the freshly-built app context. The returned
// function, when non-nil, runs once the command has finished.
type PrepareFunc func(*app.Context) func()

// RunArgs parses args with the same Kong command tree used by the binary and
// executes the selected command. It is the single execution path shared by the
// one-shot CLI and the daemon so command semantics cannot drift.
func RunArgs(ctx context.Context, args []string, out, errOut io.Writer, prepare PrepareFunc) int {
	command := New()
	exitCode := -1
	parser, err := kong.New(
		command,
		kong.Name("spogo"),
		kong.Description("Spotify power CLI using browser cookies or official OAuth."),
		kong.UsageOnError(),
		kong.Writers(out, errOut),
		kong.Vars(VersionVars()),
		kong.Exit(func(code int) {
			exitCode = code
		}),
	)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	RegisterCompletion(parser)
	if exitCode >= 0 {
		return exitCode
	}
	kctx, err := parser.Parse(args)
	if exitCode >= 0 {
		return exitCode
	}
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	if command.Completion.Shell != "" {
		if err := WriteCompletion(kctx, command.Completion.Shell); err != nil {
			_, _ = fmt.Fprintln(errOut, err)
			return 2
		}
		return 0
	}
	settings, err := command.Globals.Settings()
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	appCtx, err := app.NewContext(settings)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 1
	}
	appCtx.Output.Out = out
	appCtx.Output.Err = errOut
	if ctx != nil {
		appCtx.SetCommandContext(ctx)
	}
	if err := appCtx.ValidateProfile(); err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	if prepare != nil {
		if release := prepare(appCtx); release != nil {
			defer release()
		}
	}
	if err := kctx.Run(appCtx); err != nil {
		appCtx.Output.Errorf("%v", err)
		return app.ExitCode(err)
	}
	return 0
}
