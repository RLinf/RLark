//go:build !linux && !darwin

package nodeserver

import (
	"context"
	"fmt"
	"os"
)

func acquireSocketLock(context.Context, string) (*os.File, error) {
	return nil, fmt.Errorf("node socket publication locking is supported only on Linux and macOS")
}
