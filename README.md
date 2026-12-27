# timer-exporter

A Prometheus exporter for **systemd timers** and the service units they
activate. It answers the questions that matter for scheduled jobs:

* Did the last run of my backup job succeed?
* When did it last succeed, and is that longer ago than it should be?
* When will it run next, and how long did the last run take?

It talks to systemd over D-Bus (no `systemctl` parsing), needs no
privileges, and can run either as a small HTTP exporter or as a one-shot
command that writes a `.prom` file for node_exporter's textfile collector.

## Why

node_exporter's systemd collector reports unit states, but a timer-driven
oneshot service spends most of its life `inactive`, whether its last run
succeeded or not. Alerting on "the nightly job failed" or "the nightly job
has not succeeded for 26 hours" needs the service's `Result`, its
`ExecMain*` timestamps and the timer's schedule, joined per timer. That is
what this exporter does.

## Install

Download a binary for linux/amd64 or linux/arm64 from the
[releases page](https://github.com/thanhan92f1/timer-exporter/releases) and
check it against `SHA256SUMS`:

```sh
sha256sum -c --ignore-missing SHA256SUMS
tar -xzf timer-exporter_v0.1.0_linux_amd64.tar.gz
sudo install -m 0755 timer-exporter_v0.1.0_linux_amd64/timer-exporter /usr/local/bin/
```

Or build from source (Go 1.24 or newer):

```sh
go install github.com/thanhan92f1/timer-exporter/cmd/timer-exporter@latest
```

### As a service

[`examples/timer-exporter.service`](examples/timer-exporter.service) is a
hardened unit (unprivileged system user, read-only file system, syscall
filter). Reading unit properties over the system bus needs no privileges.

```sh
sudo install -D -m 0644 examples/timer-exporter.sysusers /etc/sysusers.d/timer-exporter.conf
sudo systemd-sysusers
sudo install -m 0644 examples/timer-exporter.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now timer-exporter
curl -s http://127.0.0.1:9733/metrics | grep '^systemd_timer_'
```

### Textfile mode (no extra listener)

On hosts that already run node_exporter and should not open another port,
let a timer write the metrics into the textfile collector directory:

```sh
sudo install -m 0644 examples/timer-exporter-textfile.service \
  examples/timer-exporter-textfile.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now timer-exporter-textfile.timer
```

The file is written atomically (temporary file + rename). If systemd could
not be read completely, the file is still written with
`systemd_timer_up 0` and the command exits with status 1.

## Usage

```
timer-exporter [flags]

  --web.listen-address string   address to serve metrics on (default ":9733")
  --web.telemetry-path string   path under which to expose metrics (default "/metrics")
  --timers.include regexp       only export timers whose full unit name matches
  --timers.exclude regexp       do not export timers whose full unit name matches
  --system                      read the system manager (default)
  --user                        read the calling user's service manager instead
  --textfile path               write metrics once to this .prom file and exit
  --state-file path             remember the last success of each timer between runs
  --timeout duration            maximum time one collection may take (default 10s)
  --log.level level             debug, info, warn or error (default "info")
  --version                     print the version and exit
```

Regular expressions are anchored and matched against the full unit name,
including the `.timer` suffix. Exclude wins over include.

```sh
# Only backup-related timers, from the system manager.
timer-exporter --timers.include 'backup-.*\.timer|restic@.*\.timer'

# Everything except the distribution's housekeeping timers.
timer-exporter --timers.exclude 'apt-.*|man-db\.timer|e2scrub_all\.timer'

# The user manager of the account running the exporter
# (run it as a user service: systemctl --user ...).
timer-exporter --user --web.listen-address 127.0.0.1:9734

# One-shot for node_exporter.
timer-exporter --textfile /var/lib/node_exporter/textfile_collector/timers.prom \
  --state-file /var/lib/timer-exporter/state.json
```

Port 9733 is an arbitrary default and is not registered on the Prometheus
default port allocation page; change it if it clashes.

## Metrics

Every per-timer metric carries a `timer` label with the full unit name
(for example `timer="backup.timer"`).

| Metric | Meaning |
| --- | --- |
| `systemd_timer_info{timer,service}` | Always 1; `service` is the unit the timer activates (`Unit=` property). |
| `systemd_timer_active` | 1 if the timer unit is active (scheduled). |
| `systemd_timer_persistent` | 1 if the timer has `Persistent=true`. |
| `systemd_timer_last_trigger_timestamp_seconds` | When the timer last elapsed (`LastTriggerUSec`). Absent if it never did. |
| `systemd_timer_next_elapse_timestamp_seconds` | When the timer elapses next. Absent if it is not scheduled. |
| `systemd_timer_service_running` | 1 while the service's main process is running. |
| `systemd_timer_last_run_start_timestamp_seconds` | `ExecMainStartTimestamp` of the latest run. |
| `systemd_timer_last_run_duration_seconds` | `ExecMainExitTimestamp - ExecMainStartTimestamp` of the latest completed run. |
| `systemd_timer_last_run_success` | 1 if the latest completed run succeeded (`Result=success`), else 0. |
| `systemd_timer_last_run_result{timer,result}` | Always 1; `result` is the service's `Result` (`success`, `exit-code`, `signal`, `timeout`, `start-limit-hit`, ...). |
| `systemd_timer_last_run_exit_status` | `ExecMainStatus` of the latest completed run (exit code or signal number). |
| `systemd_timer_last_success_timestamp_seconds` | When the service last completed successfully, if known. |
| `systemd_timer_seconds_since_last_success` | Seconds since then, computed at scrape time. |
| `systemd_timer_up` | 1 if every timer and service could be read, 0 otherwise. |
| `systemd_timer_scrape_duration_seconds` | Time spent reading systemd. |
| `systemd_timer_timers` | Number of timers exported. |

How the values are derived:

* **Next elapse.** systemd reports a realtime (`OnCalendar=`) and a
  monotonic (`OnBootSec=`, `OnUnitActiveSec=`, ...) next-elapse value. The
  monotonic one is shifted onto the wall clock using simultaneous readings of
  `CLOCK_REALTIME` and `CLOCK_MONOTONIC`, and the earlier of the two is
  exported, the same way `systemctl list-timers` does it.
* **Running vs. completed.** A run is in progress when the main process
  has started but not exited (`ExecMainExitTimestamp` is unset or older than
  `ExecMainStartTimestamp`). systemd resets `Result` when a run starts, so
  the `last_run_*` result metrics are only exported for completed runs. A
  service that failed before its main process could start (for example
  `start-limit-hit`) counts as a completed, failed run without duration or
  exit status.
* **Last success.** systemd only remembers the latest run. When that run
  succeeded, its exit time is the last success. The exporter additionally
  remembers successes it has seen, so after a failure
  `seconds_since_last_success` keeps growing from the previous success
  instead of disappearing. In textfile mode pass `--state-file` to keep
  that memory between invocations. Timers that disappear are forgotten.
* Timers that activate something other than a `.service` (a `.target`, for
  instance) only get the timer metrics.

Example output:

```
systemd_timer_info{service="backup.service",timer="backup.timer"} 1
systemd_timer_active{timer="backup.timer"} 1
systemd_timer_persistent{timer="backup.timer"} 1
systemd_timer_last_trigger_timestamp_seconds{timer="backup.timer"} 1.7999964e+09
systemd_timer_next_elapse_timestamp_seconds{timer="backup.timer"} 1.8000828e+09
systemd_timer_service_running{timer="backup.timer"} 0
systemd_timer_last_run_start_timestamp_seconds{timer="backup.timer"} 1.7999964e+09
systemd_timer_last_run_duration_seconds{timer="backup.timer"} 42.5
systemd_timer_last_run_success{timer="backup.timer"} 1
systemd_timer_last_run_result{result="success",timer="backup.timer"} 1
systemd_timer_last_run_exit_status{timer="backup.timer"} 0
systemd_timer_last_success_timestamp_seconds{timer="backup.timer"} 1.7999964425e+09
systemd_timer_seconds_since_last_success{timer="backup.timer"} 3557.5
systemd_timer_up 1
```

## Alerting

[`examples/alerts.yml`](examples/alerts.yml) contains rules for a failed
last run, a timer that has not succeeded within an expected interval
(daily and weekly variants), an overdue timer, an inactive timer, a run that
takes too long, and the exporter itself failing to read systemd. CI checks
the file with `promtool check rules`.

The two most useful ones:

```yaml
- alert: SystemdTimerFailed
  expr: systemd_timer_last_run_success == 0
  for: 5m

- alert: SystemdTimerStale
  expr: systemd_timer_seconds_since_last_success > 26 * 3600
  for: 15m
```

## Limitations

* **Linux only.** It needs systemd and D-Bus. Release binaries are built for
  linux/amd64 and linux/arm64 only, and CI runs on Ubuntu only.
* The result reflects the **latest run of the service**, whether the timer
  or something else (an admin, another unit) started it.
* If a run fails in `ExecStartPre=` before the main process starts, systemd
  keeps the previous run's `ExecMain*` timestamps; the exported duration then
  belongs to the previous run while the result is the new one.
* The "last success" memory starts empty: after an exporter restart (without
  `--state-file`) a timer whose latest run failed has no
  `seconds_since_last_success` until it succeeds again. Alert on
  `last_run_success == 0` for that case.
* systemd older than 230 lacks `ListUnitsByPatterns` and is not supported.

## Development

Tests use a fake implementation of the small `systemd.Source` interface, so
no systemd is needed:

```sh
go test -race ./...
golangci-lint run
```

The integration tests in `internal/systemd/integration_test.go` (build tag
`integration`) run against the real system bus. In CI they run on the
Ubuntu runner after creating two transient timers with
`systemd-run --on-active`; the same job also starts the exporter through the
example unit file and checks its output. See
[CONTRIBUTING.md](CONTRIBUTING.md).

## License

Apache-2.0. See [LICENSE](LICENSE).
