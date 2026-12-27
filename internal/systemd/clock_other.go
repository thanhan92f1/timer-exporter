//go:build !linux

package systemd

import "time"

// Now returns the realtime clock only; monotonic timer values cannot be
// resolved on platforms without CLOCK_MONOTONIC semantics matching systemd.
func Now() DualTime {
	return DualTime{Realtime: uint64(time.Now().UnixMicro())}
}
