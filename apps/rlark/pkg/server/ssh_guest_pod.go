package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/gorilla/websocket"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/jumper"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/remotedialer"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	gossh "golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
)

// sshGuestTenantKey is written by Server after a registered key is authenticated.
// Issued SSH guest certificates have no business tenant claim and select default.
const sshGuestTenantKey = "ssh-guest-tenant-id"
const sshGuestFingerprintKey = "ssh-guest-public-key-fingerprint"

var errGuestPodUnavailable = errors.New("workload unavailable")

func guestTenant(meta map[string]string) (string, error) {
	if meta[apis.MetaCertRole] != security.ProfileSSHGuest || meta[apis.MetaUserID] == "" {
		return "", errGuestPodUnavailable
	}
	id, qualified := meta[sshGuestTenantKey]
	if !qualified {
		return tenant.DefaultID, nil
	}
	if !tenant.ValidID(id) {
		return "", errGuestPodUnavailable
	}
	return id, nil
}

func validPodLocator(ns, name string) bool {
	return len(validation.IsDNS1123Label(ns)) == 0 && len(validation.IsDNS1123Subdomain(name)) == 0
}

// A Pod report is owned by a management Task incarnation. Agent writes the
// report after proving the native workload lineage. Do not infer ownership
// from its name, IP, namespace or a caller's requested destination.
func (s *Server) guestPodOwner(ctx context.Context, tenantID string, pod *rlark.Pod, meta map[string]string, port string) (string, error) {
	workloadNS, err := tenant.WorkloadNamespace(tenantID)
	agentID, scoped := strings.CutPrefix(pod.Namespace, apis.RLarkAgentNamespacePrefix)
	if err != nil || !scoped || apis.ValidateAgentID(agentID) != nil ||
		pod.DeletionTimestamp != nil || pod.Status.Phase != rlark.PodPhaseRunning ||
		pod.Labels[tenant.IDLabel] != tenantID || pod.Spec.PodNamespace != workloadNS ||
		pod.Spec.TaskNamespace != pod.Namespace || !validPodLocator(workloadNS, pod.Spec.PodName) ||
		pod.Labels[rlark.PodLabelAgentScope] != pod.Namespace ||
		pod.Name == "" || pod.Labels[rlark.PodLabelLocalPodUID] != pod.Name {
		return "", errGuestPodUnavailable
	}
	ref := metav1.GetControllerOf(pod)
	if ref == nil || ref.Kind != "Task" || ref.APIVersion != rlark.GroupVersion.String() ||
		ref.Name != pod.Spec.TaskName || ref.UID == "" || string(ref.UID) != pod.Labels[rlark.PodLabelTaskUID] {
		return "", errGuestPodUnavailable
	}
	task, err := s.rlarkClient.RlinfV1alpha1().Tasks(pod.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", errGuestPodUnavailable
	}
	if err != nil {
		return "", fmt.Errorf("read workload owner: %w", err)
	}
	if task.DeletionTimestamp != nil || task.UID != ref.UID || tenant.IDOf(task) != tenantID {
		return "", errGuestPodUnavailable
	}
	if _, registered := meta[sshGuestTenantKey]; registered {
		if err := s.authorizePod(ctx, tenantID, meta, task, pod, port); err != nil {
			return "", errGuestPodUnavailable
		}
	} else if port != "" && port != "22" && port != "2222" {
		// Independently issued guest certificates retain their legacy scope.
		return "", errGuestPodUnavailable
	}
	return agentID, nil
}

// managedSSHPort decodes the same built-in Task declaration as the Agent.
// Suspended, ambiguous, stale or unsupported workload declarations fail closed.
func managedSSHPort(task *rlark.Task) (string, error) {
	if task.Spec.Suspended || task.Status.ObservedGeneration != task.Generation || task.Spec.Runtime.Kind != rlark.RuntimeKindKubernetes || task.Spec.Workload.Kind != taskapi.WorkloadTypeRay || task.Spec.Workload.Version != taskapi.WorkloadVersionRayV1 {
		return "", errGuestPodUnavailable
	}
	var port string
	for _, env := range task.Spec.Environments {
		if env.Type != taskapi.EnvironmentTypeSSH {
			continue
		}
		if port != "" || env.Version != taskapi.EnvironmentVersionSSHV1 {
			return "", errGuestPodUnavailable
		}
		params, err := taskapi.DecodeParametersStrict[taskapi.SSHEnvironmentParametersV1](env.Parameters)
		if err != nil || params.Port < 0 || params.Port > 65535 {
			return "", errGuestPodUnavailable
		}
		if params.Port == 0 {
			params.Port = 22
		}
		port = strconv.Itoa(int(params.Port))
	}
	if port == "" {
		return "", errGuestPodUnavailable
	}
	return port, nil
}

// currentSSHKey binds a new channel to the exact credential that completed
// the handshake. A copied login name or a replacement key cannot inherit it.
func (s *Server) currentSSHKey(ctx context.Context, meta map[string]string) (*security.Key, error) {
	scope, id := meta[sshGuestTenantKey], meta[apis.MetaUserKeyID]
	if !tenant.ValidID(scope) || s.securityKeys == nil || id == "" || meta[sshGuestFingerprintKey] == "" {
		return nil, errGuestPodUnavailable
	}
	k, err := s.securityKeys.GetPublicKey(ctx, scope, id)
	if err != nil || k == nil || k.TenantID != scope || k.ID != id || k.LoginName != meta[apis.MetaUserID] || k.Status.Fingerprint != meta[sshGuestFingerprintKey] {
		return nil, errGuestPodUnavailable
	}
	return k, nil
}

func (s *Server) authorizePod(ctx context.Context, scope string, meta map[string]string, task *rlark.Task, pod *rlark.Pod, port string) (err error) {
	operation := "unclassified"
	defer func() {
		log.FromContext(ctx).Info("SSH target authorization audit", "tenant", scope, "keyID", meta[apis.MetaUserKeyID], "podUID", pod.Name, "port", port, "operation", operation, "allowed", err == nil)
	}()
	if scope != meta[sshGuestTenantKey] || tenant.IDOf(task) != scope {
		return errGuestPodUnavailable
	}
	sshPort, err := managedSSHPort(task)
	if err != nil {
		return err
	}
	login := port == "" || port == sshPort
	operation = "forward"
	if login {
		operation = "login"
	}
	k, err := s.currentSSHKey(ctx, meta)
	if err != nil {
		return errGuestPodUnavailable
	}
	// Recompute the reserved label exclusively from the verified parent.
	// Kubernetes exec bypasses Worker sshd, so it also requires an exact key.
	target := maps.Clone(pod.Labels)
	delete(target, security.AuthorizedKeyLabel)
	if taskAllowsTerminalKey(task, k.Status.Fingerprint) {
		target[security.AuthorizedKeyLabel] = "true"
	} else if port == "" {
		return errGuestPodUnavailable
	}
	if !k.AccessPolicy.Allows(login, target) {
		return errGuestPodUnavailable
	}
	return nil
}

func taskAllowsTerminalKey(task *rlark.Task, fingerprint string) bool {
	for _, env := range task.Spec.Environments {
		if env.Type != taskapi.EnvironmentTypeSSH || env.Version != taskapi.EnvironmentVersionSSHV1 {
			continue
		}
		var params taskapi.SSHEnvironmentParametersV1
		if json.Unmarshal(env.Parameters.Raw, &params) != nil {
			return false
		}
		for _, entry := range params.AuthorizedKeys {
			for _, line := range strings.Split(entry, "\n") {
				key, _, options, rest, err := gossh.ParseAuthorizedKey([]byte(line))
				if err == nil && len(options) == 0 && len(rest) == 0 && gossh.FingerprintSHA256(key) == fingerprint {
					return true
				}
			}
		}
	}
	return false
}

type guestPodRoute struct {
	pod  *rlark.Pod
	dial remotedialer.Dialer
}

const agentLocalAPI = "0.0.0.0:1"

// Bind both native Pod checks and the stream to one session so a reconnect cannot splice them.
func (s *Server) guestRoute(ctx context.Context, agentID string, pod *rlark.Pod) (guestPodRoute, error) {
	dial, err := s.waitForClusterAgent(ctx, agentID)
	if err != nil {
		return guestPodRoute{}, fmt.Errorf("wait for workload Cluster Agent: %w", err)
	}
	local := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != agentLocalAPI {
			return nil, errGuestPodUnavailable
		}
		return dial(ctx, network, addr)
	}
	return guestPodRoute{pod: pod, dial: local}, nil
}

func (r guestPodRoute) podPath() string {
	return "/api/kubernetes/api/v1/namespaces/" + r.pod.Spec.PodNamespace + "/pods/" + r.pod.Spec.PodName
}

// Verify the current native Pod immediately before opening its namespaced
// subresource. The Agent's local API is internal and its URL never comes from SSH.
func (r guestPodRoute) verifyNative(ctx context.Context, tenantID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+agentLocalAPI+r.podPath(), nil)
	if err != nil {
		return err
	}
	transport := &http.Transport{DialContext: r.dial, DisableKeepAlives: true}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("read native workload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errGuestPodUnavailable
	}
	var native corev1.Pod
	if err := json.NewDecoder(resp.Body).Decode(&native); err != nil {
		return fmt.Errorf("read native workload identity: %w", err)
	}
	if native.Name != r.pod.Spec.PodName || native.Namespace != r.pod.Spec.PodNamespace ||
		string(native.UID) != r.pod.Name || native.Labels[tenant.IDLabel] != tenantID ||
		native.DeletionTimestamp != nil || native.Status.Phase != corev1.PodRunning || native.Spec.HostNetwork {
		return errGuestPodUnavailable
	}
	return nil
}

func (r guestPodRoute) terminal(ctx context.Context, tenantID string) (jumper.Terminal, error) {
	if err := r.verifyNative(ctx, tenantID); err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{NetDialContext: r.dial}
	ws, _, err := dialer.DialContext(ctx, "ws://"+agentLocalAPI+"/api/terminal/"+r.pod.Spec.PodNamespace+"/"+r.pod.Spec.PodName, nil)
	if err != nil {
		return nil, fmt.Errorf("open workload terminal: %w", err)
	}
	// Exec and portforward take a namespaced name, without a UID precondition.
	// Recheck the native instance after the stream is bound, before exposing it.
	if err := r.verifyNative(ctx, tenantID); err != nil {
		_ = ws.Close()
		return nil, err
	}
	return jumper.NewWSTerminalFromConn(ws), nil
}

func (s *Server) guestForward(ctx context.Context, meta map[string]string, host, port string) (remotedialer.Dialer, string, error) {
	tenantID, err := guestTenant(meta)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 || strconv.FormatUint(n, 10) != port || net.ParseIP(host) != nil ||
		len(validation.IsDNS1123Subdomain(host)) != 0 || strings.HasSuffix(host, ".agent") || strings.HasSuffix(host, ".agent-node") {
		return nil, "", errGuestPodUnavailable
	}
	// Native names may repeat across clusters. The UID-named Pod reports retain
	// the exact native name even when it exceeds the Kubernetes label size.
	selector := labels.SelectorFromSet(labels.Set{tenant.IDLabel: tenantID, rlark.PodLabelLocalPodName: utils.ParentLabelValue(host)})
	candidates, err := s.rlarkClient.RlinfV1alpha1().Pods("").List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return nil, "", fmt.Errorf("read workload targets: %w", err)
	}
	var target *rlark.Pod
	var targetAgent string
	for i := range candidates.Items {
		pod := &candidates.Items[i]
		if pod.Spec.PodName != host {
			continue
		}
		agentID, err := s.guestPodOwner(ctx, tenantID, pod, meta, port)
		if errors.Is(err, errGuestPodUnavailable) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		if target != nil {
			return nil, "", errGuestPodUnavailable
		}
		target, targetAgent = pod, agentID
	}
	if target == nil {
		return nil, "", errGuestPodUnavailable
	}
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		route, err := s.guestRoute(ctx, targetAgent, target)
		if err != nil {
			return nil, err
		}
		if err := route.verifyNative(ctx, tenantID); err != nil {
			return nil, err
		}
		if _, err = s.guestPodOwner(ctx, tenantID, target, meta, port); err != nil {
			return nil, err
		}
		stream, err := route.portForward(ctx, port)
		if err != nil {
			return nil, err
		}
		if err := route.verifyNative(ctx, tenantID); err != nil {
			_ = stream.Close()
			return nil, err
		}
		return stream, nil
	}, net.JoinHostPort(host, port), nil
}
