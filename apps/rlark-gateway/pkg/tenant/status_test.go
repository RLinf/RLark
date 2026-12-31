package tenant

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestTransitionStatus(t *testing.T) {
	statuses := []Status{StatusActive, StatusSuspended, StatusDeleting, StatusDeleted}
	allowed := map[[2]Status]bool{
		{StatusActive, StatusSuspended}:   true,
		{StatusSuspended, StatusActive}:   true,
		{StatusActive, StatusDeleting}:    true,
		{StatusSuspended, StatusDeleting}: true,
		{StatusDeleting, StatusDeleted}:   true,
	}
	for _, from := range statuses {
		for _, to := range statuses {
			err := TransitionStatus(from, to)
			if allowed[[2]Status{from, to}] {
				if err != nil {
					t.Errorf("TransitionStatus(%q, %q) = %v, want nil", from, to, err)
				}
				continue
			}
			if err == nil {
				t.Errorf("TransitionStatus(%q, %q) = nil, want error", from, to)
			} else if !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("TransitionStatus(%q, %q) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
	if err := TransitionStatus("Unknown", StatusActive); err == nil {
		t.Error("TransitionStatus from unknown status should fail")
	}
	if err := TransitionStatus(StatusActive, "Unknown"); err == nil {
		t.Error("TransitionStatus to unknown status should fail")
	}
}

func TestSettingsValidate(t *testing.T) {
	cases := []struct {
		name     string
		settings Settings
		valid    bool
	}{
		{"nil", nil, true},
		{"empty", Settings{}, true},
		{"all allowed keys", Settings{
			"defaultDomain":              "dom-a",
			"defaultRuntime":             "kubernetes",
			"defaultLabels":              map[string]string{"team": "sim"},
			"defaultImageRegistryID":     "reg-1",
			"terminalStateRetentionDays": 30,
			"suspendPolicy":              SuspendPolicyStopRunning,
		}, true},
		{"labels via json decoding", Settings{"defaultLabels": map[string]any{"team": "sim"}}, true},
		{"retention as json float", Settings{"terminalStateRetentionDays": float64(7)}, true},
		{"retention as int64", Settings{"terminalStateRetentionDays": int64(1)}, true},
		{"retention as json.Number", Settings{"terminalStateRetentionDays": json.Number("90")}, true},
		{"retention zero", Settings{"terminalStateRetentionDays": 0}, false},
		{"retention negative", Settings{"terminalStateRetentionDays": -1}, false},
		{"retention negative float", Settings{"terminalStateRetentionDays": float64(-30)}, false},
		{"retention negative json.Number", Settings{"terminalStateRetentionDays": json.Number("-5")}, false},
		{"unknown key", Settings{"theme": "dark"}, false},
		{"wrong type string key", Settings{"defaultDomain": 3}, false},
		{"fractional retention", Settings{"terminalStateRetentionDays": 1.5}, false},
		{"retention wrong type", Settings{"terminalStateRetentionDays": "30"}, false},
		{"bad suspend policy", Settings{"suspendPolicy": "Pause"}, false},
		{"suspend policy wrong type", Settings{"suspendPolicy": 1}, false},
		{"labels wrong value type", Settings{"defaultLabels": map[string]any{"team": 1}}, false},
		{"labels wrong type", Settings{"defaultLabels": []string{"a"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.settings.Validate()
			if tc.valid && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if !tc.valid {
				if err == nil {
					t.Fatal("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("Validate() = %v, want ErrInvalidArgument", err)
				}
			}
		})
	}
}
