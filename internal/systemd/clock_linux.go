//go:build linux

package systemd

import (
	"time"

	"golang.org/x/sys/unix"
)

// Now reads CLOCK_REALTIME and CLOCK_MONOTONIC back to back.
func Now() DualTime {
	var ts unix.Timespec
	var mono uint64
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err == nil && ts.Nano() > 0 {
		mono = uint64(ts.Nano() / 1000)
	}
	return DualTime{Realtime: uint64(time.Now().UnixMicro()), Monotonic: mono}
}
