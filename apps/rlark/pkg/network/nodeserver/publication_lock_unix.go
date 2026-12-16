//go:build linux || darwin

package nodeserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Never remove the lock file: all cooperating instances must lock the same inode.
func acquireSocketLock(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open socket publication lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	success := false
	defer func() {
		if !success {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("observe publication lock: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("publication lock is not a regular file: %w", ErrSocketPublicationConflict)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			current, err := os.Lstat(path)
			if err != nil {
				return nil, fmt.Errorf("observe locked publication file: %w", err)
			}
			if !sameSocketFile(info, current) {
				return nil, fmt.Errorf("publication lock changed: %w", ErrSocketPublicationConflict)
			}
			success = true
			return file, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return nil, fmt.Errorf("lock socket publication: %w", err)
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
