// Command opsctx reads incident context from Prometheus and Alertmanager.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/hellosyed/opsctx"
	"github.com/hellosyed/opsctx/internal/cli"
	"github.com/hellosyed/opsctx/internal/report"
)

// Set by goreleaser.
var (
	version = ""
	commit  = ""
)

func main() { os.Exit(run()) }

func run() (code int) {
	// Go exits with 2 after a panic, which would look like wrong usage.
	defer func() {
		if p := recover(); p != nil {
			line, _ := report.Marshal(map[string]any{
				"schema": report.Schema, "exit_code": report.ExitInternal,
				"error": report.Error{
					Code: report.CodeInternal, Message: fmt.Sprintf("bug in opsctx: %v", p),
					Hint: "please report it at https://github.com/hellosyed/opsctx/issues",
				},
			}, false)
			_, _ = os.Stderr.Write(line)
			code = report.ExitInternal
		}
	}()
	app := &cli.App{
		Stdout: os.Stdout, Stderr: os.Stderr, Env: os.Getenv, Now: time.Now,
		Version: version, Commit: commit, Guide: opsctx.Guide,
	}
	if app.Version == "" {
		app.Version = "dev"
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			app.Version = info.Main.Version
		}
	}
	return app.Run(context.Background(), os.Args[1:])
}
