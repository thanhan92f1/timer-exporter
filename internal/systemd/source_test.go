package systemd

import (
	"math"
	"testing"
	"time"
)

const (
	nowUSec  = uint64(1_800_000_000) * 1_000_000
	monoUSec = uint64(100_000) * 1_000_000
)

func TestIsSet(t *testing.T) {
	for _, tt := range []struct {
		in   uint64
		want bool
	}{
		{0, false},
		{math.MaxUint64, false},
		{1, true},
		{nowUSec, true},
	} {
		if got := IsSet(tt.in); got != tt.want {
			t.Errorf("IsSet(%d) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestUSecToTime(t *testing.T) {
	got, ok := USecToTime(1_700_000_000_123_456)
	if !ok || got.Unix() != 1_700_000_000 || got.Nanosecond() != 123_456_000 {
		t.Errorf("USecToTime = %v, %v", got, ok)
	}
	if _, ok := USecToTime(0); ok {
		t.Error("0 should be unset")
	}
	if _, ok := USecToTime(math.MaxUint64); ok {
		t.Error("USEC_INFINITY should be unset")
	}
	if _, ok := USecToTime(math.MaxInt64 + 1); ok {
		t.Error("values beyond int64 should be rejected")
	}
}

func TestDualTimeTime(t *testing.T) {
	d := DualTime{Realtime: nowUSec, Monotonic: monoUSec}
	if d.Time().Unix() != 1_800_000_000 {
		t.Errorf("Time() = %v", d.Time())
	}
}

func TestResolveNextElapse(t *testing.T) {
	now := DualTime{Realtime: nowUSec, Monotonic: monoUSec}
	s := func(sec int64) uint64 { return uint64(sec * 1_000_000) }
	tests := []struct {
		name       string
		realtime   uint64
		monotonic  uint64
		now        DualTime
		wantOffset time.Duration // relative to now.Realtime
		wantOK     bool
	}{
		{"nothing scheduled", 0, 0, now, 0, false},
		{"infinity both", math.MaxUint64, math.MaxUint64, now, 0, false},
		{"realtime only", nowUSec + s(3600), 0, now, time.Hour, true},
		{"realtime with infinite monotonic", nowUSec + s(60), math.MaxUint64, now, time.Minute, true},
		{"monotonic only, future", 0, monoUSec + s(300), now, 5 * time.Minute, true},
		{"monotonic only, past", 0, monoUSec - s(30), now, -30 * time.Second, true},
		{"monotonic earlier than realtime", nowUSec + s(100), monoUSec + s(50), now, 50 * time.Second, true},
		{"realtime earlier than monotonic", nowUSec + s(10), monoUSec + s(50), now, 10 * time.Second, true},
		{"monotonic without clock", nowUSec + s(100), monoUSec + s(50), DualTime{Realtime: nowUSec}, 100 * time.Second, true},
		{"monotonic only without clock", 0, monoUSec + s(50), DualTime{Realtime: nowUSec}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResolveNextElapse(tt.realtime, tt.monotonic, tt.now)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			want := time.UnixMicro(int64(nowUSec)).Add(tt.wantOffset)
			if !got.Equal(want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestBusString(t *testing.T) {
	if SystemBus.String() != "system" || UserBus.String() != "user" {
		t.Errorf("Bus.String() = %q, %q", SystemBus, UserBus)
	}
}
