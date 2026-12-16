package maintenance

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubeshop/testkube/pkg/cloud"
)

// Mode is a maintenance level. Higher values are more restrictive.
type Mode int32

const (
	None Mode = iota
	Cordon
	ReadOnly
)

const (
	noneName     = "none"
	cordonName   = "cordon"
	readOnlyName = "read-only"
)

// Names lists the modes as the CLI and the REST API spell them.
var Names = []string{noneName, cordonName, readOnlyName}

// ErrMaintenance is returned (wrapped) when an action is refused because of the maintenance mode.
var ErrMaintenance = errors.New("maintenance mode")

// GRPCError converts err, which wraps ErrMaintenance, to the gRPC error the Control Plane returns:
// codes.Unavailable with a message that starts with ErrMaintenance. IsError recognizes it on the
// other end.
func GRPCError(err error) error {
	return status.Error(codes.Unavailable, err.Error())
}

// IsError reports whether err was refused because of a maintenance mode, here or in the Control
// Plane (GRPCError).
func IsError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrMaintenance) {
		return true
	}
	var grpcErr interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &grpcErr) {
		return false
	}
	st := grpcErr.GRPCStatus()
	return st.Code() == codes.Unavailable && strings.HasPrefix(st.Message(), ErrMaintenance.Error())
}

// Parse reads a mode as the CLI and the REST API spell it. An empty string is none.
func Parse(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", noneName:
		return None, nil
	case cordonName:
		return Cordon, nil
	case readOnlyName, "readonly", "read_only":
		return ReadOnly, nil
	}
	return None, fmt.Errorf("unknown maintenance mode %q, expected one of: %s", s, strings.Join(Names, ", "))
}

func (m Mode) String() string {
	switch m {
	case None:
		return noneName
	case Cordon:
		return cordonName
	default:
		return readOnlyName
	}
}

// AllowsNewWork is whether new executions, crons, triggers and webhooks may start.
func (m Mode) AllowsNewWork() bool {
	return m == None
}

// AllowsWrites is whether the agent may write to the Control Plane on its own account.
func (m Mode) AllowsWrites() bool {
	return m < ReadOnly
}

// Max returns the most restrictive of the modes.
func Max(modes ...Mode) Mode {
	result := None
	for _, m := range modes {
		if m > result {
			result = m
		}
	}
	return result
}

// FromProto converts the gRPC enum. A value this agent does not know is treated as read-only,
// the safest reading of a stricter mode added later.
func FromProto(m cloud.MaintenanceMode) Mode {
	switch m {
	case cloud.MaintenanceMode_MAINTENANCE_MODE_NONE:
		return None
	case cloud.MaintenanceMode_MAINTENANCE_MODE_CORDON:
		return Cordon
	default:
		return ReadOnly
	}
}

// ToProto converts to the gRPC enum.
func (m Mode) ToProto() cloud.MaintenanceMode {
	switch m {
	case None:
		return cloud.MaintenanceMode_MAINTENANCE_MODE_NONE
	case Cordon:
		return cloud.MaintenanceMode_MAINTENANCE_MODE_CORDON
	default:
		return cloud.MaintenanceMode_MAINTENANCE_MODE_READ_ONLY
	}
}

// State reports the current mode.
type State interface {
	Mode() Mode
}

// Static is a State that never changes. Static(None) is the State of a standalone agent.
type Static Mode

func (s Static) Mode() Mode {
	return Mode(s)
}

// Current returns the mode of s, treating a nil State as none.
func Current(s State) Mode {
	if s == nil {
		return None
	}
	return s.Mode()
}

// AllowsNewWork reports whether s allows new work. A nil State allows it.
func AllowsNewWork(s State) bool {
	return Current(s).AllowsNewWork()
}

// AllowsWrites reports whether s allows writes. A nil State allows them.
func AllowsWrites(s State) bool {
	return Current(s).AllowsWrites()
}

// CheckNewWork returns an error wrapping ErrMaintenance when s does not allow new work.
func CheckNewWork(s State) error {
	if m := Current(s); !m.AllowsNewWork() {
		return fmt.Errorf("%w: the runner is in %s mode and starts no new executions", ErrMaintenance, m)
	}
	return nil
}
