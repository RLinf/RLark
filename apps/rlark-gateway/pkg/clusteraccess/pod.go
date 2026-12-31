package clusteraccess

import (
	"context"
	"io"

	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
)

// Target is constructed from the authorized management objects, never a URL.
type Target struct{ Namespace, Name, UID, TaskName, TaskNamespace, TaskUID, Container string }

// Verify compares the reported instance with the live data-plane object.
func (c *Client) Verify(ctx context.Context, t Target) error {
	if t.UID == "" || t.TaskUID == "" || t.Namespace == "" || t.Name == "" || t.Container == "" {
		return ErrConflict
	}
	p, err := c.api.CoreV1().Pods(t.Namespace).Get(ctx, t.Name, meta.GetOptions{})
	if err != nil {
		return err
	}
	if string(p.UID) != t.UID || p.DeletionTimestamp != nil || p.Annotations["rlark.io/management-task-uid"] != t.TaskUID || p.Annotations["rlark.io/management-task-name"] != t.TaskName || p.Annotations["rlark.io/management-task-namespace"] != t.TaskNamespace {
		return ErrConflict
	}
	for _, container := range p.Spec.Containers {
		if container.Name == t.Container {
			return nil
		}
	}
	return ErrConflict
}

// Logs opens a bounded-tail log stream for a verified Pod.
func (c *Client) Logs(ctx context.Context, t Target) (io.ReadCloser, error) {
	return c.LogsWithTimestamps(ctx, t, false)
}

// LogsWithTimestamps optionally requests Kubernetes timestamps for windowed reads.
func (c *Client) LogsWithTimestamps(ctx context.Context, t Target, timestamps bool) (io.ReadCloser, error) {
	if err := c.Verify(ctx, t); err != nil {
		return nil, err
	}
	n := int64(1000)
	return c.api.CoreV1().Pods(t.Namespace).GetLogs(t.Name, &core.PodLogOptions{Container: t.Container, TailLines: &n, Timestamps: timestamps}).Stream(ctx)
}

func (c *Client) execute(ctx context.Context, t Target, argv []string, streams remotecommand.StreamOptions) error {
	if err := c.Verify(ctx, t); err != nil {
		return err
	}
	req := c.api.CoreV1().RESTClient().Post().Namespace(t.Namespace).Resource("pods").Name(t.Name).SubResource("exec").VersionedParams(&core.PodExecOptions{Command: argv, Container: t.Container, Stdin: streams.Stdin != nil, Stdout: streams.Stdout != nil, Stderr: streams.Stderr != nil, TTY: streams.Tty}, scheme.ParameterCodec)
	rt, upgrade, err := spdy.RoundTripperFor(c.cfg)
	if err != nil {
		return err
	}
	executor, err := remotecommand.NewSPDYExecutorRejectRedirects(rt, upgrade, "POST", req.URL())
	if err != nil {
		return err
	}
	return executor.StreamWithContext(ctx, streams)
}
