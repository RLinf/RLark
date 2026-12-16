package nodeserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrSocketPublicationConflict means a prepared socket or its stable entry has
// changed. Do not refresh the observation to force a stale publication through.
var ErrSocketPublicationConflict = errors.New("node socket publication conflict")

type socketEntry struct {
	info   os.FileInfo
	target string
	socket os.FileInfo
}

// SocketPublication binds local publication and cleanup to one prepared socket.
// It is not a node authorization, an upgrade order, or a crash recovery token.
type SocketPublication struct {
	mu        sync.Mutex
	stable    string
	instance  string
	identity  os.FileInfo
	expected  socketEntry
	published socketEntry
	closed    bool
}

// InstanceAddress returns this listener's private socket path.
func (p *SocketPublication) InstanceAddress() string { return p.instance }

type ownedSocketListener struct {
	net.Listener
	publication *SocketPublication
}

func (l *ownedSocketListener) Close() error {
	p := l.publication
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return l.Listener.Close()
}

// ListenPrepared creates an unpublished listener and freezes the current stable
// entry. Close the listener before Cleanup. Both operations preserve replacements
// at the instance path. The returned listener never automatically unlinks it.
func (c *Config) ListenPrepared(ctx context.Context) (net.Listener, *SocketPublication, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	stable, err := filepath.Abs(c.UnixSocketAddress)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve stable socket: %w", err)
	}
	// Acquire the cooperative lock before creating anything that would require
	// that same lock to clean up. A broken lock must not leave a private socket.
	lock, err := acquireSocketLock(ctx, stable+".lock")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = lock.Close() }()
	file, err := os.CreateTemp(filepath.Dir(stable), ".nodeserver-*.sock")
	if err != nil {
		return nil, nil, fmt.Errorf("reserve instance socket: %w", err)
	}
	instance := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(instance)
		return nil, nil, fmt.Errorf("close reserved socket: %w", err)
	}
	if err := os.Remove(instance); err != nil {
		return nil, nil, fmt.Errorf("prepare instance socket: %w", err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: instance, Net: "unix"})
	if err != nil {
		return nil, nil, fmt.Errorf("listen on instance socket: %w", err)
	}
	l.SetUnlinkOnClose(false)
	p := &SocketPublication{stable: stable, instance: instance}
	p.identity, err = os.Lstat(instance)
	if err != nil {
		_ = l.Close()
		return nil, nil, fmt.Errorf("observe instance socket: %w", err)
	}
	listener := &ownedSocketListener{Listener: l, publication: p}
	err = ctx.Err()
	if err == nil {
		p.expected, err = observeSocketEntry(stable)
	}
	if err != nil {
		closeErr := listener.Close()
		// Preparation still owns the lock, so cleanup does not reacquire it or
		// depend on a canceled startup context.
		return nil, nil, errors.Join(err, closeErr, p.cleanupLocked())
	}
	return listener, p, nil
}

func sameSocketFile(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Mode() == b.Mode() && os.SameFile(a, b) && a.ModTime().Equal(b.ModTime())
}

func sameSocketEntry(a, b socketEntry) bool {
	return a.target == b.target && sameSocketFile(a.info, b.info) && sameSocketFile(a.socket, b.socket)
}

func observeSocketEntry(stable string) (socketEntry, error) {
	info, err := os.Lstat(stable)
	if os.IsNotExist(err) {
		return socketEntry{}, nil
	}
	if err != nil {
		return socketEntry{}, fmt.Errorf("observe stable socket: %w", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return socketEntry{}, fmt.Errorf("stable entry is not a socket link: %w", ErrSocketPublicationConflict)
	}
	target, err := os.Readlink(stable)
	if err != nil {
		return socketEntry{}, fmt.Errorf("read stable socket link: %w", err)
	}
	// Read the existing canonical private-path form, including older numeric names.
	// Recognition is local compatibility, not proof of installation authorization.
	if filepath.Base(target) != target || !strings.HasPrefix(target, ".nodeserver-") || !strings.HasSuffix(target, ".sock") || len(target) <= len(".nodeserver-.sock") {
		return socketEntry{}, fmt.Errorf("unrecognized stable socket link: %w", ErrSocketPublicationConflict)
	}
	socket, err := os.Lstat(filepath.Join(filepath.Dir(stable), target))
	if err != nil && !os.IsNotExist(err) {
		return socketEntry{}, fmt.Errorf("observe linked socket: %w", err)
	}
	if socket != nil && socket.Mode()&os.ModeSocket == 0 {
		return socketEntry{}, fmt.Errorf("linked entry is not a socket: %w", ErrSocketPublicationConflict)
	}
	return socketEntry{info: info, target: target, socket: socket}, nil
}

func (p *SocketPublication) withLock(ctx context.Context, fn func() error) error {
	lock, err := acquireSocketLock(ctx, p.stable+".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// Publish atomically replaces only the stable entry observed at preparation.
// Repetition is idempotent while this exact publication remains current.
func (p *SocketPublication) Publish(ctx context.Context) error {
	return p.withLock(ctx, func() error {
		if p.closed {
			return fmt.Errorf("prepared listener is closed: %w", ErrSocketPublicationConflict)
		}
		currentInstance, err := os.Lstat(p.instance)
		if err != nil {
			return errors.Join(ErrSocketPublicationConflict, fmt.Errorf("observe prepared socket: %w", err))
		}
		if !sameSocketFile(currentInstance, p.identity) {
			return fmt.Errorf("prepared socket changed: %w", ErrSocketPublicationConflict)
		}
		current, err := observeSocketEntry(p.stable)
		if err != nil {
			return err
		}
		if p.published.info != nil {
			if sameSocketEntry(current, p.published) {
				return nil
			}
			return fmt.Errorf("publication was superseded: %w", ErrSocketPublicationConflict)
		}
		if !sameSocketEntry(current, p.expected) {
			return fmt.Errorf("stable socket changed since preparation: %w", ErrSocketPublicationConflict)
		}
		file, err := os.CreateTemp(filepath.Dir(p.stable), ".nodeserver-socket-*")
		if err != nil {
			return fmt.Errorf("reserve socket link: %w", err)
		}
		temp := file.Name()
		defer func() { _ = os.Remove(temp) }()
		if err := file.Close(); err != nil {
			return fmt.Errorf("close reserved link: %w", err)
		}
		if err := os.Remove(temp); err != nil {
			return fmt.Errorf("prepare socket link: %w", err)
		}
		if err := os.Symlink(filepath.Base(p.instance), temp); err != nil {
			return fmt.Errorf("create socket link: %w", err)
		}
		info, err := os.Lstat(temp)
		if err != nil {
			return fmt.Errorf("observe prepared link: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Rename(temp, p.stable); err != nil {
			return fmt.Errorf("publish socket: %w", err)
		}
		p.published = socketEntry{info: info, target: filepath.Base(p.instance), socket: p.identity}
		return nil
	})
}

// Cleanup removes only the exact private socket after its listener is closed.
// The stable link is retained, including when it becomes dangling on shutdown.
func (p *SocketPublication) Cleanup(ctx context.Context) error {
	return p.withLock(ctx, p.cleanupLocked)
}

// cleanupLocked requires the publication lock; after publication it also
// requires p.mu. During failed preparation the ticket has not escaped.
func (p *SocketPublication) cleanupLocked() error {
	if !p.closed {
		return fmt.Errorf("close listener before cleanup: %w", ErrSocketPublicationConflict)
	}
	current, err := os.Lstat(p.instance)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("observe socket for cleanup: %w", err)
	}
	if !sameSocketFile(current, p.identity) {
		return fmt.Errorf("instance cleanup identity changed: %w", ErrSocketPublicationConflict)
	}
	if err := os.Remove(p.instance); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove instance socket: %w", err)
	}
	return nil
}
