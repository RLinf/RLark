package clusteraccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"
)

const maxTransfer = 16 << 20

type terminal struct {
	ctx     context.Context
	ws      *websocket.Conn
	mu      sync.Mutex
	sizes   chan remotecommand.TerminalSize
	execute func(context.Context, Target, []string, remotecommand.StreamOptions) error
	target  Target
	check   func(context.Context) error
}

func (s *terminal) Next() *remotecommand.TerminalSize {
	select {
	case size := <-s.sizes:
		return &size
	case <-s.ctx.Done():
		return nil
	}
}

func (s *terminal) send(kind int, data []byte) error {
	if err := s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	return s.ws.WriteMessage(kind, data)
}
func (s *terminal) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.send(websocket.BinaryMessage, data); err != nil {
		return 0, err
	}
	return len(data), nil
}
func (s *terminal) control(msg map[string]any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return s.send(websocket.TextMessage, b)
}

type frame struct {
	Type       string `json:"type"`
	Rows, Cols uint16
	Path       string
	Size       int64
}

type limitedBuffer struct {
	data     bytes.Buffer
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > maxTransfer {
		b.overflow = true
		return 0, ErrInvalid
	}
	return b.data.Write(p)
}

var browserUpload = regexp.MustCompile(`^\./[A-Za-z0-9._-]+$`)

func validTransfer(f frame) bool {
	if strings.ContainsRune(f.Path, 0) || f.Size < 0 || f.Size > maxTransfer {
		return false
	}
	return path.IsAbs(f.Path) || (f.Type == "file-upload" && browserUpload.MatchString(f.Path) && f.Path != "./." && f.Path != "./..")
}

// A failed check or lost frame boundary is fatal. Ordinary transfer errors
// are reported to the browser without discarding the interactive session.
var errSession = errors.New("terminal session no longer valid")

func (s *terminal) transfer(f frame) error {
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	if f.Type == "file-upload" {
		valid := validTransfer(f)
		if err := s.ws.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			return errors.Join(errSession, err)
		}
		defer func() { _ = s.ws.SetReadDeadline(time.Time{}) }()
		var content bytes.Buffer
		for {
			kind, b, err := s.ws.ReadMessage()
			if err != nil {
				return errors.Join(errSession, err)
			}
			if kind == websocket.BinaryMessage {
				// Drain rejected uploads through the end marker. Their bytes
				// must never be forwarded to shell stdin.
				if !valid || int64(content.Len()+len(b)) > f.Size {
					valid = false
					continue
				}
				content.Write(b)
				continue
			}
			var end frame
			if json.Unmarshal(b, &end) != nil {
				return errSession
			}
			if end.Type == "resize" {
				continue
			}
			if end.Type != "file-upload-end" {
				return errSession
			}
			if !valid || int64(content.Len()) != f.Size {
				return ErrInvalid
			}
			break
		}
		if err := s.check(ctx); err != nil {
			return errors.Join(errSession, err)
		}
		return s.execute(ctx, s.target, []string{"sh", "-c", `cat > "$1"`, "upload", f.Path}, remotecommand.StreamOptions{Stdin: &content, Stdout: io.Discard, Stderr: io.Discard})
	}
	if !validTransfer(f) {
		return ErrInvalid
	}
	if err := s.check(ctx); err != nil {
		return errors.Join(errSession, err)
	}
	var dst limitedBuffer
	if err := s.execute(ctx, s.target, []string{"cat", f.Path}, remotecommand.StreamOptions{Stdout: &dst, Stderr: io.Discard}); err != nil {
		return err
	}
	if dst.overflow {
		return ErrInvalid
	}
	// Keep shell output outside the browser's binary download interval.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.control(map[string]any{"type": "file-download-start", "size": dst.data.Len(), "name": path.Base(f.Path)}); err != nil {
		return err
	}
	for dst.data.Len() > 0 {
		if err := s.send(websocket.BinaryMessage, dst.data.Next(32<<10)); err != nil {
			return err
		}
	}
	return s.control(map[string]any{"type": "file-download-end"})
}

func (s *terminal) read(stdin *io.PipeWriter) error {
	for {
		kind, b, err := s.ws.ReadMessage()
		if err != nil {
			return err
		}
		if kind == websocket.BinaryMessage {
			if _, err = stdin.Write(b); err != nil {
				return err
			}
			continue
		}
		var f frame
		if json.Unmarshal(b, &f) != nil {
			continue
		}
		switch f.Type {
		case "resize":
			if f.Rows > 0 && f.Cols > 0 {
				select {
				case s.sizes <- remotecommand.TerminalSize{Width: f.Cols, Height: f.Rows}:
				case <-s.ctx.Done():
					return s.ctx.Err()
				}
			}
		case "file-upload", "file-download":
			err := s.transfer(f)
			msg := map[string]any{"type": "file-transfer-done", "success": err == nil}
			if err != nil {
				msg["error"] = "file transfer failed"
			}
			s.mu.Lock()
			writeErr := s.control(msg)
			s.mu.Unlock()
			if writeErr != nil || errors.Is(err, errSession) || errors.Is(err, ErrConflict) || apierrors.IsNotFound(err) {
				return errors.Join(err, writeErr)
			}
		}
	}
}

func probeSession(ctx context.Context, check func(context.Context) error) error {
	for attempt := 0; ; attempt++ {
		probe, stop := context.WithTimeout(ctx, 5*time.Second)
		err := check(probe)
		stop()
		if err == nil || attempt > 0 || ctx.Err() != nil || errors.Is(err, ErrConflict) {
			return err
		}
		var network *net.OpError
		var status apierrors.APIStatus
		transient := errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) || (errors.As(err, &status) && status.Status().Code >= 500)
		if !transient {
			return err
		}
		log.FromContext(ctx).Info("retrying transient terminal revalidation failure")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Terminal serves one browser session. Cancellation stops both directions;
// each file operation independently revalidates the same target and profile.
func (c *Client) Terminal(parent context.Context, shutdown <-chan struct{}, ws *websocket.Conn, t Target, command string, check func(context.Context) error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s := terminal{ctx: ctx, ws: ws, sizes: make(chan remotecommand.TerminalSize, 8), execute: c.execute, target: t, check: check}
	ws.SetReadLimit(1 << 20)
	r, w := io.Pipe()
	var wg sync.WaitGroup
	wg.Go(func() { defer cancel(); _ = s.read(w) })
	wg.Go(func() {
		defer cancel()
		err := check(ctx)
		if err == nil {
			err = c.execute(ctx, t, []string{command}, remotecommand.StreamOptions{Stdin: r, Stdout: &s, Tty: true, TerminalSizeQueue: &s})
		}
		if err != nil && ctx.Err() == nil {
			s.mu.Lock()
			_ = s.control(map[string]any{"type": "error", "message": "terminal unavailable"})
			s.mu.Unlock()
		}
	})
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		select {
		case <-shutdown:
			cancel()
		case <-ctx.Done():
		case <-tick.C:
			if probeSession(ctx, check) != nil {
				cancel()
			}
		}
	}
	_ = ws.Close()
	_ = r.Close()
	_ = w.Close()
	wg.Wait()
}
