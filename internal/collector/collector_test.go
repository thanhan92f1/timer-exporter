package collector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/thanhan92f1/timer-exporter/internal/systemd"
)

// Fixed clock: realtime 1800000000 s, 100000 s of uptime.
const (
	nowSec   = 1_800_000_000
	nowUSec  = uint64(nowSec) * 1_000_000
	monoUSec = uint64(100_000) * 1_000_000
)

func sec(s float64) uint64 { return uint64(s * 1e6) }

func fixedClock() systemd.DualTime {
	return systemd.DualTime{Realtime: nowUSec, Monotonic: monoUSec}
}

type fakeSource struct {
	units      []systemd.Unit
	timers     map[string]systemd.Timer
	services   map[string]systemd.Service
	listErr    error
	timerErr   map[string]error
	serviceErr map[string]error
	closed     int
}

func (f *fakeSource) ListTimers(context.Context) ([]systemd.Unit, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]systemd.Unit(nil), f.units...), nil
}

func (f *fakeSource) Timer(_ context.Context, name string) (systemd.Timer, error) {
	if err := f.timerErr[name]; err != nil {
		return systemd.Timer{}, err
	}
	t, ok := f.timers[name]
	if !ok {
		return systemd.Timer{}, fmt.Errorf("no such timer %s", name)
	}
	t.Name = name
	return t, nil
}

func (f *fakeSource) Service(_ context.Context, name string) (systemd.Service, error) {
	if err := f.serviceErr[name]; err != nil {
		return systemd.Service{}, err
	}
	s, ok := f.services[name]
	if !ok {
		// systemd answers for unknown units too, with defaults.
		return systemd.Service{Name: name, LoadState: "not-found", ActiveState: "inactive", Result: "success"}, nil
	}
	s.Name = name
	return s, nil
}

func (f *fakeSource) Close() error {
	f.closed++
	return nil
}

func newFixture() *fakeSource {
	return &fakeSource{
		units: []systemd.Unit{
			{Name: "never.timer", ActiveState: "active"},
			{Name: "backup.timer", ActiveState: "active"},
			{Name: "fail.timer", ActiveState: "active"},
			{Name: "running.timer", ActiveState: "active"},
			{Name: "target.timer", ActiveState: "inactive"},
			{Name: "startlimit.timer", ActiveState: "active"},
			{Name: "apt-daily.timer", ActiveState: "active"},
			{Name: "removed.timer", LoadState: "not-found", ActiveState: "inactive"},
			{Name: "masked.timer", LoadState: "masked", ActiveState: "inactive"},
		},
		timers: map[string]systemd.Timer{
			"backup.timer": {
				Unit:                    "backup.service",
				Persistent:              true,
				LastTriggerUSec:         nowUSec - sec(3600),
				NextElapseUSecRealtime:  nowUSec + sec(82800),
				NextElapseUSecMonotonic: math.MaxUint64,
			},
			"fail.timer": {
				Unit:                    "fail.service",
				LastTriggerUSec:         nowUSec - sec(600),
				NextElapseUSecMonotonic: monoUSec + sec(300),
			},
			"running.timer": {
				Unit:            "running.service",
				LastTriggerUSec: nowUSec - sec(10),
			},
			"never.timer": {
				Unit:                    "never.service",
				NextElapseUSecRealtime:  nowUSec + sec(100),
				NextElapseUSecMonotonic: monoUSec + sec(50),
			},
			"target.timer":     {Unit: "maintenance.target"},
			"startlimit.timer": {Unit: "startlimit.service"},
			"apt-daily.timer":  {Unit: "apt-daily.service"},
		},
		services: map[string]systemd.Service{
			"backup.service": {
				ActiveState:            "inactive",
				Result:                 "success",
				ExecMainCode:           1,
				ExecMainStartTimestamp: nowUSec - sec(3600),
				ExecMainExitTimestamp:  nowUSec - sec(3600) + sec(42.5),
			},
			"fail.service": {
				ActiveState:            "failed",
				Result:                 "exit-code",
				ExecMainStatus:         3,
				ExecMainCode:           1,
				ExecMainStartTimestamp: nowUSec - sec(600),
				ExecMainExitTimestamp:  nowUSec - sec(590),
			},
			"running.service": {
				ActiveState:            "activating",
				Result:                 "success",
				ExecMainStartTimestamp: nowUSec - sec(10),
				ExecMainExitTimestamp:  nowUSec - sec(1000),
			},
			"never.service":      {ActiveState: "inactive", Result: "success"},
			"startlimit.service": {ActiveState: "failed", Result: "start-limit-hit"},
		},
	}
}

func dialerFor(src systemd.Source) Dialer {
	return func(context.Context) (systemd.Source, error) { return src, nil }
}

func quietOpts() Options {
	return Options{
		Clock:   fixedClock,
		Exclude: regexp.MustCompile(`^(?:apt-.*)$`),
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

// scrape gathers c through a pedantic registry (which also checks that
// every metric matches a described Desc) and flattens the result into
// `name{label="value",...}` keys.
func scrape(t *testing.T, c prometheus.Collector) map[string]float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	if err := reg.Register(c); err != nil {
		t.Fatalf("register: %v", err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]float64)
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			var parts []string
			for _, lp := range m.GetLabel() {
				parts = append(parts, fmt.Sprintf("%s=%q", lp.GetName(), lp.GetValue()))
			}
			sort.Strings(parts)
			key := mf.GetName()
			if len(parts) > 0 {
				key += "{" + strings.Join(parts, ",") + "}"
			}
			out[key] = m.GetGauge().GetValue()
		}
	}
	return out
}

type kv struct {
	key   string
	value float64
}

func expect(t *testing.T, got map[string]float64, want []kv) {
	t.Helper()
	for _, w := range want {
		k, v := w.key, w.value
		g, ok := got[k]
		if !ok {
			t.Errorf("missing metric %s", k)
			continue
		}
		if math.Abs(g-v) > 1e-6 {
			t.Errorf("%s = %v, want %v", k, g, v)
		}
	}
}

func expectAbsent(t *testing.T, got map[string]float64, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, ok := got[k]; ok {
			t.Errorf("metric %s should not be exported, got %v", k, got[k])
		}
	}
}

func TestCollectorMetrics(t *testing.T) {
	src := newFixture()
	c := New(dialerFor(src), quietOpts())
	got := scrape(t, c)

	expect(t, got, []kv{
		{`systemd_timer_up`, 1},
		{`systemd_timer_timers`, 6},

		{`systemd_timer_info{service="backup.service",timer="backup.timer"}`, 1},
		{`systemd_timer_active{timer="backup.timer"}`, 1},
		{`systemd_timer_persistent{timer="backup.timer"}`, 1},
		{`systemd_timer_last_trigger_timestamp_seconds{timer="backup.timer"}`, nowSec - 3600},
		{`systemd_timer_next_elapse_timestamp_seconds{timer="backup.timer"}`, nowSec + 82800},
		{`systemd_timer_service_running{timer="backup.timer"}`, 0},
		{`systemd_timer_last_run_start_timestamp_seconds{timer="backup.timer"}`, nowSec - 3600},
		{`systemd_timer_last_run_duration_seconds{timer="backup.timer"}`, 42.5},
		{`systemd_timer_last_run_success{timer="backup.timer"}`, 1},
		{`systemd_timer_last_run_result{result="success",timer="backup.timer"}`, 1},
		{`systemd_timer_last_run_exit_status{timer="backup.timer"}`, 0},
		{`systemd_timer_last_success_timestamp_seconds{timer="backup.timer"}`, nowSec - 3600 + 42.5},
		{`systemd_timer_seconds_since_last_success{timer="backup.timer"}`, 3600 - 42.5},
		{`systemd_timer_persistent{timer="fail.timer"}`, 0},
		{`systemd_timer_next_elapse_timestamp_seconds{timer="fail.timer"}`, nowSec + 300},
		{`systemd_timer_last_run_success{timer="fail.timer"}`, 0},
		{`systemd_timer_last_run_result{result="exit-code",timer="fail.timer"}`, 1},
		{`systemd_timer_last_run_exit_status{timer="fail.timer"}`, 3},
		{`systemd_timer_last_run_duration_seconds{timer="fail.timer"}`, 10},
		{`systemd_timer_service_running{timer="running.timer"}`, 1},
		{`systemd_timer_last_run_start_timestamp_seconds{timer="running.timer"}`, nowSec - 10},
		{`systemd_timer_next_elapse_timestamp_seconds{timer="never.timer"}`, nowSec + 50},
		{`systemd_timer_service_running{timer="never.timer"}`, 0},
		{`systemd_timer_info{service="maintenance.target",timer="target.timer"}`, 1},
		{`systemd_timer_active{timer="target.timer"}`, 0},
		{`systemd_timer_last_run_success{timer="startlimit.timer"}`, 0},
		{`systemd_timer_last_run_result{result="start-limit-hit",timer="startlimit.timer"}`, 1},
	})

	expectAbsent(t, got,
		// fail.timer never succeeded as far as we know.
		`systemd_timer_last_success_timestamp_seconds{timer="fail.timer"}`,
		`systemd_timer_seconds_since_last_success{timer="fail.timer"}`,
		// A running service has no completed run to report.
		`systemd_timer_last_run_success{timer="running.timer"}`,
		`systemd_timer_last_run_duration_seconds{timer="running.timer"}`,
		`systemd_timer_last_run_result{result="success",timer="running.timer"}`,
		// Never triggered, never ran.
		`systemd_timer_last_trigger_timestamp_seconds{timer="never.timer"}`,
		`systemd_timer_last_run_success{timer="never.timer"}`,
		`systemd_timer_last_run_start_timestamp_seconds{timer="never.timer"}`,
		// Not a service: no service metrics at all.
		`systemd_timer_service_running{timer="target.timer"}`,
		`systemd_timer_next_elapse_timestamp_seconds{timer="target.timer"}`,
		// Failed before exec: no exit status, no duration.
		`systemd_timer_last_run_exit_status{timer="startlimit.timer"}`,
		`systemd_timer_last_run_duration_seconds{timer="startlimit.timer"}`,
		// Not loaded.
		`systemd_timer_info{service="",timer="removed.timer"}`,
		`systemd_timer_active{timer="masked.timer"}`,
		// Excluded by regex.
		`systemd_timer_info{service="apt-daily.service",timer="apt-daily.timer"}`,
		`systemd_timer_active{timer="apt-daily.timer"}`,
	)
	if src.closed != 1 {
		t.Errorf("source closed %d times, want 1", src.closed)
	}
	if !c.LastScrapeOK() {
		t.Error("LastScrapeOK() = false after a clean scrape")
	}
}

func TestCollectorDialError(t *testing.T) {
	opts := quietOpts()
	c := New(func(context.Context) (systemd.Source, error) {
		return nil, errors.New("no bus")
	}, opts)
	got := scrape(t, c)
	expect(t, got, []kv{{`systemd_timer_up`, 0}})
	if _, ok := got[`systemd_timer_scrape_duration_seconds`]; !ok {
		t.Error("scrape duration missing")
	}
	if len(got) != 2 {
		t.Errorf("expected only up and scrape duration, got %v", got)
	}
	if c.LastScrapeOK() {
		t.Error("LastScrapeOK() = true after a failed dial")
	}
}

func TestCollectorListError(t *testing.T) {
	src := newFixture()
	src.listErr = errors.New("access denied")
	got := scrape(t, New(dialerFor(src), quietOpts()))
	expect(t, got, []kv{{`systemd_timer_up`, 0}})
	expectAbsent(t, got, `systemd_timer_timers`)
	if src.closed != 1 {
		t.Errorf("source closed %d times, want 1", src.closed)
	}
}

func TestCollectorPartialFailure(t *testing.T) {
	src := newFixture()
	src.timerErr = map[string]error{"fail.timer": errors.New("timeout")}
	src.serviceErr = map[string]error{"backup.service": errors.New("timeout")}
	got := scrape(t, New(dialerFor(src), quietOpts()))
	expect(t, got, []kv{
		{`systemd_timer_up`, 0},
		{`systemd_timer_timers`, 5},
		// The timer half of backup.timer is still reported.
		{`systemd_timer_info{service="backup.service",timer="backup.timer"}`, 1},
		{`systemd_timer_service_running{timer="running.timer"}`, 1},
	})
	expectAbsent(t, got,
		`systemd_timer_active{timer="fail.timer"}`,
		`systemd_timer_service_running{timer="backup.timer"}`,
	)
}

func TestCollectorInclude(t *testing.T) {
	src := newFixture()
	opts := quietOpts()
	opts.Include = regexp.MustCompile(`^(?:backup\.timer|apt-daily\.timer)$`)
	got := scrape(t, New(dialerFor(src), opts))
	// apt-daily matches include but exclude wins.
	expect(t, got, []kv{{`systemd_timer_timers`, 1}, {`systemd_timer_up`, 1}})
	expectAbsent(t, got, `systemd_timer_active{timer="fail.timer"}`, `systemd_timer_active{timer="apt-daily.timer"}`)
}

func TestCollectorDuplicateUnits(t *testing.T) {
	src := newFixture()
	src.units = append(src.units, systemd.Unit{Name: "backup.timer", ActiveState: "active"})
	got := scrape(t, New(dialerFor(src), quietOpts())) // a duplicate would fail Gather
	expect(t, got, []kv{{`systemd_timer_timers`, 6}})
}

func TestTrackerKeepsSuccessAfterFailure(t *testing.T) {
	src := newFixture()
	opts := quietOpts()
	opts.Tracker = NewSuccessTracker()
	c := New(dialerFor(src), opts)
	scrape(t, c)

	// The next run fails; the previous success must still be reported.
	svc := src.services["backup.service"]
	svc.Result = "exit-code"
	svc.ExecMainStatus = 1
	svc.ExecMainStartTimestamp = nowUSec - sec(60)
	svc.ExecMainExitTimestamp = nowUSec - sec(50)
	src.services["backup.service"] = svc

	got := scrape(t, c)
	expect(t, got, []kv{
		{`systemd_timer_last_run_success{timer="backup.timer"}`, 0},
		{`systemd_timer_last_success_timestamp_seconds{timer="backup.timer"}`, nowSec - 3600 + 42.5},
		{`systemd_timer_seconds_since_last_success{timer="backup.timer"}`, 3600 - 42.5},
	})

	// While a new run is in progress the old success is still known.
	svc.Result = "success"
	svc.ExecMainStartTimestamp = nowUSec - sec(5)
	src.services["backup.service"] = svc
	got = scrape(t, c)
	expect(t, got, []kv{
		{`systemd_timer_service_running{timer="backup.timer"}`, 1},
		{`systemd_timer_seconds_since_last_success{timer="backup.timer"}`, 3600 - 42.5},
	})

	// Removed timers are forgotten.
	src.units = src.units[:1]
	scrape(t, c)
	if _, ok := opts.Tracker.Observe("backup.timer", time.Time{}); ok {
		t.Error("tracker still remembers a timer that disappeared")
	}
}

func TestCollectorLint(t *testing.T) {
	problems, err := testutil.CollectAndLint(New(dialerFor(newFixture()), quietOpts()))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

func TestMatchWithoutFilters(t *testing.T) {
	c := New(dialerFor(newFixture()), Options{})
	if !c.Match("anything.timer") {
		t.Error("no filters should match everything")
	}
}

func TestAnalyze(t *testing.T) {
	base := nowUSec
	tests := []struct {
		name      string
		svc       systemd.Service
		running   bool
		completed bool
		success   bool
		duration  time.Duration
	}{
		{"never ran", systemd.Service{Result: "success"}, false, false, false, 0},
		{"empty result", systemd.Service{}, false, false, false, 0},
		{"succeeded", systemd.Service{Result: "success", ExecMainStartTimestamp: base, ExecMainExitTimestamp: base + sec(2)}, false, true, true, 2 * time.Second},
		{"failed", systemd.Service{Result: "signal", ExecMainStartTimestamp: base, ExecMainExitTimestamp: base + sec(1)}, false, true, false, time.Second},
		{"first run in progress", systemd.Service{Result: "success", ExecMainStartTimestamp: base}, true, false, false, 0},
		{"rerun in progress", systemd.Service{Result: "success", ExecMainStartTimestamp: base, ExecMainExitTimestamp: base - sec(100)}, true, false, false, 0},
		{"failed before exec", systemd.Service{Result: "resources"}, false, true, false, 0},
		{"infinity timestamps", systemd.Service{Result: "success", ExecMainStartTimestamp: math.MaxUint64, ExecMainExitTimestamp: math.MaxUint64}, false, false, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Analyze(tt.svc)
			if r.Running != tt.running || r.Completed != tt.completed || r.Success != tt.success {
				t.Errorf("Analyze = %+v, want running=%v completed=%v success=%v", r, tt.running, tt.completed, tt.success)
			}
			if r.Duration != tt.duration {
				t.Errorf("duration = %v, want %v", r.Duration, tt.duration)
			}
		})
	}
}
