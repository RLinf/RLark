package tenant

import (
	"encoding/json"
	"fmt"
)

// Status is the tenant lifecycle state.
type Status string

const (
	StatusActive    Status = "Active"
	StatusSuspended Status = "Suspended"
	StatusDeleting  Status = "Deleting"
	StatusDeleted   Status = "Deleted"
)

// allowedTransitions declares, for each target status, the explicit set of
// legal predecessor statuses. Deleting and Deleted are terminal directions
// and cannot be reverted.
var allowedTransitions = map[Status][]Status{
	StatusSuspended: {StatusActive},
	StatusActive:    {StatusSuspended},
	StatusDeleting:  {StatusActive, StatusSuspended},
	StatusDeleted:   {StatusDeleting},
}

// TransitionStatus validates a lifecycle transition against the explicit
// from-set of the target status. Illegal transitions are rejected with an
// error wrapping ErrInvalidTransition; stores must call this before writing.
func TransitionStatus(from, to Status) error {
	for _, allowed := range allowedTransitions[to] {
		if from == allowed {
			return nil
		}
	}
	return fmt.Errorf("%w: cannot transition tenant status from %q to %q", ErrInvalidTransition, from, to)
}

// Suspend policies controlling how running workloads are handled when a
// tenant enters Suspended.
const (
	// SuspendPolicyLetRunningFinish lets already running workloads finish
	// while refusing new ones. This is the default.
	SuspendPolicyLetRunningFinish = "LetRunningFinish"
	// SuspendPolicyStopRunning terminates active runs idempotently.
	SuspendPolicyStopRunning = "StopRunning"
)

// Settings is the tenant settings document stored as jsonb. Only whitelisted
// keys are accepted; unknown keys are rejected at write time, not ignored.
type Settings map[string]any

// settingsValidators maps each allowed settings key to its value validator.
var settingsValidators = map[string]func(value any) error{
	"defaultDomain":              validateStringSetting,
	"defaultRuntime":             validateStringSetting,
	"defaultLabels":              validateStringMapSetting,
	"defaultImageRegistryID":     validateStringSetting,
	"terminalStateRetentionDays": validateRetentionDaysSetting,
	"suspendPolicy": func(value any) error {
		v, ok := value.(string)
		if !ok {
			return fmt.Errorf("must be a string")
		}
		if v != SuspendPolicyLetRunningFinish && v != SuspendPolicyStopRunning {
			return fmt.Errorf("must be %q or %q", SuspendPolicyLetRunningFinish, SuspendPolicyStopRunning)
		}
		return nil
	},
}

func validateStringSetting(value any) error {
	if _, ok := value.(string); !ok {
		return fmt.Errorf("must be a string")
	}
	return nil
}

// validateRetentionDaysSetting accepts an integer number of days that
// retention can act on. Configuration is managed explicitly rather than by
// deletion, so zero and negative values are rejected as meaningless.
func validateRetentionDaysSetting(value any) error {
	var days int64
	switch v := value.(type) {
	case int:
		days = int64(v)
	case int32:
		days = int64(v)
	case int64:
		days = v
	case float64:
		if v != float64(int64(v)) {
			return fmt.Errorf("must be an integer")
		}
		days = int64(v)
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return fmt.Errorf("must be an integer")
		}
		days = parsed
	default:
		return fmt.Errorf("must be an integer")
	}
	if days < 1 {
		return fmt.Errorf("must be a positive number of days")
	}
	return nil
}

func validateStringMapSetting(value any) error {
	switch v := value.(type) {
	case map[string]string:
		return nil
	case map[string]any:
		for key, item := range v {
			if _, ok := item.(string); !ok {
				return fmt.Errorf("value of %q must be a string", key)
			}
		}
		return nil
	default:
		return fmt.Errorf("must be a string map")
	}
}

// Validate checks the settings document against the whitelist. An empty or
// nil document is valid. Unknown keys and mistyped values are rejected.
func (s Settings) Validate() error {
	for key, value := range s {
		validator, ok := settingsValidators[key]
		if !ok {
			return fmt.Errorf("%w: unknown settings key %q", ErrInvalidArgument, key)
		}
		if err := validator(value); err != nil {
			return fmt.Errorf("%w: settings key %q: %v", ErrInvalidArgument, key, err)
		}
	}
	return nil
}
