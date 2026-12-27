// Package systemd describes the small part of the systemd D-Bus API that
// timer-exporter needs, and provides an implementation backed by
// github.com/coreos/go-systemd/v22/dbus.
//
// The Source interface exists so that the collector can be tested against a
// fake without a running systemd.
package systemd

import (
	"context"
	"math"
	"time"
)

// Unit is a loaded timer unit as returned by ListTimers.
type Unit struct {
	Name string
	// LoadState is "loaded" for a usable unit; "not-found" and "masked"
	// units can show up in the list too, for example when another unit
	// still references a removed timer.
	LoadState   string
	ActiveState string
}

// Timer holds the properties of the org.freedesktop.systemd1.Timer interface
// that the exporter uses. Timestamps are in microseconds as systemd reports
// them; zero or math.MaxUint64 mean "not set".
type Timer struct {
	Name string
	// Unit is the unit activated by the timer, normally a .service.
	Unit       string
	Persistent bool
	// Result is the timer's own result (not the service's).
	Result string
	// LastTriggerUSec is CLOCK_REALTIME in microseconds.
	LastTriggerUSec uint64
	// NextElapseUSecRealtime is CLOCK_REALTIME in microseconds.
	NextElapseUSecRealtime uint64
	// NextElapseUSecMonotonic is CLOCK_MONOTONIC in microseconds.
	NextElapseUSecMonotonic uint64
}

// Service holds the properties of a service unit that describe its most
// recent run.
type Service struct {
	Name        string
	LoadState   string
	ActiveState string
	// Result is "success", "exit-code", "signal", "timeout", ...
	Result string
	// ExecMainStatus is the exit status (or signal number) of the main process.
	ExecMainStatus int32
	// ExecMainCode is the siginfo code (CLD_EXITED=1, CLD_KILLED=2, ...).
	ExecMainCode int32
	// ExecMainStartTimestamp and ExecMainExitTimestamp are CLOCK_REALTIME
	// in microseconds.
	ExecMainStartTimestamp uint64
	ExecMainExitTimestamp  uint64
}

// Source is the interface the collector uses to read timer and service
// state. Implementations must be safe for use by one goroutine at a time.
type Source interface {
	// ListTimers returns all timer units currently loaded by the manager.
	ListTimers(ctx context.Context) ([]Unit, error)
	// Timer returns the Timer properties of the named unit.
	Timer(ctx context.Context, name string) (Timer, error)
	// Service returns the Service properties of the named unit.
	Service(ctx context.Context, name string) (Service, error)
	// Close releases the underlying connection.
	Close() error
}

// DualTime is a pair of readings of CLOCK_REALTIME and CLOCK_MONOTONIC in
// microseconds, taken at (nearly) the same instant. Monotonic is zero when
// the platform does not provide it.
type DualTime struct {
	Realtime  uint64
	Monotonic uint64
}

// Time returns the realtime part as a time.Time.
func (d DualTime) Time() time.Time {
	return time.UnixMicro(int64(d.Realtime))
}

// IsSet reports whether a systemd microsecond timestamp carries a value.
// systemd uses both 0 and UINT64_MAX (USEC_INFINITY) for "unset".
func IsSet(usec uint64) bool {
	return usec != 0 && usec != math.MaxUint64
}

// USecToTime converts a systemd realtime microsecond timestamp to a
// time.Time. ok is false when the timestamp is unset.
func USecToTime(usec uint64) (t time.Time, ok bool) {
	if !IsSet(usec) || usec > math.MaxInt64 {
		return time.Time{}, false
	}
	return time.UnixMicro(int64(usec)), true
}

// ResolveNextElapse combines the realtime and monotonic next-elapse values
// of a timer into a single wall-clock time, the same way `systemctl
// list-timers` does: the monotonic value is shifted onto the realtime clock
// using a simultaneous reading of both clocks, and the earlier of the two
// candidates wins. ok is false when the timer is not scheduled.
func ResolveNextElapse(realtime, monotonic uint64, now DualTime) (t time.Time, ok bool) {
	monoSet := IsSet(monotonic) && now.Monotonic != 0
	rtSet := IsSet(realtime)

	var next uint64
	switch {
	case monoSet:
		var converted uint64
		if monotonic >= now.Monotonic {
			converted = now.Realtime + (monotonic - now.Monotonic)
		} else {
			behind := now.Monotonic - monotonic
			if behind < now.Realtime {
				converted = now.Realtime - behind
			}
		}
		next = converted
		if rtSet && realtime < next {
			next = realtime
		}
	case rtSet:
		next = realtime
	default:
		return time.Time{}, false
	}
	return USecToTime(next)
}
