# Security policy

## Supported versions

Only the latest release receives fixes.

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[private vulnerability reporting](https://github.com/thanhan92f1/timer-exporter/security/advisories/new)
("Security" tab, "Report a vulnerability"). Do not open a public issue.

You should get a first response within a week.

## Scope

timer-exporter only reads unit properties over D-Bus and never starts,
stops or modifies units. It needs no privileges and the example unit runs
it as an unprivileged system user in a strict sandbox. Its HTTP endpoint has no
authentication: the metrics reveal the names of timers and services and
their schedules. Bind it to a trusted interface or put it behind a
firewall or reverse proxy if that is sensitive in your environment.
