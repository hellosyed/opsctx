# Output

This is the reference for the format `opsctx/v1`. Within a version, fields may be added, but not removed, renamed or given another meaning. Ignore fields that you don't know.

## Streams

| Exit code | stdout | stderr |
| --- | --- | --- |
| 0, 3, 6 | One JSON document | One JSON object per error, if there are any |
| 1, 2, 4, 5, 7 | Empty | One JSON object |

`--help` and `opsctx guide` print text instead.

JSON is on one line, or indented with `--pretty`. Times are RFC 3339 in UTC, except in points.

## Document

| Field | Meaning |
| --- | --- |
| `schema` | `opsctx/v1` |
| `command` | The command that ran |
| `status` | `ok`, `empty` (exit code 3), `partial` (6) or `dry_run` |
| `exit_code` | The exit code |
| `generated_at` | When the command started, by the clock of this machine |
| `notice` | A reminder that text from the backends is data. There if `data` has any |
| `data` | See [Data](#data). `null` if the alert or its rule was not found |
| `truncated` | What was left out. Always there, empty if nothing was |
| `warnings` | Texts, up to about ten |
| `errors` | Parts that are missing, as in [Errors](#errors) |

### Truncation

| Field | Meaning |
| --- | --- |
| `what` | `alerts`, `silences`, `rules`, `series`, `related_alerts`, `points`, `points_per_series` or `text_characters` |
| `limit` | The flag that cut it |
| `kept`, `total` | How many are there, and how many there were |
| `hint` | How to ask for less, or get more |

`total` is exact, because `opsctx` reads the whole answer and cuts it afterwards. An answer of more than 16 MiB is not read: that is the error `too_large`.

- `points_per_series` means that `--step` was longer than asked for. Its `total` is what the asked step would have given.
- `text_characters` counts only texts that were cut. They end in `…`. Items that `--max-bytes` drops afterwards are counted too.
- With `--max-bytes`, whole items are dropped until the document fits, never half of one. In a bundle, related alerts go first, then silences, then series.

Truncation alone doesn't change the exit code.

## Errors

On stderr, each line is `{"schema": ..., "exit_code": ..., "error": {...}}`. The `error` object is the same as in `errors`:

| Field | Meaning |
| --- | --- |
| `code` | See below |
| `message` | What happened. May contain text from the backend |
| `hint` | What to do about it. Not always there |
| `backend` | `prometheus` or `alertmanager`, if one of them is involved |
| `section` | In a partial bundle, what is missing: `silences`, `rule` or `window`. Without the rule there is no window either |
| `candidates`, `candidates_total` | With `ambiguous`: up to ten alerts with `fingerprint`, `starts_at` and `labels`, and how many fit |

| Code | Exit code | Meaning |
| --- | --- | --- |
| `internal` | 1 | A bug |
| `usage` | 2 | Wrong command, flag or setting |
| `ambiguous` | 2 | Several alerts fit |
| `not_found` | 3 | No such alert, or no rule for it |
| `auth` | 4 | HTTP 401 or 403 |
| `unreachable` | 5 | No connection, or HTTP 502 or 503 |
| `timeout` | 5 | No answer in time, or the query took too long |
| `rejected` | 7 | Any other HTTP error, such as a query that doesn't parse |
| `bad_response` | 7 | Not the expected JSON, or a redirect |
| `too_large` | 7 | The answer is over 16 MiB, or can't be made to fit `--max-bytes` |

In a bundle, any error after the alert was found gives exit code 6. If the alert itself can't be fetched, the exit code is that of the error.

## Data

### alerts

`counts` has `active` and `suppressed`, before any limit. `alerts` has the newest first:

`fingerprint`, `name`, `state` (`active` or `suppressed`), `starts_at`, `labels`, `annotations`, `receivers`, and, if there are any, `silenced_by`, `inhibited_by` and `muted_by`.

### silences

`counts` has `active`, `pending` and `expired`. `silences` has the active ones first, and those that end soonest first within a state:

`id`, `state`, `matchers` (such as `service=~"check.*"`), `starts_at`, `ends_at`, `created_by`, `comment`.

### rules

`counts` has `firing`, `pending`, `inactive` and `other`. It covers all rules that Prometheus returned, before `--state`. `rules` has the firing ones first:

`name`, `group`, `file`, `state`, `expr`, `for_seconds`, `keep_firing_for_seconds`, `labels`, `annotations` (as templates), `active_alerts`, `health`, `last_error` if there is one, `last_evaluation`.

### query

`query`, `result_type`, `series`, and either `at` or `range` with `start`, `end` and `step_seconds`.

A series has `labels`, `points`, and for a range a `summary` with `points`, `first`, `last`, `min` and `max`, which skip `NaN`. A point is `[unix seconds, "value"]`. Scalars and strings are one series without labels. Native histogram samples are only counted, in `histogram_samples`.

### window

- `alert`: as in `alerts`.
- `rule`: as in `rules`.
- `window`: `query`, `condition`, `start`, `end`, `step_seconds`, `alert_series_only`, `series`.

The range goes from `--before` before the condition became true, which is the start of the alert minus the rule's `for`, to `--after` after the start of the alert, or to now.

`condition` is what was taken off the rule's expression, such as `> 0.05`. It is only taken off if there is exactly one comparison outside of brackets and no `and`, `or` or `unless`, and if the value comes from a metric. Otherwise `query` is the whole expression, and a warning says that points may be missing.

`alert_series_only` is true if the series were filtered by the labels of the alert. If none fits, all are listed with a warning.

### bundle

The fields of `window`, and:

- `silences`: active and pending ones that fit the alert, as in `silences`.
- `related_alerts`: other alerts with at least one label in common, not counting `alertname` and `severity`. Those with the most `shared_labels` come first, then those that started closest to it. They have `fingerprint`, `name`, `state`, `starts_at`, `shared_labels` and `labels`.

`silences`, `rule` and `window` are `null` if they could not be fetched. `"silences": []` means that there are none.

### Dry run

`requests` has `backend`, `method`, `url`, `headers`, `timeout`, `exact` and `note`. The login is `[redacted]`. If `exact` is false, the URL has `<placeholders>` for values from earlier answers, and `note` explains them.
