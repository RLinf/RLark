package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/charmbracelet/ssh"
	"github.com/rlinf/rlark/apps/rlark/pkg/jumper"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// JumperStub implements jumper.TargetResolver and jumper.TerminalDialer for the
// SSH bastion host. It is created per SSH session and bridges the SSH pty's I/O
// with the jumper.Terminal I/O bridge.
//
// JumperStub is passed to jumper.Serve which handles the target selection menu
// and terminal session loop. The SSH pty's stdin/stdout and resize channel are
// translated and passed to the jumper package.
type JumperStub struct {
	s    *Server
	sess ssh.Session

	// User is the authenticated SSH username from the session.
	User string
	// Meta holds certificate metadata extracted from the SSH certificate.
	Meta map[string]string
}

// NewJumperStub creates a new JumperStub for the given SSH session.
func NewJumperStub(s *Server, sess ssh.Session, user string, meta map[string]string) *JumperStub {
	return &JumperStub{
		s:    s,
		sess: sess,
		User: user,
		Meta: meta,
	}
}

// JumperAvailable permits an interactive terminal for authenticated guests.
func (j *JumperStub) JumperAvailable() bool {
	_, err := guestTenant(j.Meta)
	return err == nil
}

func (j *JumperStub) Resolve(ctx context.Context) ([]jumper.Target, error) {
	id, err := guestTenant(j.Meta)
	if err != nil {
		return nil, err
	}
	pods, err := j.s.podLister.List(labels.SelectorFromSet(labels.Set{tenant.IDLabel: id}))
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	targets := make([]jumper.Target, 0, len(pods))
	for _, pod := range pods {
		agentID, err := j.s.guestPodOwner(ctx, id, pod, j.Meta, "")
		if errors.Is(err, errGuestPodUnavailable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		targets = append(targets, jumper.Target{
			ID: pod.Namespace + "/" + pod.Name, Name: pod.Spec.TaskNamespace + "/" + pod.Spec.TaskName,
			Info: fmt.Sprintf("Pod(%s/%s) in %s", pod.Spec.PodNamespace, pod.Spec.PodName, agentID),
		})
	}
	sort.Slice(targets, func(i, k int) bool {
		if targets[i].Name == targets[k].Name {
			return targets[i].ID < targets[k].ID
		}
		return targets[i].Name < targets[k].Name
	})
	return targets, nil
}

func (j *JumperStub) Dial(ctx context.Context, target jumper.Target) (jumper.Terminal, error) {
	id, err := guestTenant(j.Meta)
	if err != nil {
		return nil, err
	}
	ns, name, ok := strings.Cut(target.ID, "/")
	if !ok || !validPodLocator(ns, name) {
		return nil, errGuestPodUnavailable
	}
	// The menu can be stale. Re-read the Pod and its owning Task on selection.
	pod, err := j.s.rlarkClient.RlinfV1alpha1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	agentID, err := j.s.guestPodOwner(ctx, id, pod, j.Meta, "")
	if err != nil {
		return nil, err
	}
	route, err := j.s.guestRoute(ctx, agentID, pod)
	if err != nil {
		return nil, err
	}
	if _, err = j.s.guestPodOwner(ctx, id, pod, j.Meta, ""); err != nil {
		return nil, err
	}
	return route.terminal(ctx, id)
}

// Serve handles the SSH bastion host session. It bridges the SSH pty resize
// events into jumper.Window events, delegates to jumper.Serve for the target
// selection menu and terminal I/O loop, and blocks until the session ends.
//
// When a real pty is allocated, I/O goes through pty.Slave (an *os.File) so
// the jumper can use select() for interruptible reads and set raw mode on the
// fd. When the pty is emulated (no slave device), I/O goes through the SSH
// session channel directly.
func (j *JumperStub) Serve(ctx context.Context, pty ssh.Pty, sizeCh <-chan ssh.Window) {
	logger := log.GetLogger()
	resizeCh := make(chan jumper.Window, 1)
	go func() {
		defer close(resizeCh)
		for w := range sizeCh {
			resizeCh <- jumper.Window{Width: w.Width, Height: w.Height}
		}
	}()

	var stdin io.Reader = pty.Slave
	var stdout io.Writer = pty.Slave
	if j.sess.EmulatedPty() {
		stdin = j.sess
		stdout = j.sess
	}
	if err := jumper.Serve(ctx, j, j, stdin, stdout, resizeCh); err != nil {
		logger.Error(err, "bastion session ended with error")
	}
}
