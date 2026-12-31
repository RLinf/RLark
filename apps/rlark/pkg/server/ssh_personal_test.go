package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	charmssh "github.com/charmbracelet/ssh"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestPersonalSSHLoginRequiresExplicitScope(t *testing.T) {
	login, tenantID, err := splitBastionLogin("account:u-user@default")
	require.NoError(t, err)
	require.Equal(t, "account:u-user", login)
	require.Equal(t, "default", tenantID)
	for _, invalid := range []string{"account:u-user", "@default", "alice", "a:b@", "account:u-user@default@other"} {
		_, _, err := splitBastionLogin(invalid)
		require.Error(t, err)
	}
}

func TestPersonalSSHMenuChecksAuthorizedKeys(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := gossh.NewPublicKey(pub)
	require.NoError(t, err)
	source := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
	fp := gossh.FingerprintSHA256(key)
	task := &rlark.Task{}
	require.False(t, taskAllowsTerminalKey(task, fp))
	declaration := func(line string) rlark.TaskEnvironment {
		data, err := json.Marshal(taskapi.SSHEnvironmentParametersV1{AuthorizedKeys: []string{line}})
		require.NoError(t, err)
		return rlark.TaskEnvironment{Type: taskapi.EnvironmentTypeSSH, Version: taskapi.EnvironmentVersionSSHV1, Parameters: apiextensionsv1.JSON{Raw: data}}
	}
	task.Spec.Environments = []rlark.TaskEnvironment{declaration(source + " comment")}
	require.True(t, taskAllowsTerminalKey(task, fp))
	require.False(t, taskAllowsTerminalKey(task, "unrelated"))
	task.Spec.Environments = []rlark.TaskEnvironment{declaration("no-pty " + source)}
	require.False(t, taskAllowsTerminalKey(task, fp))
}

func TestSignedAuthenticationRecordsOnlyVerifiedKey(t *testing.T) {
	makeSigner := func() gossh.Signer {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := gossh.NewSignerFromKey(priv)
		require.NoError(t, err)
		return signer
	}
	one, two, host := makeSigner(), makeSigner(), makeSigner()
	s := NewServer(DefaultConfig())
	ns := s.config.KubeClientConfig.DefaultNamespace()
	s.securityKeys = security.NewSecretKeys(kubefake.NewSimpleClientset().CoreV1().Secrets(ns))
	var registered []*security.Key
	for _, signer := range []gossh.Signer{one, two} {
		k, err := s.securityKeys.Create(t.Context(), "default", security.CreateKey{LoginName: "account:u-user", PublicKey: string(gossh.MarshalAuthorizedKey(signer.PublicKey()))})
		require.NoError(t, err)
		registered = append(registered, k)
	}
	sshd := &charmssh.Server{PublicKeyHandler: s.sshPublicKeyAuth()}
	require.NoError(t, s.authOption(sshd))
	require.NoError(t, s.channelOption(sshd))
	sshd.AddHostKey(host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { defer close(done); _ = sshd.Serve(listener) }()
	defer func() { _ = sshd.Close(); <-done }()
	connect := func(user string, signer gossh.Signer) error {
		c, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{User: user, Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)}, HostKeyCallback: gossh.FixedHostKey(host.PublicKey()), Timeout: 5 * time.Second})
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	const login = "account:u-user@default"
	client, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{User: login, Auth: []gossh.AuthMethod{gossh.PublicKeys(one)}, HostKeyCallback: gossh.FixedHostKey(host.PublicKey()), Timeout: 5 * time.Second})
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	_, err = client.NewSession()
	require.Error(t, err)
	require.Error(t, connect(login, makeSigner()))
	for i, k := range registered {
		current, err := s.securityKeys.GetPublicKey(t.Context(), "default", k.ID)
		require.NoError(t, err)
		if i == 0 {
			require.NotNil(t, current.Status.LastAuthenticatedAt)
			require.Equal(t, "127.0.0.1", current.Status.LastAuthenticatedIP)
		} else {
			require.Nil(t, current.Status.LastAuthenticatedAt)
		}
	}
	current, err := s.securityKeys.GetPublicKey(t.Context(), "default", registered[0].ID)
	require.NoError(t, err)
	req := current.Input()
	req.AccessPolicy.LoginPodSelector = &metav1.LabelSelector{}
	require.NoError(t, s.securityKeys.Update(t.Context(), "default", current.ID, current.Version, req))
	session, err := client.NewSession()
	require.NoError(t, err)
	defer func() { _ = session.Close() }()
	updated, err := s.securityKeys.GetPublicKey(t.Context(), "default", current.ID)
	require.NoError(t, err)
	require.Equal(t, current.Status, updated.Status)
	require.NoError(t, s.securityKeys.Update(t.Context(), "default", current.ID, updated.Version, current.Input()))
	_, err = client.NewSession()
	require.Error(t, err)
	require.NoError(t, connect(login, two))
	require.Error(t, connect("account:u-other@default", one))
	require.NoError(t, s.securityKeys.DeletePublicKey(t.Context(), "default", registered[1].ID, registered[1].Version))
	require.Error(t, connect(login, two))
}
