# opsctx

A read-only command-line tool that collects the context of an incident from Prometheus and Alertmanager, as JSON that is small enough for an AI agent to read.

```console
$ opsctx bundle HighErrorRate --match instance=web-2 | jq '.data.window | {query, condition, series: [.series[].summary]}'
{
  "query": "shop_error_ratio",
  "condition": "> 0.05",
  "series": [
    {
      "points": 30,
      "first": "0.01",
      "last": "0.3",
      "min": "0.01",
      "max": "0.3"
    }
  ]
}
```

That one command also returned the alert, its rule, the silences that fit it and four related alerts: 3 KB in all. The data is made up, and comes from the integration test.

- **Bounded.** Series, points, bytes, time range and request time all have limits. If something is cut, the output says what, how much, and how to narrow the request.
- **Predictable.** Versioned JSON on stdout, JSON errors on stderr, and an exit code for each kind of result.
- **Read-only.** It can only send GET requests. `--dry-run` prints them, without the login, and sends nothing.

## Install

With [Homebrew](https://brew.sh/), on macOS or Linux:

```bash
brew install --cask hellosyed/tap/opsctx
```

With [Go](https://go.dev/) 1.26 or later:

```bash
go install github.com/hellosyed/opsctx/cmd/opsctx@latest
```

Or download an archive from the [releases](https://github.com/hellosyed/opsctx/releases). The binaries are not signed by Apple, so macOS may block a downloaded one. The Homebrew cask takes care of that by removing the quarantine flag.

## Quick start

```bash
export OPSCTX_PROMETHEUS_URL=http://127.0.0.1:9090
export OPSCTX_ALERTMANAGER_URL=http://127.0.0.1:9093

opsctx alerts                       # what is firing
opsctx bundle <fingerprint>         # everything about one of them
```

To let an agent use it, allow the command `opsctx` and tell the agent to run `opsctx guide` first. That prints [AGENTS.md](AGENTS.md): when to use which command, limits, exit codes, and why text in alerts is not to be trusted.

## Commands

| Command | What it does |
| --- | --- |
| `alerts` | Lists firing alerts, the newest first |
| `silences` | Lists active and pending silences |
| `rules` | Lists alerting rules, firing ones first |
| `query <promql>` | Runs a query, at one moment or with `--since` over a range |
| `window <alert>` | Shows the metric behind an alert around the time it started |
| `bundle <alert>` | Returns the window, the rule, silences and related alerts in one document |
| `guide` | Prints the guide for agents |
| `version` | Prints the version |

An alert is a fingerprint or a name. If a name fits several alerts, `opsctx` lists them and doesn't guess.

An alert rule such as `error_ratio > 0.05` returns nothing while the value is below 0.05, so a graph of it hides how the value got there. `window` takes the condition off if it can do so safely, and says so if it can't.

`opsctx <command> --help` lists the flags. [docs/output.md](docs/output.md) describes every field.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Done. The output may still be shortened, see `truncated` |
| 1 | Internal error |
| 2 | Wrong usage or settings, or an alert name that fits several alerts |
| 3 | Nothing found |
| 4 | Login refused |
| 5 | Prometheus or Alertmanager can't be reached or didn't answer in time |
| 6 | Partial result, see `errors` |
| 7 | The backend refused the request, or its answer can't be used |

## Login

Set these in the environment. The same exist with `OPSCTX_ALERTMANAGER`.

| Variable | Meaning |
| --- | --- |
| `OPSCTX_PROMETHEUS_URL` | Base URL, with the path prefix if there is one |
| `OPSCTX_PROMETHEUS_TOKEN` or `OPSCTX_PROMETHEUS_TOKEN_FILE` | Bearer token, or a file that contains it |
| `OPSCTX_PROMETHEUS_USERNAME` | Name for basic authentication |
| `OPSCTX_PROMETHEUS_PASSWORD` or `OPSCTX_PROMETHEUS_PASSWORD_FILE` | Password, or a file that contains it |
| `OPSCTX_PROMETHEUS_CA_FILE` | Certificate authority, if the system doesn't know it |

The login is never printed. It is not accepted as a flag or in a URL, where other programs could see it. Redirects are not followed, so it can't be sent to another host.

## Limits

- Prometheus with Alertmanager, tested with 3.17 and 0.35. Others that serve the same APIs, such as Thanos or Mimir, may work, but are not tested. There is no way to set a tenant header.
- `bundle` needs the rule to be in the Prometheus that it asks. For alerts from elsewhere, the rule and window are missing and the exit code is 6.
- `window` looks at the start of the alert. For the present, use `query --since`.
- `opsctx` can't tell text that was written to mislead an agent from any other text. It marks the output as untrusted, and the rest is up to the agent and its permissions.
- A query can be expensive for Prometheus even if its result is small. `--timeout` is passed on, and the server's own limits apply.

## Alternatives

- [`promtool`](https://prometheus.io/docs/prometheus/latest/command-line/promtool/) and [`amtool`](https://github.com/prometheus/alertmanager#amtool) come with Prometheus and Alertmanager. They do much more, such as checking rules and adding silences. Each knows one of the two services, and their documentation mentions no limits on the size of query output.
- [prometheus-mcp](https://github.com/prometheus/prometheus-mcp) and [mcp-grafana](https://github.com/grafana/mcp-grafana) are MCP servers, and the better choice for an agent that can't run commands. Both have options to limit results.
- [gcx](https://github.com/grafana/gcx) is Grafana's CLI for people and agents. If you have Grafana, look at it first: it covers logs, traces and dashboards too.
- [obz](https://github.com/alibaba/obz-cli) is a CLI for agents that queries metrics, logs and traces in many backends, also with JSON and fixed exit codes.
- [HolmesGPT](https://github.com/HolmesGPT/holmesgpt) and [AlertINT](https://github.com/alertint/alertint-agent) investigate alerts themselves, with a language model that you connect.

`opsctx` is for one small job: an agent, or a script, that already has a shell gets one alert's context straight from Prometheus and Alertmanager, in one bounded call. It has no server, no model and no dependencies.

## Working on it

You need Go and [golangci-lint](https://golangci-lint.run/), and Docker for the integration tests.

```bash
go test ./...
golangci-lint run ./...
go test -tags integration ./test/integration/ # starts a real Prometheus and Alertmanager
go test ./internal/cli -update                # rewrites the golden files; check the diff
```

[docs/releasing.md](docs/releasing.md) explains how to release.

## License

[Apache 2.0](LICENSE)
