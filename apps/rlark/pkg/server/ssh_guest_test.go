package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	charmssh "github.com/charmbracelet/ssh"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	rlarkfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarklister "github.com/rlinf/rlark/api/kubeclients/listers/rlark.io/v1alpha1"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

const guestTestTenant = "te-1111111111111111"

type registeredGuestFixture struct {
	security.KeyStore
	id, user string
	key      gossh.PublicKey
}

func (f registeredGuestFixture) Authenticate(_ context.Context, id, user string, key gossh.PublicKey) (string, error) {
	if id == f.id && user == f.user && charmssh.KeysEqual(key, f.key) {
		return "fixture-key", nil
	}
	return "", nil
}

func TestRegisteredGuestSSHHandshake(t *testing.T) {
	for _, tc := range []struct {
		name, tenant, login string
		core                bool
		certificate         bool
	}{
		{"qualified default secret", tenant.DefaultID, "alice@default", false, false},
		{"qualified secret", guestTestTenant, "alice@" + guestTestTenant, false, false},
		{"qualified core", guestTestTenant, "alice@" + guestTestTenant, true, false},
		{"issued guest certificate", tenant.DefaultID, "client", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, private, err := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, err)
			signer, err := gossh.NewSignerFromKey(private)
			require.NoError(t, err)
			s := NewServer(DefaultConfig())
			authSigner := signer
			if tc.certificate {
				ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
				require.NoError(t, err)
				s.ca = []cert.Data{*ca}
				s.rlarkClient = rlarkfake.NewSimpleClientset()
				identity, err := s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileSSHGuest, SSHGuest: &security.SSHGuestCertificate{Subject: "alice", KeyID: "fixture-cert"}})
				require.NoError(t, err)
				leaf, err := cert.SignIdentity(ca, identity)
				require.NoError(t, err)
				key, err := gossh.NewSignerFromKey(leaf.Key)
				require.NoError(t, err)
				authSigner, err = gossh.NewCertSigner(leaf.SSHCert, key)
				require.NoError(t, err)
			} else if tc.core {
				s.securityKeys = registeredGuestFixture{id: tc.tenant, user: "alice", key: signer.PublicKey()}
			} else {
				name, err := security.SSHKeySecretName(tc.tenant)
				require.NoError(t, err)
				secret := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: s.config.KubeClientConfig.DefaultNamespace()},
					Data:       map[string][]byte{"alice": gossh.MarshalAuthorizedKey(signer.PublicKey())},
				}
				if tc.tenant != tenant.DefaultID {
					secret.Labels = map[string]string{tenant.IDLabel: tc.tenant, security.SSHKeyStoreLabel: "true"}
				}
				s.kubeClient = kubefake.NewSimpleClientset(secret)
				s.securityKeys = security.NewSecretKeys(s.kubeClient.CoreV1().Secrets(secret.Namespace))
			}
			server := &charmssh.Server{PublicKeyHandler: s.sshPublicKeyAuth(), Handler: func(sess charmssh.Session) {
				meta, _ := cert.GetSSHCertMeta(&gossh.Certificate{Permissions: *sess.Permissions().Permissions})
				_ = json.NewEncoder(sess).Encode(meta)
			}}
			server.AddHostKey(signer)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			done := make(chan struct{})
			go func() { defer close(done); _ = server.Serve(listener) }()
			t.Cleanup(func() { _ = server.Close(); <-done })
			client, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{
				User: tc.login, Auth: []gossh.AuthMethod{gossh.PublicKeys(authSigner)},
				HostKeyCallback: gossh.FixedHostKey(signer.PublicKey()), Timeout: 3 * time.Second,
			})
			require.NoError(t, err)
			defer func() { _ = client.Close() }()
			session, err := client.NewSession()
			require.NoError(t, err)
			data, err := session.Output("identity")
			require.NoError(t, err)
			meta := map[string]string{}
			require.NoError(t, json.Unmarshal(data, &meta))
			id, err := guestTenant(meta)
			require.NoError(t, err)
			require.Equal(t, tc.tenant, id)
			require.Equal(t, "alice", meta[apis.MetaUserID])
		})
	}
}

func guestPodFixture(id string) (*rlark.Pod, *rlark.Task) {
	ns, _ := tenant.WorkloadNamespace(id)
	task := &rlark.Task{ObjectMeta: metav1.ObjectMeta{Name: "job-worker", Namespace: "rlark-cluster", UID: "task-uid", Labels: map[string]string{tenant.IDLabel: id}}}
	task.Spec.Runtime.Kind = rlark.RuntimeKindKubernetes
	task.Spec.Workload.Kind = "rlinf.io/ray"
	task.Spec.Workload.Version = "v1"
	task.Spec.Environments = []rlark.TaskEnvironment{{Type: "rlinf.io/ssh", Version: "v1"}}
	task.Spec.Environments[0].Parameters.Raw = []byte(`{"port":2222}`)
	pod := &rlark.Pod{ObjectMeta: metav1.ObjectMeta{Name: "native-pod-uid", Namespace: task.Namespace, UID: "report-uid",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(task, rlark.GroupVersion.WithKind("Task"))},
		Labels:          map[string]string{tenant.IDLabel: id, rlark.PodLabelAgentScope: task.Namespace, rlark.PodLabelTaskUID: string(task.UID), rlark.PodLabelLocalPodName: utils.ParentLabelValue("worker-0"), rlark.PodLabelLocalPodUID: "native-pod-uid"}},
		Spec:   rlark.PodSpec{TaskName: task.Name, TaskNamespace: task.Namespace, PodName: "worker-0", PodNamespace: ns},
		Status: rlark.PodStatus{Phase: rlark.PodPhaseRunning, IP: "10.0.0.5"},
	}
	return pod, task
}

func TestGuestWorkloadResolution(t *testing.T) {
	pod, task := guestPodFixture(guestTestTenant)
	s := NewServer(DefaultConfig())
	s.rlarkClient = rlarkfake.NewSimpleClientset(pod, task)
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	require.NoError(t, indexer.Add(pod))
	s.podLister = rlarklister.NewPodLister(indexer)
	meta := registeredMeta(t, s)
	current, err := s.securityKeys.GetPublicKey(t.Context(), guestTestTenant, meta[apis.MetaUserKeyID])
	require.NoError(t, err)
	task.Spec.Environments[0].Parameters.Raw, _ = json.Marshal(map[string]any{"port": 2222, "authorizedKeys": []string{current.PublicKey}})
	_, err = s.rlarkClient.RlinfV1alpha1().Tasks(task.Namespace).Update(t.Context(), task, metav1.UpdateOptions{})
	require.NoError(t, err)
	menu := NewJumperStub(s, nil, "alice", meta)
	require.True(t, menu.JumperAvailable())
	targets, err := menu.Resolve(t.Context())
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, pod.Namespace+"/"+pod.Name, targets[0].ID)
	dial, _, err := s.GetDial(t.Context(), "ssh", pod.Spec.PodName+":2222", meta)
	require.NoError(t, err)
	require.NotNil(t, dial)

	// A replaced Task with the same name leaves its old report temporarily visible.
	task.UID = "replacement-task"
	_, err = s.rlarkClient.RlinfV1alpha1().Tasks(task.Namespace).Update(t.Context(), task, metav1.UpdateOptions{})
	require.NoError(t, err)
	targets, err = menu.Resolve(t.Context())
	require.NoError(t, err)
	require.Empty(t, targets)
	_, _, err = s.GetDial(t.Context(), "ssh", pod.Spec.PodName+":2222", meta)
	require.ErrorIs(t, err, errGuestPodUnavailable)
}

func guestNativeServer(pod *rlark.Pod) (*httptest.Server, *corev1.Pod) {
	native := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod.Spec.PodName, Namespace: pod.Spec.PodNamespace, UID: types.UID(pod.Name), Labels: map[string]string{tenant.IDLabel: guestTestTenant}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	addrPath := "/api/kubernetes/api/v1/namespaces/" + native.Namespace + "/pods/" + native.Name
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+addrPath, func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(native) })
	mux.HandleFunc("GET "+addrPath+"/portforward", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ports") != "2222" {
			http.Error(w, "expected workload port", http.StatusBadRequest)
			return
		}
		upgrade := websocket.Upgrader{Subprotocols: []string{"v4.channel.k8s.io"}}
		ws, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for _, channel := range []byte{0, 1} {
			if ws.WriteMessage(websocket.BinaryMessage, []byte{channel, 0xae, 8}) != nil {
				return
			}
		}
		kind, bytes, err := ws.ReadMessage()
		if err == nil {
			_ = ws.WriteMessage(kind, bytes)
		}
	})
	mux.HandleFunc("GET /api/terminal/"+native.Namespace+"/"+native.Name, func(w http.ResponseWriter, r *http.Request) {
		upgrade := websocket.Upgrader{}
		ws, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		kind, bytes, err := ws.ReadMessage()
		if err == nil {
			_ = ws.WriteMessage(kind, bytes)
		}
	})
	return httptest.NewServer(mux), native
}

func TestGuestNativeWorkloadStreams(t *testing.T) {
	pod, _ := guestPodFixture(guestTestTenant)
	agent, native := guestNativeServer(pod)
	defer agent.Close()
	route := guestPodRoute{pod: pod, dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != agentLocalAPI {
			return nil, errGuestPodUnavailable
		}
		return (&net.Dialer{}).DialContext(ctx, network, agent.Listener.Addr().String())
	}}
	require.NoError(t, route.verifyNative(t.Context(), guestTestTenant))
	for _, name := range []string{"portforward", "terminal"} {
		t.Run(name, func(t *testing.T) {
			var stream io.ReadWriteCloser
			var err error
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if name == "terminal" {
				stream, err = route.terminal(ctx, guestTestTenant)
			} else {
				stream, err = route.portForward(ctx, "2222")
			}
			require.NoError(t, err)
			defer func() { _ = stream.Close() }()
			_, err = stream.Write([]byte("ready"))
			require.NoError(t, err)
			reply := make([]byte, 5)
			_, err = io.ReadFull(stream, reply)
			require.NoError(t, err)
			require.Equal(t, "ready", string(reply))
		})
	}
	native.UID = "next-incarnation"
	require.ErrorIs(t, route.verifyNative(t.Context(), guestTestTenant), errGuestPodUnavailable)
}

func TestGuestForwardWaitsForClusterAgent(t *testing.T) {
	pod, task := guestPodFixture(guestTestTenant)
	s := NewServer(DefaultConfig())
	s.rlarkClient = rlarkfake.NewSimpleClientset(pod, task)
	meta := registeredMeta(t, s)
	dial, target, err := s.GetDial(t.Context(), "ssh", pod.Spec.PodName+":2222", meta)
	require.NoError(t, err)
	tunnels := httptest.NewServer(s.dialerFactory)
	defer tunnels.Close()
	connectTestAgentTunnel(t, tunnels, s.dialerFactory, "cluster:node-agent:a", func(context.Context, string, string) (net.Conn, error) {
		t.Error("guest SSH must never use a Node Agent")
		return nil, net.ErrClosed
	})

	// The caller’s deadline must bound the wait for the Cluster Agent.
	short, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	_, err = dial(short, "tcp", target)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := dial(ctx, "tcp", target)
		done <- result{conn, err}
	}()
	select {
	case got := <-done:
		t.Fatalf("forward ended before the Cluster Agent reconnected: %v", got.err)
	case <-time.After(250 * time.Millisecond):
	}

	agent, _ := guestNativeServer(pod)
	defer agent.Close()
	connectTestAgentTunnel(t, tunnels, s.dialerFactory, "cluster", func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != agentLocalAPI {
			return nil, net.ErrClosed
		}
		return (&net.Dialer{}).DialContext(ctx, network, agent.Listener.Addr().String())
	})
	select {
	case got := <-done:
		require.NoError(t, got.err)
		defer func() { _ = got.conn.Close() }()
		require.NoError(t, got.conn.SetDeadline(time.Now().Add(2*time.Second)))
		_, err := got.conn.Write([]byte("hello"))
		require.NoError(t, err)
		reply := make([]byte, 5)
		_, err = io.ReadFull(got.conn, reply)
		require.NoError(t, err)
		require.Equal(t, "hello", string(reply))
	case <-ctx.Done():
		t.Fatal("forward did not recover after the Cluster Agent reconnected")
	}
}

func registeredMeta(t *testing.T, s *Server) map[string]string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(private)
	require.NoError(t, err)
	s.securityKeys = security.NewSecretKeys(kubefake.NewSimpleClientset().CoreV1().Secrets("management"))
	k, err := s.securityKeys.Create(t.Context(), guestTestTenant, security.CreateKey{LoginName: "alice", PublicKey: string(gossh.MarshalAuthorizedKey(signer.PublicKey())), AccessPolicy: security.SSHAccessPolicy{LoginPodSelector: &metav1.LabelSelector{}}})
	require.NoError(t, err)
	return map[string]string{apis.MetaCertRole: security.ProfileSSHGuest, apis.MetaUserID: "alice", apis.MetaUserKeyID: k.ID, sshGuestFingerprintKey: k.Status.Fingerprint, sshGuestTenantKey: guestTestTenant}
}

func TestVerifiedGuestPolicyUsesLatestMatchingCredential(t *testing.T) {
	pod, task := guestPodFixture(guestTestTenant)
	s := NewServer(DefaultConfig())
	meta := registeredMeta(t, s)
	ctx := t.Context()
	update := func(policy security.SSHAccessPolicy) {
		k, err := s.securityKeys.GetPublicKey(ctx, guestTestTenant, meta[apis.MetaUserKeyID])
		require.NoError(t, err)
		req := k.Input()
		req.AccessPolicy = policy
		require.NoError(t, s.securityKeys.Update(ctx, guestTestTenant, k.ID, k.Version, req))
	}
	allowed := func(port string) bool { return s.authorizePod(ctx, guestTestTenant, meta, task, pod, port) == nil }
	require.True(t, allowed("2222"))
	require.False(t, allowed("22"))
	require.False(t, allowed(""))
	update(security.SSHAccessPolicy{ForwardPodSelector: &metav1.LabelSelector{}})
	require.False(t, allowed("2222"))
	require.True(t, allowed("22"))
	update(security.SSHAccessPolicy{LoginPodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{security.AuthorizedKeyLabel: "true"}}})
	pod.Labels[security.AuthorizedKeyLabel] = "true"
	require.False(t, allowed("2222"), "a caller-provided label cannot assert authorization")
	k, err := s.securityKeys.GetPublicKey(ctx, guestTestTenant, meta[apis.MetaUserKeyID])
	require.NoError(t, err)
	task.Spec.Environments[0].Parameters.Raw, _ = json.Marshal(map[string]any{"port": 2201, "authorizedKeys": []string{k.PublicKey}})
	require.True(t, allowed("2201"))
	require.False(t, allowed("2222"))
	require.True(t, allowed(""))
	require.Error(t, s.authorizePod(ctx, "default", meta, task, pod, "2201"))
	update(security.SSHAccessPolicy{})
	require.False(t, allowed("2201"))
	update(security.SSHAccessPolicy{LoginPodSelector: &metav1.LabelSelector{}})
	require.True(t, allowed("2201"))
	task.Generation++
	require.False(t, allowed("2201"))
	task.Status.ObservedGeneration = task.Generation
	require.True(t, allowed("2201"))
	k, err = s.securityKeys.GetPublicKey(ctx, guestTestTenant, k.ID)
	require.NoError(t, err)
	require.NoError(t, s.securityKeys.DeletePublicKey(ctx, guestTestTenant, k.ID, k.Version))
	require.False(t, allowed("2201"))
}
