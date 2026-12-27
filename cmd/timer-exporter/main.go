// Command timer-exporter exposes the state of systemd timers, and of the
// service units they activate, as Prometheus metrics.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/thanhan92f1/timer-exporter/internal/collector"
	"github.com/thanhan92f1/timer-exporter/internal/systemd"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type config struct {
	listen      string
	metricsPath string
	include     string
	exclude     string
	systemBus   bool
	userBus     bool
	textfile    string
	stateFile   string
	timeout     time.Duration
	logLevel    string
	showVersion bool
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	var cfg config
	fs := flag.NewFlagSet("timer-exporter", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.listen, "web.listen-address", ":9733", "address to serve metrics on")
	fs.StringVar(&cfg.metricsPath, "web.telemetry-path", "/metrics", "path under which to expose metrics")
	fs.StringVar(&cfg.include, "timers.include", "", "only export timers whose full unit name matches this regular expression (anchored)")
	fs.StringVar(&cfg.exclude, "timers.exclude", "", "do not export timers whose full unit name matches this regular expression (anchored)")
	fs.BoolVar(&cfg.systemBus, "system", false, "read the system manager (default)")
	fs.BoolVar(&cfg.userBus, "user", false, "read the calling user's service manager instead of the system manager")
	fs.StringVar(&cfg.textfile, "textfile", "", "write metrics once to this .prom file (for node_exporter's textfile collector) and exit")
	fs.StringVar(&cfg.stateFile, "state-file", "", "JSON file remembering the last success of each timer between runs (mainly for --textfile)")
	fs.DurationVar(&cfg.timeout, "timeout", 10*time.Second, "maximum time one collection may take")
	fs.StringVar(&cfg.logLevel, "log.level", "info", "log level: debug, info, warn or error")
	fs.BoolVar(&cfg.showVersion, "version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: timer-exporter [flags]\n\nPrometheus exporter for systemd timers.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if cfg.systemBus && cfg.userBus {
		return cfg, errors.New("--system and --user are mutually exclusive")
	}
	if cfg.timeout <= 0 {
		return cfg, errors.New("--timeout must be positive")
	}
	return cfg, nil
}

// compileAnchored compiles expr so that it must match the whole unit name.
// An empty expression yields nil (no filter).
func compileAnchored(expr string) (*regexp.Regexp, error) {
	if expr == "" {
		return nil, nil
	}
	re, err := regexp.Compile("^(?:" + expr + ")$")
	if err != nil {
		return nil, fmt.Errorf("invalid regular expression %q: %w", expr, err)
	}
	return re, nil
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	err := l.UnmarshalText([]byte(s))
	return l, err
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "timer-exporter:", err)
		return 2
	}
	if cfg.showVersion {
		fmt.Fprintln(stdout, "timer-exporter", version)
		return 0
	}
	level, err := parseLevel(cfg.logLevel)
	if err != nil {
		fmt.Fprintln(stderr, "timer-exporter: invalid --log.level:", err)
		return 2
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))

	c, tracker, err := buildCollector(cfg, logger, func(ctx context.Context, bus systemd.Bus) (systemd.Source, error) {
		return systemd.Dial(ctx, bus)
	})
	if err != nil {
		fmt.Fprintln(stderr, "timer-exporter:", err)
		return 2
	}

	if cfg.textfile != "" {
		if err := writeTextfile(cfg, c, tracker); err != nil {
			logger.Error("textfile mode failed", "err", err)
			return 1
		}
		return 0
	}
	if err := serve(cfg, c, logger); err != nil {
		logger.Error("server failed", "err", err)
		return 1
	}
	return 0
}

type busDialer func(ctx context.Context, bus systemd.Bus) (systemd.Source, error)

func buildCollector(cfg config, logger *slog.Logger, dial busDialer) (*collector.Collector, *collector.SuccessTracker, error) {
	include, err := compileAnchored(cfg.include)
	if err != nil {
		return nil, nil, fmt.Errorf("--timers.include: %w", err)
	}
	exclude, err := compileAnchored(cfg.exclude)
	if err != nil {
		return nil, nil, fmt.Errorf("--timers.exclude: %w", err)
	}
	bus := systemd.SystemBus
	if cfg.userBus {
		bus = systemd.UserBus
	}
	tracker := collector.NewSuccessTracker()
	if cfg.stateFile != "" {
		if err := tracker.Load(cfg.stateFile); err != nil {
			return nil, nil, err
		}
	}
	c := collector.New(func(ctx context.Context) (systemd.Source, error) {
		return dial(ctx, bus)
	}, collector.Options{
		Include: include,
		Exclude: exclude,
		Timeout: cfg.timeout,
		Tracker: tracker,
		Logger:  logger,
	})
	return c, tracker, nil
}

// writeTextfile gathers once and writes the result atomically, so that
// node_exporter never reads a half-written file. A failed collection still
// writes the file (with systemd_timer_up 0) so the failure is visible, but
// the process exits non-zero.
func writeTextfile(cfg config, c *collector.Collector, tracker *collector.SuccessTracker) error {
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	if err := prometheus.WriteToTextfile(cfg.textfile, reg); err != nil {
		return fmt.Errorf("write %s: %w", cfg.textfile, err)
	}
	if cfg.stateFile != "" {
		if err := tracker.Save(cfg.stateFile); err != nil {
			return fmt.Errorf("save state: %w", err)
		}
	}
	if !c.LastScrapeOK() {
		return fmt.Errorf("collection from systemd was incomplete; wrote %s with %s_up 0", cfg.textfile, "systemd_timer")
	}
	return nil
}

func newHandler(cfg config, c *collector.Collector, logger *slog.Logger) http.Handler {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		c,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	mux := http.NewServeMux()
	mux.Handle(cfg.metricsPath, promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		ErrorLog:      slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ErrorHandling: promhttp.ContinueOnError,
		Timeout:       cfg.timeout + 5*time.Second,
	}))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<html><head><title>timer-exporter</title></head><body>"+
			"<h1>timer-exporter %s</h1><p><a href=%q>Metrics</a></p></body></html>\n",
			version, cfg.metricsPath)
	})
	return mux
}

func serve(cfg config, c *collector.Collector, logger *slog.Logger) error {
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           newHandler(cfg, c, logger),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		logger.Info("listening", "address", cfg.listen, "path", cfg.metricsPath, "version", version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
