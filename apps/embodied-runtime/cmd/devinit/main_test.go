package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRunSetupWithoutLocalSocket(t *testing.T) {
	if err := runSetup(filepath.Join(t.TempDir(), "devinit.sock"), time.Second); err != nil {
		t.Fatalf("node without local network setup must skip initialization: %v", err)
	}
}
