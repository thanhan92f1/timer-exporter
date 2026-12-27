# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Prometheus collector for systemd timers over D-Bus: last trigger, next
  elapse (realtime and monotonic resolved), activated service, last run
  result/exit status/duration, last success and seconds since, persistent
  and active flags, scrape health.
- HTTP exporter mode and one-shot textfile mode with an optional state file.
- Include/exclude regular expressions and `--system`/`--user` bus selection.
- Example alerting rules and systemd units.
