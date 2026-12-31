package server

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/gorilla/websocket"
)

// Kubernetes single-port WebSocket forwarding uses channel 0 for data and
// channel 1 for errors. Both open with the little-endian port number.
func (r guestPodRoute) portForward(ctx context.Context, port string) (net.Conn, error) {
	const protocol = "v4.channel.k8s.io"
	dialer := websocket.Dialer{NetDialContext: r.dial, Subprotocols: []string{protocol}}
	ws, _, err := dialer.DialContext(ctx, "ws://"+agentLocalAPI+r.podPath()+"/portforward?ports="+port, nil)
	if err != nil {
		return nil, fmt.Errorf("open workload SSH port: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	expected, err := strconv.ParseUint(port, 10, 16)
	if err == nil && ws.Subprotocol() == protocol {
		opened := [2]bool{}
		for range opened {
			var frame [3]byte
			var kind int
			var reader io.Reader
			kind, reader, err = ws.NextReader()
			if err != nil {
				break
			}
			if _, err = io.ReadFull(reader, frame[:]); err != nil {
				break
			}
			if kind != websocket.BinaryMessage || frame[0] > 1 || opened[frame[0]] || uint64(binary.LittleEndian.Uint16(frame[1:])) != expected {
				err = errors.New("unexpected workload port response")
				break
			}
			opened[frame[0]] = true
		}
	} else {
		err = errors.New("unavailable workload port protocol")
	}
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		_ = ws.Close()
		return nil, err
	}
	return &guestPortConn{Conn: ws.UnderlyingConn(), ws: ws}, nil
}

type guestPortConn struct {
	net.Conn
	ws     *websocket.Conn
	reader io.Reader
}

func (c *guestPortConn) Read(p []byte) (int, error) {
	for {
		if c.reader != nil {
			n, err := c.reader.Read(p)
			if err != io.EOF {
				return n, err
			}
			c.reader = nil
			if n > 0 {
				return n, nil
			}
		}
		kind, reader, err := c.ws.NextReader()
		if err != nil {
			return 0, err
		}
		var channel [1]byte
		if _, err := io.ReadFull(reader, channel[:]); err != nil {
			return 0, err
		}
		if kind != websocket.BinaryMessage || channel[0] != 0 {
			return 0, errors.New("workload port stream closed")
		}
		c.reader = reader
	}
}

func (c *guestPortConn) Write(p []byte) (int, error) {
	frame := make([]byte, len(p)+1)
	copy(frame[1:], p)
	if err := c.ws.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *guestPortConn) Close() error { return c.ws.Close() }
