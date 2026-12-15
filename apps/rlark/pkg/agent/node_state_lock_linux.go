//go:build linux

package agent

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func lockNodeState(dir string) (func(), error) {
	var directory unix.Stat_t
	if err := unix.Lstat(dir, &directory); err != nil {
		return nil, fmt.Errorf("inspect node state directory: %w", err)
	}
	if directory.Mode&unix.S_IFMT != unix.S_IFDIR || directory.Mode&0777 != 0700 || directory.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("node state directory must be owned by the Agent user with mode 0700")
	}
	fd, err := unix.Open(filepath.Join(dir, ".lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("open node state lock: %w", err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0777 != 0600 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("node state lock must be a private single-link regular file")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("node state directory already in use: %w", err)
	}
	return func() { _ = unix.Close(fd) }, nil
}

// Opening with NOFOLLOW prevents a symlink swap between lstat and read.
// NONBLOCK avoids hanging on a malicious FIFO before the regular-file check.
func readNodeState(path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0777 != 0600 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return nil, fmt.Errorf("node state must be a private single-link regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err == nil && len(data) > 64<<10 {
		return nil, fmt.Errorf("node state exceeds read budget")
	}
	return data, err
}
