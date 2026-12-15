package pod

import (
	"bytes"
	"context"
	"fmt"
	"net/url"

	corev1 "k8s.io/api/core/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

func execContainerSignal(ctx context.Context, config *rest.Config, pod *corev1.Pod, container string, newExecutor func(*rest.Config, string, *url.URL) (remotecommand.Executor, error)) error {
	if config == nil {
		return fmt.Errorf("local Kubernetes config is required to signal containers")
	}
	kube, err := coreclient.NewForConfig(config)
	if err != nil {
		return err
	}
	request := kube.RESTClient().Post().
		Resource("pods").Namespace(pod.Namespace).Name(pod.Name).SubResource("exec").
		Param("container", container).
		Param("command", "sh").Param("command", "-c").Param("command", "kill -TERM 1").
		Param("stdin", "false").Param("stdout", "false").Param("stderr", "true").Param("tty", "false")
	executor, err := newExecutor(config, "POST", request.URL())
	if err != nil {
		return fmt.Errorf("create container signal executor: %w", err)
	}
	var stderr bytes.Buffer
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stderr: &stderr}); err != nil {
		return fmt.Errorf("exec SIGTERM: %w (stderr: %s)", err, stderr.String())
	}
	return nil
}
