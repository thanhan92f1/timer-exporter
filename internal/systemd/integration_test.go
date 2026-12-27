//go:build integration

package systemd

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// These tests talk to the real systemd of the machine they run on. CI
// creates two transient timers first (see .github/workflows/ci.yml) and
// passes their names in the environment:
//
//	TIMER_EXPORTER_OK_TIMER    a timer whose service exited 0
//	TIMER_EXPORTER_FAIL_TIMER  a timer whose service exited 3
//
// Without those variables only the generic checks run.

func dialSystem(t *testing.T) (*DBusSource, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	src, err := Dial(ctx, SystemBus)
	if err != nil {
		t.Fatalf("dial system bus: %v", err)
	}
	t.Cleanup(func() { _ = src.Close() })
	return src, ctx
}

func TestIntegrationListAndRead(t *testing.T) {
	src, ctx := dialSystem(t)
	units, err := src.ListTimers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) == 0 {
		t.Fatal("no timer units loaded; every systemd host has at least a few")
	}
	for _, u := range units {
		if !strings.HasSuffix(u.Name, ".timer") {
			t.Errorf("ListTimers returned non-timer unit %q", u.Name)
		}
		if u.LoadState != "loaded" {
			// e.g. fwupd-refresh.timer on GitHub's runners: listed, but
			// not-found/masked, so it has no Unit= and no schedule.
			t.Logf("%s: load state %q, skipped", u.Name, u.LoadState)
			continue
		}
		tm, err := src.Timer(ctx, u.Name)
		if err != nil {
			t.Errorf("Timer(%s): %v", u.Name, err)
			continue
		}
		t.Logf("%s active=%s unit=%s persistent=%v last=%d next_rt=%d next_mono=%d",
			u.Name, u.ActiveState, tm.Unit, tm.Persistent, tm.LastTriggerUSec,
			tm.NextElapseUSecRealtime, tm.NextElapseUSecMonotonic)
		if tm.Unit == "" {
			t.Errorf("%s: empty Unit property", u.Name)
		}
		if next, ok := ResolveNextElapse(tm.NextElapseUSecRealtime, tm.NextElapseUSecMonotonic, Now()); ok {
			// A scheduled timer should elapse within a few years either way.
			if d := time.Until(next); d < -24*time.Hour || d > 5*365*24*time.Hour {
				t.Errorf("%s: implausible next elapse %v", u.Name, next)
			}
		}
		if strings.HasSuffix(tm.Unit, ".service") {
			svc, err := src.Service(ctx, tm.Unit)
			if err != nil {
				t.Errorf("Service(%s): %v", tm.Unit, err)
				continue
			}
			if svc.LoadState == "" || svc.ActiveState == "" {
				t.Errorf("%s: missing unit state: %+v", tm.Unit, svc)
			}
		}
	}
}

func readPair(t *testing.T, timer string) (Timer, Service) {
	t.Helper()
	src, ctx := dialSystem(t)
	units, err := src.ListTimers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, u := range units {
		listed = listed || (u.Name == timer && u.LoadState == "loaded")
	}
	if !listed {
		t.Fatalf("%s is not listed as a loaded timer", timer)
	}
	tm, err := src.Timer(ctx, timer)
	if err != nil {
		t.Fatal(err)
	}
	wantSvc := strings.TrimSuffix(timer, ".timer") + ".service"
	if tm.Unit != wantSvc {
		t.Fatalf("%s activates %q, want %q", timer, tm.Unit, wantSvc)
	}
	if !IsSet(tm.LastTriggerUSec) {
		t.Errorf("%s: LastTriggerUSec not set", timer)
	}
	svc, err := src.Service(ctx, tm.Unit)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %+v", tm.Unit, svc)
	if !IsSet(svc.ExecMainStartTimestamp) || !IsSet(svc.ExecMainExitTimestamp) {
		t.Fatalf("%s: run timestamps not set: %+v", tm.Unit, svc)
	}
	if svc.ExecMainExitTimestamp < svc.ExecMainStartTimestamp {
		t.Errorf("%s: exit before start", tm.Unit)
	}
	return tm, svc
}

func TestIntegrationSuccessfulTimer(t *testing.T) {
	name := os.Getenv("TIMER_EXPORTER_OK_TIMER")
	if name == "" {
		t.Skip("TIMER_EXPORTER_OK_TIMER not set")
	}
	_, svc := readPair(t, name)
	if svc.Result != "success" || svc.ExecMainStatus != 0 {
		t.Errorf("result %q status %d, want success/0", svc.Result, svc.ExecMainStatus)
	}
}

func TestIntegrationFailedTimer(t *testing.T) {
	name := os.Getenv("TIMER_EXPORTER_FAIL_TIMER")
	if name == "" {
		t.Skip("TIMER_EXPORTER_FAIL_TIMER not set")
	}
	tm, svc := readPair(t, name)
	// CI gives this timer OnUnitInactiveSec=1h, a monotonic trigger, so
	// this checks the monotonic-to-wall-clock conversion against reality.
	next, ok := ResolveNextElapse(tm.NextElapseUSecRealtime, tm.NextElapseUSecMonotonic, Now())
	if !ok {
		t.Fatalf("%s: no next elapse (realtime=%d monotonic=%d)", name, tm.NextElapseUSecRealtime, tm.NextElapseUSecMonotonic)
	}
	if d := time.Until(next); d < 50*time.Minute || d > 61*time.Minute {
		t.Errorf("%s: next elapse in %v, want about 1h", name, d)
	}
	if svc.Result != "exit-code" || svc.ExecMainStatus != 3 {
		t.Errorf("result %q status %d, want exit-code/3", svc.Result, svc.ExecMainStatus)
	}
	if svc.ActiveState != "failed" {
		t.Errorf("active state %q, want failed", svc.ActiveState)
	}
}
