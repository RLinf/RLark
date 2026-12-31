package agent

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/version"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type localNodeLabelState struct {
	Version   int               `json:"version"`
	ClusterID string            `json:"clusterID"`
	TenantID  string            `json:"tenantID"`
	NodeID    string            `json:"nodeID"`
	UID       string            `json:"uid"`
	Labels    map[string]string `json:"labels"`
}

func maintainLocalNodeLabels(dir string, identity apis.NodeServiceIdentity, desired apis.NodeDesired) (map[string]string, *v1alpha1.NodeLabelsStatus) {
	return maintainLocalNodeLabelsAt(dir, identity, desired, time.Now())
}

func maintainLocalNodeLabelsAt(dir string, identity apis.NodeServiceIdentity, desired apis.NodeDesired, now time.Time) (map[string]string, *v1alpha1.NodeLabelsStatus) {
	status := &v1alpha1.NodeLabelsStatus{ObservedGeneration: desired.Generation, DesiredRevision: v1alpha1.NodeLabelsRevision(desired.NodeLabels), ObservedAt: metav1.NewTime(now), State: v1alpha1.NodeLabelsFailed, Reason: "LocalStateUnavailable"}
	path := filepath.Join(dir, "node-labels.json")
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0600) {
		status.Reason = "LocalStatePermissionsInvalid"
		return nil, status
	}
	state := localNodeLabelState{}
	data, err := readNodeState(path)
	if err == nil {
		if json.Unmarshal(data, &state) != nil || state.Version != 1 || state.ClusterID != identity.ClusterID || state.TenantID != identity.TenantID || state.NodeID != identity.NodeID || state.UID != desired.UID || state.Labels == nil || v1alpha1.ValidateNodeLabels(state.Labels) != nil {
			status.State, status.Reason = v1alpha1.NodeLabelsConflict, "LocalStateIdentityConflict"
			return nil, status
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status
	}
	if err := v1alpha1.ValidateNodeLabels(desired.NodeLabels); err != nil {
		status.State, status.Reason = v1alpha1.NodeLabelsConflict, "InvalidNodeLabels"
		return maps.Clone(state.Labels), status
	}
	labels := maps.Clone(desired.NodeLabels)
	if labels == nil {
		labels = map[string]string{}
	}
	next := localNodeLabelState{Version: 1, ClusterID: identity.ClusterID, TenantID: identity.TenantID, NodeID: identity.NodeID, UID: desired.UID, Labels: labels}
	if state.UID != desired.UID || !maps.Equal(state.Labels, labels) {
		data, err = json.Marshal(next)
		if err == nil && len(data) > 64<<10 {
			err = fmt.Errorf("node state exceeds write budget")
		}
		if err == nil {
			err = writeNodeState(dir, path, data)
		}
		if err != nil {
			return maps.Clone(state.Labels), status
		}
	}
	status.State, status.Reason, status.AppliedRevision = v1alpha1.NodeLabelsApplied, "LabelsApplied", status.DesiredRevision
	return labels, status
}

func writeNodeState(dir, path string, data []byte) error {
	f, err := os.CreateTemp(dir, ".node-state-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // Temporary files are never authoritative state.
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func (a *Agent) probeNodeBackend(ctx context.Context) v1alpha1.NodeBackendObservation {
	observation := v1alpha1.NodeBackendObservation{Type: a.config.RuntimeKind(), State: "NotConfigured", Reason: "BackendNotConfigured"}
	if a.config.DockerEndpoint == "" {
		return observation
	}
	endpoint, _ := url.Parse(a.config.DockerEndpoint)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", endpoint.Path)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/version", nil)
	response, err := client.Do(request)
	observation.State, observation.Reason = "Unavailable", "BackendProbeFailed"
	if err != nil {
		return observation
	}
	defer func() { _ = response.Body.Close() }()
	var version struct{ Version string }
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&version) != nil || version.Version == "" || len(version.Version) > 128 {
		return observation
	}
	observation.State, observation.Reason, observation.Version = "Available", "BackendReachable", version.Version
	return observation
}

type nodeServiceHTTPError struct {
	Code   int
	Reason string
}

func (e *nodeServiceHTTPError) Error() string {
	return fmt.Sprintf("node service returned HTTP %d (%s)", e.Code, e.Reason)
}

func (a *Agent) nodeServiceRequest(ctx context.Context, method, route, session string, body, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint := a.serverClient.BuildURL(apis.NodeServicePath + route)
	if route == "/universalpods" && method == http.MethodGet {
		endpoint = a.serverClient.BuildURLWithQuery(url.Values{"view": {"references"}}, apis.NodeServicePath+route)
	}
	resp, err := a.serverClient.DoRequestWithObject(ctx, method, endpoint, body, func(r *http.Request) {
		if session != "" {
			r.Header.Set(apis.NodeSessionHeader, session)
		}
	})
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&failure)
		reason := "NodeRequestRejected"
		switch failure.Error {
		case "NodeCredentialExpired", "client certificate revoked":
			reason = "NodeCredentialDenied"
		case "NodePublicationConflict", "NodeSessionConflict", "NodeIdentityConflict", "NodeInstanceConflict", "ClusterScopeUnavailable", "NodeRegistrationUnavailable", "NodeSessionExpired", "NodeObservationConflict":
			reason = failure.Error
		}
		return &nodeServiceHTTPError{Code: resp.StatusCode, Reason: reason}
	}
	if into != nil {
		limit := int64(256 << 10)
		switch into.(type) {
		case *apis.UniversalPodTargets, *v1alpha1.UniversalPod:
			limit = 4 << 20 // Multiple replicas or a large individual template.
		}
		return json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(into)
	}
	return nil
}

func (a *Agent) runNodeService(ctx context.Context) (resultErr error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if runtime.GOOS != "linux" {
		return fmt.Errorf("node services currently require Linux")
	}
	pair, err := tls.LoadX509KeyPair(a.config.ClientConfig.ClientCertPath, a.config.ClientConfig.ClientKeyPath)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	meta, valid := cert.GetX509CertMeta(leaf)
	if !valid {
		return fmt.Errorf("node certificate has no identity metadata")
	}
	identity, err := apis.NodeIdentityFromMetadata(meta)
	if err != nil || identity.Runtime != a.config.RuntimeKind() {
		return fmt.Errorf("node-service certificate identity does not match configured runtime")
	}
	if err := os.MkdirAll(a.config.NodeStateDir, 0700); err != nil {
		return fmt.Errorf("prepare node state: %w", err)
	}
	info, err := os.Lstat(a.config.NodeStateDir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return fmt.Errorf("node-state-dir must be a private 0700 directory")
	}
	unlock, err := lockNodeState(a.config.NodeStateDir)
	if err != nil {
		return err
	}
	defer unlock()
	var execute func(context.Context, string, apis.NodeDesired) error
	if a.config.DockerExecutionEnabled {
		var closeExecution func()
		execute, closeExecution, err = a.newDockerExecution(identity)
		if err != nil {
			return err
		}
		defer closeExecution()
	}
	if a.config.MetricsBindAddress != "0" {
		listener, err := net.Listen("tcp", a.config.MetricsBindAddress)
		if err != nil {
			return fmt.Errorf("listen node service health: %w", err)
		}
		healthServer := &http.Server{Handler: a.nodeServiceHealthRouter(), ReadHeaderTimeout: 5 * time.Second}
		healthDone := make(chan error, 1)
		go func() { healthDone <- healthServer.Serve(listener); cancel() }()
		defer func() {
			shutdown, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			_ = healthServer.Shutdown(shutdown)
			_ = healthServer.Close()
			serveErr := <-healthDone
			if resultErr == nil && serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				resultErr = fmt.Errorf("node service health server: %w", serveErr)
			}
		}()
	}
	return runNodeServiceLoop(ctx, nodeServiceDependencies{
		execute: execute,
		request: a.nodeServiceRequest,
		labels: func(desired apis.NodeDesired) (map[string]string, *v1alpha1.NodeLabelsStatus) {
			return maintainLocalNodeLabels(a.config.NodeStateDir, identity, desired)
		},
		annotations: func(desired apis.NodeDesired) (map[string]string, *v1alpha1.NodeAnnotationsStatus) {
			return maintainLocalNodeAnnotationsAt(a.config.NodeStateDir, identity, desired, time.Now())
		},
		backend:     a.probeNodeBackend,
		ready:       a.ready.Store,
		newInstance: newNodeInstance,
		wait:        waitNodeService,
		jitter:      mathrand.Float64,
		service:     v1alpha1.NodeAgentService{Healthy: true, Reason: "ManagementServiceRunning", ExecutionReason: "ExecutionProviderNotConfigured", Version: version.Version, OS: runtime.GOOS, Architecture: runtime.GOARCH},
	})
}

type nodeServiceDependencies struct {
	execute     func(context.Context, string, apis.NodeDesired) error
	request     func(context.Context, string, string, string, any, any) error
	labels      func(apis.NodeDesired) (map[string]string, *v1alpha1.NodeLabelsStatus)
	annotations func(apis.NodeDesired) (map[string]string, *v1alpha1.NodeAnnotationsStatus)
	backend     func(context.Context) v1alpha1.NodeBackendObservation
	ready       func(bool)
	newInstance func() (string, error)
	wait        func(context.Context, time.Duration) error
	jitter      func() float64
	service     v1alpha1.NodeAgentService
}

func newNodeInstance() (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}

func waitNodeService(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nodeServiceDelay(failures int, jitter float64) time.Duration {
	seconds := 10.0
	if failures > 0 {
		seconds = 2
		for n := 1; n < failures && seconds < 25; n++ {
			seconds *= 2
		}
		if seconds > 25 {
			seconds = 25
		}
	}
	return time.Duration(seconds * (0.8 + 0.4*jitter) * float64(time.Second))
}

func runNodeServiceLoop(ctx context.Context, deps nodeServiceDependencies) error {
	// A single execution worker serializes Engine effects independently of
	// heartbeat I/O. Session changes cancel and join it before replacement.
	var executionCancel context.CancelFunc
	var executionDone chan struct{}
	executionSession := ""
	stopExecution := func() {
		if executionCancel != nil {
			executionCancel()
			<-executionDone
			executionCancel = nil
			executionSession = ""
		}
	}
	defer stopExecution()
	instance, err := deps.newInstance()
	if err != nil {
		return err
	}
	session := ""
	sequence := int64(0)
	failures := 0
	defer deps.ready(false)
	defer func() {
		stopExecution()
		if session != "" {
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = deps.request(end, http.MethodDelete, "/session", session, nil, nil)
		}
	}()
	for {
		if ctx.Err() != nil {
			return nil
		}
		var desired apis.NodeDesired
		if session == "" {
			var registered apis.NodeSessionResponse
			err = deps.request(ctx, http.MethodPost, "/session", "", apis.NodeSessionRequest{InstanceID: instance}, &registered)
			if err == nil {
				session, desired = registered.Session, registered.Desired
			}
		} else {
			err = deps.request(ctx, http.MethodPost, "/heartbeat", session, nil, nil)
			if err == nil {
				err = deps.request(ctx, http.MethodGet, "/desired", session, nil, &desired)
			}
		}
		if err == nil {
			labels, status := deps.labels(desired)
			annotations, annotationsStatus := deps.annotations(desired)
			sequence++
			observation := apis.NodeObservation{UID: desired.UID, Generation: desired.Generation, Sequence: sequence, Labels: labels, LabelsStatus: status, Annotations: annotations, AnnotationsStatus: annotationsStatus, Backend: deps.backend(ctx), Service: deps.service}
			if deps.execute != nil {
				observation.Service.ExecutionSupported = true
				observation.Service.ExecutionReason = "UniversalPodDockerPreview"
			}
			err = deps.request(ctx, http.MethodPut, "/observation", session, observation, nil)
		}
		deps.ready(err == nil)
		if err != nil {
			stopExecution()
		} else if deps.execute != nil && executionSession != session {
			stopExecution()
			workerCtx, cancel := context.WithCancel(ctx)
			executionCancel, executionDone, executionSession = cancel, make(chan struct{}), session
			go func(session string, desired apis.NodeDesired, done chan struct{}) {
				defer close(done)
				for workerCtx.Err() == nil {
					if executionErr := deps.execute(workerCtx, session, desired); executionErr != nil && workerCtx.Err() == nil {
						log.FromContext(workerCtx).Error(executionErr, "UniversalPod execution pass failed")
					}
					if waitNodeService(workerCtx, 5*time.Second) != nil {
						return
					}
				}
			}(session, desired, executionDone)
		}
		var statusErr *nodeServiceHTTPError
		if errors.As(err, &statusErr) {
			if statusErr.Reason == "NodeCredentialDenied" {
				return fmt.Errorf("node credential expired or revoked: %w", err)
			}
			if statusErr.Code == http.StatusForbidden {
				return fmt.Errorf("node identity was denied: %w", err)
			}
			if statusErr.Code == http.StatusUnauthorized {
				session = ""
				var instanceErr error
				instance, instanceErr = deps.newInstance()
				if instanceErr != nil {
					return instanceErr
				}
				sequence = 0
			}
			if statusErr.Reason == "NodePublicationConflict" {
				session = ""
			}
		}
		if err != nil && ctx.Err() == nil {
			if failures < 5 {
				failures++
			}
			log.FromContext(ctx).Error(err, "Node management service contact failed; retrying")
		} else {
			failures = 0
		}
		if err := deps.wait(ctx, nodeServiceDelay(failures, deps.jitter())); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}
