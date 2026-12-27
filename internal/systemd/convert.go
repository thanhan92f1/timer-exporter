package systemd

// The D-Bus property maps returned by go-systemd contain plain Go values
// (string, bool, uint64, int32, ...). The helpers below extract them
// defensively: a missing or unexpectedly typed property yields the zero
// value instead of a panic, because older systemd versions lack some
// properties.

// TimerFromProperties builds a Timer from the property map of the
// org.freedesktop.systemd1.Timer interface.
func TimerFromProperties(name string, props map[string]interface{}) Timer {
	return Timer{
		Name:                    name,
		Unit:                    propString(props, "Unit"),
		Persistent:              propBool(props, "Persistent"),
		Result:                  propString(props, "Result"),
		LastTriggerUSec:         propUint64(props, "LastTriggerUSec"),
		NextElapseUSecRealtime:  propUint64(props, "NextElapseUSecRealtime"),
		NextElapseUSecMonotonic: propUint64(props, "NextElapseUSecMonotonic"),
	}
}

// ServiceFromProperties builds a Service from the property map of the
// org.freedesktop.systemd1.Service interface. LoadState and ActiveState
// live on the Unit interface and are filled in by the caller.
func ServiceFromProperties(name string, props map[string]interface{}) Service {
	return Service{
		Name:                   name,
		Result:                 propString(props, "Result"),
		ExecMainStatus:         propInt32(props, "ExecMainStatus"),
		ExecMainCode:           propInt32(props, "ExecMainCode"),
		ExecMainStartTimestamp: propUint64(props, "ExecMainStartTimestamp"),
		ExecMainExitTimestamp:  propUint64(props, "ExecMainExitTimestamp"),
	}
}

func propString(props map[string]interface{}, key string) string {
	if v, ok := props[key].(string); ok {
		return v
	}
	return ""
}

func propBool(props map[string]interface{}, key string) bool {
	if v, ok := props[key].(bool); ok {
		return v
	}
	return false
}

func propUint64(props map[string]interface{}, key string) uint64 {
	switch v := props[key].(type) {
	case uint64:
		return v
	case uint32:
		return uint64(v)
	case int64:
		if v >= 0 {
			return uint64(v)
		}
	}
	return 0
}

func propInt32(props map[string]interface{}, key string) int32 {
	switch v := props[key].(type) {
	case int32:
		return v
	case int64:
		return int32(v)
	case uint32:
		return int32(v)
	}
	return 0
}
