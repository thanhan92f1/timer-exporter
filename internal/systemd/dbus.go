package systemd

import (
	"context"
	"fmt"

	sddbus "github.com/coreos/go-systemd/v22/dbus"
)

// Bus selects which systemd manager to talk to.
type Bus int

const (
	// SystemBus is the system manager (PID 1).
	SystemBus Bus = iota
	// UserBus is the calling user's service manager.
	UserBus
)

func (b Bus) String() string {
	if b == UserBus {
		return "user"
	}
	return "system"
}

// DBusSource implements Source on top of a go-systemd D-Bus connection.
type DBusSource struct {
	conn *sddbus.Conn
}

var _ Source = (*DBusSource)(nil)

// Dial connects to the selected bus. The caller must Close the result.
func Dial(ctx context.Context, bus Bus) (*DBusSource, error) {
	var (
		conn *sddbus.Conn
		err  error
	)
	switch bus {
	case UserBus:
		conn, err = sddbus.NewUserConnectionContext(ctx)
	default:
		conn, err = sddbus.NewSystemConnectionContext(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("connect to %s bus: %w", bus, err)
	}
	return &DBusSource{conn: conn}, nil
}

// ListTimers implements Source.
func (s *DBusSource) ListTimers(ctx context.Context) ([]Unit, error) {
	units, err := s.conn.ListUnitsByPatternsContext(ctx, nil, []string{"*.timer"})
	if err != nil {
		return nil, fmt.Errorf("list timer units: %w", err)
	}
	out := make([]Unit, 0, len(units))
	for _, u := range units {
		out = append(out, Unit{Name: u.Name, LoadState: u.LoadState, ActiveState: u.ActiveState})
	}
	return out, nil
}

// Timer implements Source.
func (s *DBusSource) Timer(ctx context.Context, name string) (Timer, error) {
	props, err := s.conn.GetUnitTypePropertiesContext(ctx, name, "Timer")
	if err != nil {
		return Timer{}, fmt.Errorf("read properties of %s: %w", name, err)
	}
	return TimerFromProperties(name, props), nil
}

// Service implements Source.
func (s *DBusSource) Service(ctx context.Context, name string) (Service, error) {
	props, err := s.conn.GetUnitTypePropertiesContext(ctx, name, "Service")
	if err != nil {
		return Service{}, fmt.Errorf("read properties of %s: %w", name, err)
	}
	svc := ServiceFromProperties(name, props)
	unit, err := s.conn.GetUnitPropertiesContext(ctx, name)
	if err != nil {
		return Service{}, fmt.Errorf("read unit properties of %s: %w", name, err)
	}
	svc.LoadState = propString(unit, "LoadState")
	svc.ActiveState = propString(unit, "ActiveState")
	return svc, nil
}

// Close implements Source.
func (s *DBusSource) Close() error {
	s.conn.Close()
	return nil
}
