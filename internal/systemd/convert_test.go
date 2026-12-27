package systemd

import (
	"math"
	"testing"
)

func TestTimerFromProperties(t *testing.T) {
	props := map[string]interface{}{
		"Unit":                    "backup.service",
		"Persistent":              true,
		"Result":                  "success",
		"LastTriggerUSec":         uint64(1_700_000_000_000_000),
		"NextElapseUSecRealtime":  uint64(1_700_000_600_000_000),
		"NextElapseUSecMonotonic": uint64(math.MaxUint64),
		"TimersCalendar":          [][]interface{}{{"OnCalendar", "daily", uint64(0)}},
	}
	got := TimerFromProperties("backup.timer", props)
	want := Timer{
		Name:                    "backup.timer",
		Unit:                    "backup.service",
		Persistent:              true,
		Result:                  "success",
		LastTriggerUSec:         1_700_000_000_000_000,
		NextElapseUSecRealtime:  1_700_000_600_000_000,
		NextElapseUSecMonotonic: math.MaxUint64,
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestTimerFromPropertiesMissingAndMistyped(t *testing.T) {
	got := TimerFromProperties("odd.timer", map[string]interface{}{
		"Unit":            42,
		"Persistent":      "yes",
		"LastTriggerUSec": "never",
	})
	if got != (Timer{Name: "odd.timer"}) {
		t.Errorf("mistyped properties should yield zero values, got %+v", got)
	}
	if got := TimerFromProperties("nil.timer", nil); got.Name != "nil.timer" {
		t.Errorf("nil map: %+v", got)
	}
}

func TestServiceFromProperties(t *testing.T) {
	props := map[string]interface{}{
		"Result":                 "exit-code",
		"ExecMainStatus":         int32(2),
		"ExecMainCode":           int32(1),
		"ExecMainStartTimestamp": uint64(10),
		"ExecMainExitTimestamp":  uint64(20),
	}
	got := ServiceFromProperties("job.service", props)
	want := Service{
		Name:                   "job.service",
		Result:                 "exit-code",
		ExecMainStatus:         2,
		ExecMainCode:           1,
		ExecMainStartTimestamp: 10,
		ExecMainExitTimestamp:  20,
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestNumericWidening(t *testing.T) {
	props := map[string]interface{}{
		"u32": uint32(7),
		"i64": int64(9),
		"neg": int64(-1),
		"s32": uint32(5),
		"s64": int64(-3),
	}
	if got := propUint64(props, "u32"); got != 7 {
		t.Errorf("uint32 -> %d", got)
	}
	if got := propUint64(props, "i64"); got != 9 {
		t.Errorf("int64 -> %d", got)
	}
	if got := propUint64(props, "neg"); got != 0 {
		t.Errorf("negative int64 -> %d", got)
	}
	if got := propInt32(props, "s32"); got != 5 {
		t.Errorf("uint32 -> %d", got)
	}
	if got := propInt32(props, "s64"); got != -3 {
		t.Errorf("int64 -> %d", got)
	}
	if got := propInt32(props, "missing"); got != 0 {
		t.Errorf("missing -> %d", got)
	}
}
