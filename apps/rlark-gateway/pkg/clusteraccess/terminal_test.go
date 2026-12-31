package clusteraccess

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"
)

func TestPeriodicProbeRetry(t *testing.T) {
	for _, tc := range []struct {
		first, second error
		calls         int
		want          error
	}{
		{context.DeadlineExceeded, nil, 2, nil},
		{apierrors.NewServiceUnavailable("busy"), ErrConflict, 2, ErrConflict},
		{context.DeadlineExceeded, context.DeadlineExceeded, 2, context.DeadlineExceeded},
		{ErrConflict, nil, 1, ErrConflict},
		{context.Canceled, nil, 1, context.Canceled},
	} {
		calls := 0
		err := probeSession(t.Context(), func(context.Context) error {
			calls++
			if calls == 1 {
				return tc.first
			}
			return tc.second
		})
		if calls != tc.calls || !errors.Is(err, tc.want) {
			t.Fatalf("first %v: calls=%d err=%v", tc.first, calls, err)
		}
	}
}

func TestTerminalTransferRecovery(t *testing.T) {
	var upgrade websocket.Upgrader
	input := make(chan string, 1)
	uploads := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		s := terminal{ctx: r.Context(), ws: ws, check: func(context.Context) error { return nil }, execute: func(_ context.Context, _ Target, cmd []string, opts remotecommand.StreamOptions) error {
			if cmd[0] == "cat" {
				return errors.New("file not found")
			}
			b, err := io.ReadAll(opts.Stdin)
			uploads <- cmd[len(cmd)-1] + ":" + string(b)
			return err
		}}
		reader, writer := io.Pipe()
		go func() { _ = s.read(writer); _ = writer.Close() }()
		b, _ := io.ReadAll(reader)
		input <- string(b)
	}))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Close() }()
	if err = ws.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	send := func(kind int, b string) {
		t.Helper()
		if err := ws.WriteMessage(kind, []byte(b)); err != nil {
			t.Fatal(err)
		}
	}
	done := func(want bool) {
		t.Helper()
		var msg struct {
			Type    string
			Success bool
		}
		if err := ws.ReadJSON(&msg); err != nil || msg.Type != "file-transfer-done" || msg.Success != want {
			t.Fatalf("response %+v, %v", msg, err)
		}
	}
	for _, name := range []string{"./../bad", "./file.txt"} {
		if err := ws.WriteJSON(map[string]any{"type": "file-upload", "path": name, "size": 4}); err != nil {
			t.Fatal(err)
		}
		send(websocket.BinaryMessage, "data")
		send(websocket.TextMessage, `{"type":"file-upload-end"}`)
		done(name == "./file.txt")
	}
	send(websocket.TextMessage, `{"type":"file-download","path":"/missing"}`)
	done(false)
	send(websocket.BinaryMessage, "shell input")
	_ = ws.Close()
	select {
	case got := <-input:
		if got != "shell input" {
			t.Fatalf("stdin=%q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminal stalled")
	}
	if len(uploads) != 1 || <-uploads != "./file.txt:data" {
		t.Fatal("unexpected upload target or content")
	}
}
