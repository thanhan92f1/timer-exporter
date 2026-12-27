//go:build linux

package systemd

import (
	"testing"
	"time"
)

func TestNow(t *testing.T) {
	before := time.Now()
	d := Now()
	after := time.Now()
	if d.Monotonic == 0 {
		t.Fatal("CLOCK_MONOTONIC reading is zero")
	}
	got := d.Time()
	if got.Before(before.Truncate(time.Microsecond)) || got.After(after) {
		t.Errorf("realtime %v not within [%v, %v]", got, before, after)
	}
	if d2 := Now(); d2.Monotonic < d.Monotonic {
		t.Errorf("monotonic clock went backwards: %d -> %d", d.Monotonic, d2.Monotonic)
	}
}
