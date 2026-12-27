// Package collector implements a Prometheus collector that reports the state
// of systemd timers and of the service units they activate.
package collector

import (
	"context"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/thanhan92f1/timer-exporter/internal/systemd"
)

const namespace = "systemd_timer"

// Dialer opens a new connection to systemd. The collector dials once per
// scrape so that a restarted D-Bus daemon or manager never leaves it with a
// dead connection.
type Dialer func(ctx context.Context) (systemd.Source, error)

// Options configures a Collector. The zero value of every field is usable.
type Options struct {
	// Include, if set, keeps only timers whose full unit name matches.
	Include *regexp.Regexp
	// Exclude, if set, drops timers whose full unit name matches.
	Exclude *regexp.Regexp
	// Timeout bounds one scrape. Defaults to 10s.
	Timeout time.Duration
	// Clock returns the current time; defaults to systemd.Now.
	Clock func() systemd.DualTime
	// Tracker remembers past successes across scrapes; nil disables that,
	// in which case only a success of the latest run is reported.
	Tracker *SuccessTracker
	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// Collector is a prometheus.Collector for systemd timers.
type Collector struct {
	dial   Dialer
	opts   Options
	lastOK atomic.Bool

	up               *prometheus.Desc
	scrapeDuration   *prometheus.Desc
	timers           *prometheus.Desc
	info             *prometheus.Desc
	active           *prometheus.Desc
	persistent       *prometheus.Desc
	lastTrigger      *prometheus.Desc
	nextElapse       *prometheus.Desc
	running          *prometheus.Desc
	lastRunStart     *prometheus.Desc
	lastRunDuration  *prometheus.Desc
	lastRunSuccess   *prometheus.Desc
	lastRunResult    *prometheus.Desc
	lastRunExit      *prometheus.Desc
	lastSuccess      *prometheus.Desc
	sinceLastSuccess *prometheus.Desc
}

// New returns a Collector that uses dial to reach systemd.
func New(dial Dialer, opts Options) *Collector {
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.Clock == nil {
		opts.Clock = systemd.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	timer := []string{"timer"}
	d := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(prometheus.BuildFQName(namespace, "", name), help, labels, nil)
	}
	return &Collector{
		dial: dial,
		opts: opts,

		up:             d("up", "1 if the last scrape of systemd succeeded completely, 0 otherwise."),
		scrapeDuration: d("scrape_duration_seconds", "Time spent reading timer state from systemd."),
		timers:         d("timers", "Number of timer units exported in this scrape."),

		info:        d("info", "Timer metadata; the service label names the unit the timer activates.", "timer", "service"),
		active:      d("active", "1 if the timer unit is in the active state.", timer...),
		persistent:  d("persistent", "1 if the timer has Persistent=true.", timer...),
		lastTrigger: d("last_trigger_timestamp_seconds", "Unix time the timer last elapsed.", timer...),
		nextElapse:  d("next_elapse_timestamp_seconds", "Unix time the timer elapses next (realtime and monotonic triggers resolved to wall-clock time).", timer...),

		running:          d("service_running", "1 if the timer's service has a main process running right now.", timer...),
		lastRunStart:     d("last_run_start_timestamp_seconds", "Unix time the main process of the most recent service run started.", timer...),
		lastRunDuration:  d("last_run_duration_seconds", "Duration of the most recent completed service run (ExecMainStartTimestamp to ExecMainExitTimestamp).", timer...),
		lastRunSuccess:   d("last_run_success", "1 if the most recent completed service run succeeded, 0 if it failed.", timer...),
		lastRunResult:    d("last_run_result", "Result of the most recent completed service run as reported by systemd; always 1.", "timer", "result"),
		lastRunExit:      d("last_run_exit_status", "Exit status (or signal number) of the main process of the most recent completed service run.", timer...),
		lastSuccess:      d("last_success_timestamp_seconds", "Unix time the service last completed successfully, if known.", timer...),
		sinceLastSuccess: d("seconds_since_last_success", "Seconds since the service last completed successfully, if known.", timer...),
	}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{
		c.up, c.scrapeDuration, c.timers, c.info, c.active, c.persistent,
		c.lastTrigger, c.nextElapse, c.running, c.lastRunStart, c.lastRunDuration,
		c.lastRunSuccess, c.lastRunResult, c.lastRunExit, c.lastSuccess, c.sinceLastSuccess,
	} {
		ch <- d
	}
}

// Collect implements prometheus.Collector.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), c.opts.Timeout)
	defer cancel()

	ok := c.collect(ctx, ch)
	c.lastOK.Store(ok)

	up := 0.0
	if ok {
		up = 1
	}
	ch <- prometheus.MustNewConstMetric(c.up, prometheus.GaugeValue, up)
	ch <- prometheus.MustNewConstMetric(c.scrapeDuration, prometheus.GaugeValue, time.Since(start).Seconds())
}

// LastScrapeOK reports whether the most recent Collect succeeded completely
// (the value exported as systemd_timer_up).
func (c *Collector) LastScrapeOK() bool {
	return c.lastOK.Load()
}

// Match reports whether a timer unit passes the include/exclude filters.
func (c *Collector) Match(name string) bool {
	if c.opts.Include != nil && !c.opts.Include.MatchString(name) {
		return false
	}
	if c.opts.Exclude != nil && c.opts.Exclude.MatchString(name) {
		return false
	}
	return true
}

func (c *Collector) collect(ctx context.Context, ch chan<- prometheus.Metric) bool {
	log := c.opts.Logger
	src, err := c.dial(ctx)
	if err != nil {
		log.Error("cannot connect to systemd", "err", err)
		return false
	}
	defer src.Close()

	units, err := src.ListTimers(ctx)
	if err != nil {
		log.Error("cannot list timers", "err", err)
		return false
	}
	sort.Slice(units, func(i, j int) bool { return units[i].Name < units[j].Name })

	now := c.opts.Clock()
	ok := true
	exported := 0
	seen := make(map[string]bool, len(units))
	for _, u := range units {
		if !c.Match(u.Name) || seen[u.Name] {
			continue
		}
		if u.LoadState != "" && u.LoadState != "loaded" {
			// Masked or missing timers have no schedule and no service;
			// systemd still lists them while something references them.
			log.Debug("skipping timer that is not loaded", "timer", u.Name, "load_state", u.LoadState)
			continue
		}
		seen[u.Name] = true
		t, err := src.Timer(ctx, u.Name)
		if err != nil {
			log.Warn("cannot read timer", "timer", u.Name, "err", err)
			ok = false
			continue
		}
		exported++
		c.emitTimer(ch, u, t, now)

		if !strings.HasSuffix(t.Unit, ".service") {
			// Timers may activate other unit types (e.g. a .target);
			// they have no main process to report on.
			continue
		}
		svc, err := src.Service(ctx, t.Unit)
		if err != nil {
			log.Warn("cannot read service", "timer", u.Name, "service", t.Unit, "err", err)
			ok = false
			continue
		}
		c.emitService(ch, u.Name, svc, now)
	}
	if c.opts.Tracker != nil {
		c.opts.Tracker.Retain(seen)
	}
	ch <- prometheus.MustNewConstMetric(c.timers, prometheus.GaugeValue, float64(exported))
	return ok
}

func (c *Collector) emitTimer(ch chan<- prometheus.Metric, u systemd.Unit, t systemd.Timer, now systemd.DualTime) {
	gauge := func(d *prometheus.Desc, v float64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, u.Name)
	}
	ch <- prometheus.MustNewConstMetric(c.info, prometheus.GaugeValue, 1, u.Name, t.Unit)
	gauge(c.active, boolFloat(u.ActiveState == "active"))
	gauge(c.persistent, boolFloat(t.Persistent))
	if ts, ok := systemd.USecToTime(t.LastTriggerUSec); ok {
		gauge(c.lastTrigger, unixSeconds(ts))
	}
	if ts, ok := systemd.ResolveNextElapse(t.NextElapseUSecRealtime, t.NextElapseUSecMonotonic, now); ok {
		gauge(c.nextElapse, unixSeconds(ts))
	}
}

// RunState summarises what a service's properties say about its latest run.
type RunState struct {
	// Started is set when the main process has been started at least once.
	Started time.Time
	// Exited is set when the main process has exited at least once.
	Exited time.Time
	// Running is true while the main process of the current run is alive.
	Running bool
	// Completed is true when there is a finished run whose result can be
	// reported: the process ran and exited, or the run failed before a
	// process could be started (e.g. start-limit-hit).
	Completed bool
	// Success is the outcome of the completed run.
	Success bool
	// Duration is the run time of the completed run, if both ends are known.
	Duration    time.Duration
	HasDuration bool
}

// Analyze derives a RunState from service properties.
func Analyze(s systemd.Service) RunState {
	var r RunState
	start, started := systemd.USecToTime(s.ExecMainStartTimestamp)
	exit, exited := systemd.USecToTime(s.ExecMainExitTimestamp)
	if started {
		r.Started = start
	}
	if exited {
		r.Exited = exit
	}
	switch {
	case started && (!exited || exit.Before(start)):
		// systemd resets Result to "success" when a new run starts, so
		// the result of a running service says nothing yet.
		r.Running = true
	case started && exited:
		r.Completed = true
		r.Duration = exit.Sub(start)
		r.HasDuration = true
	case s.Result != "" && s.Result != "success":
		// Failed before the main process ever ran.
		r.Completed = true
	}
	r.Success = r.Completed && s.Result == "success"
	return r
}

func (c *Collector) emitService(ch chan<- prometheus.Metric, timer string, s systemd.Service, now systemd.DualTime) {
	gauge := func(d *prometheus.Desc, v float64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, timer)
	}
	r := Analyze(s)
	gauge(c.running, boolFloat(r.Running))
	if !r.Started.IsZero() {
		gauge(c.lastRunStart, unixSeconds(r.Started))
	}

	var success time.Time
	if r.Completed {
		gauge(c.lastRunSuccess, boolFloat(r.Success))
		ch <- prometheus.MustNewConstMetric(c.lastRunResult, prometheus.GaugeValue, 1, timer, s.Result)
		if !r.Started.IsZero() {
			gauge(c.lastRunExit, float64(s.ExecMainStatus))
		}
		if r.HasDuration {
			gauge(c.lastRunDuration, r.Duration.Seconds())
		}
		if r.Success {
			success = r.Exited
		}
	}

	known := !success.IsZero()
	if c.opts.Tracker != nil {
		success, known = c.opts.Tracker.Observe(timer, success)
	}
	if known {
		gauge(c.lastSuccess, unixSeconds(success))
		since := now.Time().Sub(success).Seconds()
		if since < 0 {
			since = 0
		}
		gauge(c.sinceLastSuccess, since)
	}
}

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func unixSeconds(t time.Time) float64 {
	return float64(t.UnixMicro()) / 1e6
}
