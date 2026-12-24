// Package cli is the command line of opsctx.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hellosyed/opsctx/internal/api"
	"github.com/hellosyed/opsctx/internal/report"
)

// App is what a run of opsctx needs from the outside.
type App struct {
	Stdout, Stderr io.Writer
	Env            func(string) string
	Now            func() time.Time
	Version        string
	Commit         string
	Guide          string // printed by "opsctx guide"
}

type command struct {
	name    string
	args    string
	summary string
	detail  string
	nargs   int
	// offline commands take no flags for backends or limits.
	offline bool
	flags   func(*flag.FlagSet, *options)
	run     func(context.Context, *call) error
}

// call is one run of a command.
type call struct {
	app  *App
	opts *options
	arg  string
	now  time.Time
	doc  *report.Document
	text *report.Text
	plan []api.PlannedRequest
}

func commands() []command {
	return []command{
		alertsCommand(), silencesCommand(), rulesCommand(), queryCommand(), windowCommand(), bundleCommand(),
		{name: "guide", offline: true, summary: "Print the guide for agents, as Markdown"},
		{name: "version", offline: true, summary: "Print the version", run: runVersion},
	}
}

// Run runs opsctx with args, which don't include the program's name, and
// returns the exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.fail(report.Usage("no command was given", "run opsctx --help"))
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		return a.print(a.overview())
	case "--version", "-version":
		args = []string{"version"}
	}

	all := commands()
	i := slices.IndexFunc(all, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		return a.fail(report.Usage(fmt.Sprintf("there is no command %q", args[0]), "run opsctx --help"))
	}
	cmd := all[i]

	opts := &options{}
	fs := opts.flagSet(cmd)
	positional, err := parse(fs, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return a.print(a.help(cmd, fs))
	}
	help := "run opsctx " + cmd.name + " --help"
	if err != nil {
		return a.fail(report.Usage(err.Error(), help))
	}
	if len(positional) != cmd.nargs {
		message := fmt.Sprintf("%s takes %d argument(s) and got %d", cmd.name, cmd.nargs, len(positional))
		return a.fail(report.Usage(message, help+"; put queries in single quotes"))
	}
	if cmd.name == "guide" {
		return a.print(a.Guide)
	}
	if err := opts.validate(cmd); err != nil {
		return a.fail(err)
	}

	now := a.Now().UTC()
	c := &call{app: a, opts: opts, now: now, text: &report.Text{Max: opts.maxText}, doc: &report.Document{
		Schema: report.Schema, Command: cmd.name, Status: report.StatusOK, GeneratedAt: now.Format(time.RFC3339),
	}}
	if cmd.nargs == 1 {
		c.arg = positional[0]
	}
	return c.finish(cmd.run(ctx, c))
}

// finish prints the document or the error, and returns the exit code.
func (c *call) finish(err error) int {
	d := c.doc
	if err != nil {
		e := report.AsError(err)
		if e.Code != report.CodeNotFound {
			return c.app.fail(e)
		}
		d.Data, d.Status = nil, report.StatusEmpty
		d.Errors = append(d.Errors, e)
	}

	switch {
	case c.opts.dryRun && !d.IsOffline():
		d.Status, d.Data = report.StatusDryRun, map[string]any{"requests": c.plan}
	case d.Status == report.StatusEmpty:
		d.ExitCode = report.ExitNotFound
	case len(d.Errors) > 0:
		d.Status, d.ExitCode = report.StatusPartial, report.ExitPartial
	}
	if d.Data != nil && !c.opts.dryRun && !d.IsOffline() {
		d.Notice = report.Notice
	}
	c.text.Report(d)

	out, err := d.Encode(c.opts.maxBytes, c.opts.pretty)
	if err != nil {
		return c.app.fail(err)
	}
	for _, e := range d.Errors {
		c.app.logError(e, d.ExitCode)
	}
	if _, err := c.app.Stdout.Write(out); err != nil {
		return report.ExitInternal
	}
	return d.ExitCode
}

// fail prints err on stderr and returns its exit code.
func (a *App) fail(err error) int {
	e := report.AsError(err)
	a.logError(e, e.Code.Exit())
	return e.Code.Exit()
}

func (a *App) logError(e *report.Error, exitCode int) {
	line, err := report.Marshal(map[string]any{"schema": report.Schema, "exit_code": exitCode, "error": e}, false)
	if err != nil {
		line = []byte(`{"schema":"` + report.Schema + `","exit_code":1,"error":{"code":"internal","message":"could not encode an error"}}` + "\n")
	}
	_, _ = a.Stderr.Write(line)
}

func (a *App) print(text string) int {
	if _, err := io.WriteString(a.Stdout, text); err != nil {
		return report.ExitInternal
	}
	return report.ExitOK
}

func runVersion(_ context.Context, c *call) error {
	c.doc.Data = map[string]string{
		"version": c.app.Version, "commit": c.app.Commit,
		"go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH,
	}
	return nil
}

// parse reads flags before, between and after the arguments. After "--"
// everything is an argument.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest, positional []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i+1:]
	}
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return append(positional, rest...), nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

const exitCodes = `Exit codes:
  0  done; the output may still be shortened, see "truncated"
  1  internal error
  2  wrong usage or settings, or an alert name that fits several alerts
  3  nothing found
  4  login refused
  5  Prometheus or Alertmanager can't be reached or didn't answer in time
  6  partial result, see "errors"
  7  the backend refused the request, or its answer can't be used
`

func (a *App) overview() string {
	var b strings.Builder
	b.WriteString("opsctx reads incident context from Prometheus and Alertmanager and prints bounded JSON.\nIt never writes to them.\n\nUsage:\n  opsctx <command> [flags]\n\nCommands:\n")
	for _, c := range commands() {
		fmt.Fprintf(&b, "  %-24s %s\n", strings.TrimSpace(c.name+" "+c.args), c.summary)
	}
	b.WriteString(`
Settings:
  OPSCTX_PROMETHEUS_URL, OPSCTX_ALERTMANAGER_URL
      Base URLs, such as http://127.0.0.1:9090
  OPSCTX_PROMETHEUS_TOKEN, or _TOKEN_FILE
  OPSCTX_PROMETHEUS_USERNAME with _PASSWORD, or _PASSWORD_FILE
  OPSCTX_PROMETHEUS_CA_FILE
      Login and certificate authority. The same exist for OPSCTX_ALERTMANAGER.

`)
	b.WriteString(exitCodes)
	b.WriteString("\nRun opsctx <command> --help for its flags, and opsctx guide for the guide for agents.\n")
	return b.String()
}

func (a *App) help(cmd command, fs *flag.FlagSet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n", cmd.summary)
	if cmd.detail != "" {
		fmt.Fprintf(&b, "\n%s\n", cmd.detail)
	}
	fmt.Fprintf(&b, "\nUsage:\n  opsctx %s [flags]\n", strings.TrimSpace(cmd.name+" "+cmd.args))
	first := true
	fs.VisitAll(func(f *flag.Flag) {
		if first {
			b.WriteString("\nFlags:\n")
			first = false
		}
		kind, usage := flag.UnquoteUsage(f)
		fmt.Fprintf(&b, "  %-26s %s", strings.TrimSpace("--"+f.Name+" "+kind), usage)
		if f.DefValue != "" && f.DefValue != "false" {
			fmt.Fprintf(&b, " (default %s)", f.DefValue)
		}
		b.WriteString("\n")
	})
	if !cmd.offline {
		b.WriteString("\n" + exitCodes)
	}
	return b.String()
}
