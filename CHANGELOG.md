# Changelog

Notable changes are listed here, in the style of [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- `alerts`, `silences`, `rules` and `query`, with limits on everything they return.
- `window`, which shows the metric behind an alert around the time it started.
- `bundle`, which returns one alert with its rule, window, silences and related alerts.
- Versioned JSON output, JSON errors and an exit code for each kind of result.
- `--dry-run` for every command that contacts a backend.
- `guide`, which prints the guide for agents.

[Unreleased]: https://github.com/hellosyed/opsctx/commits/main
