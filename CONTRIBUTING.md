# Contributing

Thanks for helping. The most useful bug reports include the exporter
version, `systemctl --version`, the timer and service unit files involved,
and the output of:

```sh
systemctl show -p Unit,Persistent,LastTriggerUSec,NextElapseUSecRealtime,NextElapseUSecMonotonic <name>.timer
systemctl show -p Result,ExecMainStatus,ExecMainStartTimestamp,ExecMainExitTimestamp,ActiveState <name>.service
```

## Development

```sh
go vet -tags integration ./...
go test -race ./...
golangci-lint run
```

The collector only depends on the `systemd.Source` interface in
`internal/systemd/source.go`. Unit tests use a fake implementation, so no
systemd, D-Bus or root is needed. When you add a metric or change how a
value is derived, add a case to the fixture in
`internal/collector/collector_test.go`.

The integration tests (`-tags integration`) read the real system bus. They
expect the two transient timers that CI creates; to run them locally on a
disposable machine:

```sh
sudo systemd-run --unit=te-ci-ok --on-active=1s --timer-property=RemainAfterElapse=yes \
  -p RemainAfterExit=yes /bin/sh -c 'sleep 1'
sudo systemd-run --unit=te-ci-fail --on-active=1s --timer-property=RemainAfterElapse=yes \
  /bin/sh -c 'exit 3'
sleep 5
TIMER_EXPORTER_OK_TIMER=te-ci-ok.timer TIMER_EXPORTER_FAIL_TIMER=te-ci-fail.timer \
  go test -tags integration -run Integration -v ./internal/systemd/
```

## Guidelines

* Keep label cardinality low: per-timer metrics are labelled by `timer`
  only, except the two info-style metrics.
* Metric and label names follow the Prometheus naming conventions;
  `TestCollectorLint` runs promlint over the output.
* Use documentation names only in examples (`example.com`,
  `192.0.2.0/24`, `2001:db8::/32`).

## Pull requests

CI must be green: vet, tests with the race detector on amd64 and arm64,
the real-systemd integration job, golangci-lint, `go mod tidy`, promtool
on the example rules, and gitleaks. Add an entry to `CHANGELOG.md` under
"Unreleased".
