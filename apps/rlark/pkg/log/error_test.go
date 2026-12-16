package log

import (
	"fmt"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestStatusErrorLogsStructured(t *testing.T) {
	logger, out := newTestLogger(t)

	// Simulate a typical client-go error from a failed Pod create.
	statusErr := &apierrors.StatusError{
		ErrStatus: metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
			Status:   metav1.StatusFailure,
			Code:     403,
			Reason:   metav1.StatusReasonForbidden,
			Message:  `pods "demo" is forbidden: User "system:anonymous" cannot create resource "pods" in API group "" in the namespace "default"`,
		},
	}

	logger.Error(statusErr, "create pod failed",
		"namespace", "default",
		"name", "demo",
	)

	entry := decodeEntry(t, out.String())

	errField, ok := entry["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("error field = %v, want structured object; full output: %s", entry["error"], out.String())
	}
	if got := errField["code"]; got != float64(403) {
		t.Errorf("error.code = %v, want 403", got)
	}
	if got := errField["reason"]; got != "Forbidden" {
		t.Errorf("error.reason = %v, want Forbidden", got)
	}
	if got := errField["status"]; got != "Failure" {
		t.Errorf("error.status = %v, want Failure", got)
	}
	msg, _ := errField["message"].(string)
	if !strings.Contains(msg, "cannot create resource") {
		t.Errorf("error.message = %q, want substring 'cannot create resource'", msg)
	}

	// Context fields must still be present.
	if got := entry["namespace"]; got != "default" {
		t.Errorf("namespace = %v, want default", got)
	}
	if got := entry["name"]; got != "demo" {
		t.Errorf("name = %v, want demo", got)
	}
}

func TestWrappedStatusErrorStillStructured(t *testing.T) {
	logger, out := newTestLogger(t)

	statusErr := &apierrors.StatusError{
		ErrStatus: metav1.Status{
			Code:    409,
			Reason:  metav1.StatusReasonConflict,
			Status:  metav1.StatusFailure,
			Message: "node already exists",
		},
	}
	wrapped := fmt.Errorf("create node: %w", statusErr)

	logger.Error(wrapped, "node conflict")

	entry := decodeEntry(t, out.String())
	errField, ok := entry["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("error field = %v, want structured object even when wrapped; full output: %s", entry["error"], out.String())
	}
	if got := errField["code"]; got != float64(409) {
		t.Errorf("error.code = %v, want 409", got)
	}
	if got := errField["reason"]; got != "Conflict" {
		t.Errorf("error.reason = %v, want Conflict", got)
	}
}

func TestPlainErrorStaysString(t *testing.T) {
	logger, out := newTestLogger(t)

	plainErr := fmt.Errorf("connection refused")
	logger.Error(plainErr, "dial failed")

	entry := decodeEntry(t, out.String())
	// Plain (non-StatusError) errors remain a flat string — we don't
	// synthesize structure where there is none.
	switch errVal := entry["error"].(type) {
	case string:
		if !strings.Contains(errVal, "connection refused") {
			t.Errorf("error string = %q, want connection refused", errVal)
		}
	case map[string]interface{}:
		t.Fatalf("plain error became object unexpectedly: %v", errVal)
	default:
		t.Fatalf("error field = %v (%T), want string", entry["error"], entry["error"])
	}
}
