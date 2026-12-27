package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thanhan92f1/timer-exporter/internal/systemd"
)

type stubSource struct{}

func (stubSource) ListTimers(context.Context) ([]systemd.Unit, error) {
	return []systemd.Unit{{Name: "report.timer", ActiveState: "active"}}, nil
}

func (stubSource) Timer(_ context.Context, name string) (systemd.Timer, error) {
	return systemd.Timer{Name: name, Unit: "report.service", Persistent: true}, nil
}

func (stubSource) Service(_ context.Context, name string) (systemd.Service, error) {
	now := uint64(time.Now().UnixMicro())
	return systemd.Service{
		Name:                   name,
		Result:                 "success",
		ExecMainStartTimestamp: now - 2_000_000,
		ExecMainExitTimestamp:  now - 1_000_000,
	}, nil
}

func (stubSource) Close() error { return nil }

func stubDialer(gotBus *systemd.Bus) busDialer {
	return func(_ context.Context, bus systemd.Bus) (systemd.Source, error) {
		if gotBus != nil {
			*gotBus = bus
		}
		return stubSource{}, nil
	}
}

func failingDialer(context.Context, systemd.Bus) (systemd.Source, error) {
	return nil, errors.New("connection refused")
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func mustParse(t *testing.T, args ...string) config {
	t.Helper()
	cfg, err := parseFlags(args, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(%v): %v", args, err)
	}
	return cfg
}

func TestParseFlagsDefaults(t *testing.T) {
	cfg := mustParse(t)
	if cfg.listen != ":9733" || cfg.metricsPath != "/metrics" || cfg.timeout != 10*time.Second {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.userBus || cfg.systemBus || cfg.textfile != "" {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestParseFlagsErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--system", "--user"},
		{"--timeout", "0s"},
		{"extra"},
		{"--no-such-flag"},
	} {
		if _, err := parseFlags(args, io.Discard); err == nil {
			t.Errorf("parseFlags(%v) succeeded, want error", args)
		}
	}
}

func TestCompileAnchored(t *testing.T) {
	re, err := compileAnchored("apt-.*|backup")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"apt-daily.timer": true,
		"backup":          true,
		"backup.timer":    false, // anchored: must match the whole name
		"my-apt-x.timer":  false,
	} {
		if got := re.MatchString(name); got != want {
			t.Errorf("match %q = %v, want %v", name, got, want)
		}
	}
	if re, err := compileAnchored(""); re != nil || err != nil {
		t.Errorf("empty expression: %v, %v", re, err)
	}
	if _, err := compileAnchored("("); err == nil {
		t.Error("invalid expression accepted")
	}
}

func TestRunVersionAndHelp(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--version"}, &out, io.Discard); code != 0 {
		t.Fatalf("--version exit code %d", code)
	}
	if !strings.HasPrefix(out.String(), "timer-exporter ") {
		t.Errorf("--version printed %q", out.String())
	}
	var errOut bytes.Buffer
	if code := run([]string{"--help"}, io.Discard, &errOut); code != 0 {
		t.Errorf("--help exit code %d", code)
	}
	if !strings.Contains(errOut.String(), "--timers.include") && !strings.Contains(errOut.String(), "-timers.include") {
		t.Errorf("help does not list flags: %s", errOut.String())
	}
}

func TestRunUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--system", "--user"},
		{"--log.level", "loud"},
		{"--timers.include", "("},
		{"--timers.exclude", "["},
	} {
		if code := run(args, io.Discard, io.Discard); code != 2 {
			t.Errorf("run(%v) = %d, want 2", args, code)
		}
	}
}

func TestBuildCollectorBusSelection(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want systemd.Bus
	}{
		{nil, systemd.SystemBus},
		{[]string{"--system"}, systemd.SystemBus},
		{[]string{"--user"}, systemd.UserBus},
	} {
		var got systemd.Bus = -1
		cfg := mustParse(t, tt.args...)
		cfg.textfile = filepath.Join(t.TempDir(), "out.prom")
		c, tracker, err := buildCollector(cfg, discard(), stubDialer(&got))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeTextfile(cfg, c, tracker); err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("args %v: dialed %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestTextfileMode(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "timers.prom")
	state := filepath.Join(dir, "state.json")
	cfg := mustParse(t, "--textfile", out, "--state-file", state)
	c, tracker, err := buildCollector(cfg, discard(), stubDialer(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTextfile(cfg, c, tracker); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"systemd_timer_up 1",
		`systemd_timer_info{service="report.service",timer="report.timer"} 1`,
		`systemd_timer_last_run_success{timer="report.timer"} 1`,
		`systemd_timer_last_run_duration_seconds{timer="report.timer"} 1`,
		`systemd_timer_persistent{timer="report.timer"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("textfile lacks %q:\n%s", want, text)
		}
	}
	stateData, err := os.ReadFile(state)
	if err != nil {
		t.Fatalf("state file not written: %v", err)
	}
	if !strings.Contains(string(stateData), `"report.timer"`) {
		t.Errorf("state file lacks the timer: %s", stateData)
	}
}

func TestTextfileModeFailure(t *testing.T) {
	out := filepath.Join(t.TempDir(), "timers.prom")
	cfg := mustParse(t, "--textfile", out)
	c, tracker, err := buildCollector(cfg, discard(), failingDialer)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTextfile(cfg, c, tracker); err == nil {
		t.Fatal("expected an error when systemd is unreachable")
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "systemd_timer_up 0") {
		t.Errorf("failure not recorded in textfile:\n%s", data)
	}
}

func TestBuildCollectorBadStateFile(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(state, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := mustParse(t, "--state-file", state)
	if _, _, err := buildCollector(cfg, discard(), stubDialer(nil)); err == nil {
		t.Fatal("corrupt state file accepted")
	}
}

func TestHandler(t *testing.T) {
	cfg := mustParse(t, "--web.telemetry-path", "/m")
	c, _, err := buildCollector(cfg, discard(), stubDialer(nil))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newHandler(cfg, c, discard()))
	defer srv.Close()

	get := func(path string) (int, string) {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}

	code, body := get("/m")
	if code != http.StatusOK || !strings.Contains(body, "systemd_timer_up 1") || !strings.Contains(body, "go_goroutines") {
		t.Errorf("/m: %d\n%s", code, body)
	}
	code, body = get("/")
	if code != http.StatusOK || !strings.Contains(body, `href="/m"`) {
		t.Errorf("/: %d %s", code, body)
	}
	if code, _ = get("/nope"); code != http.StatusNotFound {
		t.Errorf("/nope: %d", code)
	}
}
