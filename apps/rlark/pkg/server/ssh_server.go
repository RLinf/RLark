package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/ssh"
	"github.com/charmbracelet/wish"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/time/rate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func (s *Server) runSSHServer(ctx context.Context) error {
	logger := log.FromContext(ctx)
	server, err := wish.NewServer(
		wish.WithAddress(fmt.Sprintf(":%d", s.config.SSHPort)),
		wish.WithHostKeyPEM(s.tlsCA.KeyPEM),
		s.channelOption,
		s.authOption,
		ssh.PublicKeyAuth(s.sshPublicKeyAuth()),
		wish.WithMiddleware(s.sshMiddleware()),
	)
	if err != nil {
		return fmt.Errorf("failed to create SSH server: %w", err)
	}

	go func() {
		<-ctx.Done()
		logger.Info("Shutting down SSH server", "port", s.config.SSHPort)
		if err := server.Shutdown(context.Background()); err != nil {
			logger.Error(err, "SSH server shutdown error")
		}
	}()

	logger.Info("Starting SSH server", "port", s.config.SSHPort)
	return server.ListenAndServe()
}

func (s *Server) sshMiddleware() wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if len(sess.Command()) > 0 {
				_, _ = fmt.Fprintln(sess, "Disallowed command")
			} else {
				pty, sizeCh, isPty := sess.Pty()
				if !isPty {
					_, _ = fmt.Fprintf(sess, "Welcome to RLark, @%v!\n", sess.User())
				} else {
					permissions := sess.Permissions()
					if permissions.Permissions == nil {
						return
					}
					meta, _ := cert.GetSSHCertMeta(&gossh.Certificate{Permissions: *permissions.Permissions})
					js := NewJumperStub(s, sess, sess.User(), meta)
					if js.JumperAvailable() {
						js.Serve(sess.Context(), pty, sizeCh)
					} else {
						_, _ = fmt.Fprintln(sess, "PTY allocation request failed")
					}
				}
			}
		}
	}
}

type wrapSSHMetadata struct {
	ssh.Context
}

// SessionID is an exported method.
func (m wrapSSHMetadata) SessionID() []byte {
	return []byte(m.Context.SessionID())
}

// ClientVersion is an exported method.
func (m wrapSSHMetadata) ClientVersion() []byte {
	return []byte(m.Context.ClientVersion())
}

// ServerVersion is an exported method.
func (m wrapSSHMetadata) ServerVersion() []byte {
	return []byte(m.Context.ServerVersion())
}

func (s *Server) sshPublicKeyAuth() ssh.PublicKeyHandler {
	logger := log.GetLogger()
	// 从 s.caRootPEM 加载受信任的 CA 公钥
	var caKeys []gossh.PublicKey
	for _, ca := range s.ca {
		if ca.Key != nil {
			key, err := gossh.NewPublicKey(ca.Key.Public())
			if err == nil {
				caKeys = append(caKeys, key)
			}
		}
	}
	if len(caKeys) == 0 {
		logger.Error(nil, "No SSH CA keys found in caRootPEM, all certificate auth will be rejected")
	}

	cc := &gossh.CertChecker{
		IsUserAuthority: func(auth gossh.PublicKey) bool {
			logger.V(1).Info("Checking if public key is a trusted CA", "key", auth)
			a := auth.Marshal()
			for _, caKey := range caKeys {
				b := caKey.Marshal()
				if len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1 {
					logger.V(1).Info("Public key is a trusted CA", "key", auth)
					return true
				}
			}
			logger.V(1).Info("Public key is NOT a trusted CA", "key", auth)
			return false
		},
		IsRevoked: func(cert *gossh.Certificate) bool {
			logger.V(1).Info("Checking if certificate is revoked", "serial", cert.Serial, "keyID", cert.KeyId)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ret := s.checkCertRevoked(ctx, "ssh", fmt.Sprint(cert.Serial), cert.KeyId)
			logger.V(1).Info("Certificate revocation check result", "serial", cert.Serial, "keyID", cert.KeyId, "revoked", ret)
			return ret
		},
	}

	return func(ctx ssh.Context, key ssh.PublicKey) bool {
		checker := cc
		if certificate, ok := key.(*gossh.Certificate); ok {
			meta, _ := cert.GetSSHCertMeta(certificate)
			if meta[apis.MetaCertRole] == "domain" {
				policyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_, policy, policyErr := s.domainCredentialPolicy(policyCtx, meta[apis.MetaDomainID], meta[apis.MetaAgentID])
				cancel()
				if policyErr != nil || policy.Disabled {
					return false
				}
				authority, err := cert.DomainCertificateAuthority(certificate, meta[apis.MetaDomainID], policy.PublicKeys, policy.DeniedKeys)
				if err != nil {
					return false
				}
				copyChecker := *cc
				copyChecker.IsUserAuthority = func(key gossh.PublicKey) bool {
					return subtle.ConstantTimeCompare(key.Marshal(), authority.Marshal()) == 1
				}
				checker = &copyChecker
			} else {
				// Dedicated Domain CAs never authorize guest/admin/other roles,
				// even if an operator accidentally also installed the same key as
				// a shared CA. Resolve bindings from trusted state, not metadata.
				bindingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := s.rejectDedicatedIssuerForOtherRole(bindingCtx, certificate)
				cancel()
				if err != nil {
					return false
				}
			}
		} else {
			user, tenantID, err := splitBastionLogin(ctx.User())
			if err != nil {
				return false
			}
			// CertChecker calls UserKeyFallback only for a bare public key. Keep
			// the concrete connection context so cancellation reaches the backend.
			perConnection := *cc
			perConnection.UserKeyFallback = func(_ gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
				lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				keyID, err := s.authenticateUserKey(lookupCtx, tenantID, user, key)
				if err != nil {
					return nil, err
				}
				if keyID == "" {
					return nil, errors.New("unrecognized registered key")
				}
				_, meta, err := s.certificateIdentity(security.CertificateIssue{Profile: security.ProfileSSHGuest, SSHGuest: &security.SSHGuestCertificate{Subject: user, KeyID: keyID}})
				if err != nil {
					return nil, err
				}
				meta[sshGuestTenantKey] = tenantID
				meta[sshGuestFingerprintKey] = gossh.FingerprintSHA256(key)
				guest := &gossh.Certificate{}
				cert.SetSSHCertMeta(guest, meta)
				return &guest.Permissions, nil
			}
			checker = &perConnection
		}
		perm, err := checker.Authenticate(wrapSSHMetadata{ctx}, key)
		if err != nil || perm == nil {
			logger.Error(err, "SSH public key authentication failed", "user", ctx.User())
			return false
		}
		// A CA-signed guest credential is a distinct mechanism. Its admission
		// never uses a tenant suffix or a legacy arbitrary metadata extension.
		if certificate, ok := key.(*gossh.Certificate); ok {
			if meta, valid := cert.GetSSHCertMeta(certificate); valid && meta[apis.MetaCertRole] == security.ProfileSSHGuest {
				delete(meta, sshGuestTenantKey)
				delete(meta, sshGuestFingerprintKey)
				guest := &gossh.Certificate{Permissions: *perm}
				guest.Extensions = maps.Clone(perm.Extensions)
				cert.SetSSHCertMeta(guest, meta)
				perm = &guest.Permissions
			}
		}

		ctx.Permissions().Permissions = perm
		return true
	}
}

func (s *Server) channelOption(srv *ssh.Server) error {

	if srv.ChannelHandlers == nil {
		srv.ChannelHandlers = make(map[string]ssh.ChannelHandler)
	}
	srv.ChannelHandlers["direct-tcpip"] = s.handleSSHChannel
	srv.ChannelHandlers["session"] = s.handleSSHSession
	return nil
}

func (s *Server) handleSSHSession(srv *ssh.Server, conn *gossh.ServerConn, ch gossh.NewChannel, ctx ssh.Context) {
	if conn.Permissions == nil {
		s.rejectSSHChannel(ctx, ch, "missing_permissions", "No permissions found")
		return
	}
	meta, ok := cert.GetSSHCertMeta(&gossh.Certificate{Permissions: *conn.Permissions})
	if !ok {
		s.rejectSSHChannel(ctx, ch, "missing_metadata", "No credential metadata")
		return
	}
	if _, registered := meta[sshGuestTenantKey]; registered {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		k, err := s.currentSSHKey(check, meta)
		cancel()
		if err != nil || k.AccessPolicy.LoginPodSelector == nil {
			s.rejectSSHChannel(ctx, ch, "login_denied", "SSH session unavailable")
			return
		}
	}
	ssh.DefaultSessionHandler(srv, conn, ch, ctx)
}

func (s *Server) rejectSSHChannel(ctx ssh.Context, newChan gossh.NewChannel, reason, message string) {
	logger := log.FromContext(ctx)
	gate := s.sshTargetGate(ctx)
	code := sshRejectionCode(reason)
	if gate.rejections.Allow() {
		logger.Info("SSH channel rejected", "sessionID", ctx.SessionID(), "reason", reason,
			"code", uint32(code), "pending", len(gate.slots), "waiting", len(gate.waiters), "limit", cap(gate.slots))
	}
	if err := newChan.Reject(code, message); err != nil {
		if gate.rejections.Allow() {
			logger.Error(err, "Cannot reject SSH channel", "sessionID", ctx.SessionID(), "reason", reason)
		}
	}
}

func sshRejectionCode(reason string) gossh.RejectionReason {
	switch reason {
	case "admission_timeout", "admission_queue_full":
		return gossh.ResourceShortage
	case "admission_canceled", "upstream_unavailable", "open_canceled", "route_timeout":
		return gossh.ConnectionFailed
	default:
		return gossh.Prohibited
	}
}

var errSSHAdmissionQueueFull = errors.New("SSH admission wait queue full")

type sshPendingTargetKey struct{}

type sshTargetGate struct {
	slots      chan struct{}
	waiters    chan struct{}
	rejections *rate.Limiter
}

func (s *Server) sshTargetGate(ctx ssh.Context) *sshTargetGate {
	ctx.Lock()
	defer ctx.Unlock()
	gate, _ := ctx.Value(sshPendingTargetKey{}).(*sshTargetGate)
	if gate == nil {
		gate = &sshTargetGate{
			slots:      make(chan struct{}, s.config.SSHMaxPendingTargets),
			waiters:    make(chan struct{}, s.config.SSHMaxPendingTargets),
			rejections: rate.NewLimiter(rate.Every(time.Second), 5),
		}
		ctx.SetValue(sshPendingTargetKey{}, gate)
	}
	return gate
}

// The SSH connection owns its pending-open gate. Established channels do not
// consume slots. Both waiting time and the number of waiters are bounded;
// queued callers cannot start a route lookup or dial until admitted.
func (s *Server) acquireSSHTarget(connCtx ssh.Context, ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gate := s.sshTargetGate(connCtx)
	release := sync.OnceFunc(func() { <-gate.slots })
	select {
	case gate.slots <- struct{}{}:
	default:
		select {
		case gate.waiters <- struct{}{}:
		default:
			return nil, errSSHAdmissionQueueFull
		}
		defer func() { <-gate.waiters }()
		waitCtx, cancel := context.WithTimeout(ctx, s.config.SSHAdmissionWaitTimeout)
		defer cancel()
		select {
		case gate.slots <- struct{}{}:
			if err := waitCtx.Err(); err != nil {
				release()
				return nil, err
			}
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *Server) handleSSHChannel(srv *ssh.Server, conn *gossh.ServerConn, newChan gossh.NewChannel, ctx ssh.Context) {
	logger := log.GetLogger()
	logger.V(1).Info("Handle direct-tcpip", "user", ctx.User(), "sessionID", ctx.SessionID())

	permissions := ctx.Permissions()
	if permissions == nil || permissions.Permissions == nil {
		logger.Error(nil, "No permissions found for session", "sessionID", ctx.SessionID())
		s.rejectSSHChannel(ctx, newChan, "missing_permissions", "No permissions found")
		return
	}
	certMeta, ok := cert.GetSSHCertMeta(&gossh.Certificate{Permissions: *permissions.Permissions})
	if !ok {
		logger.Error(nil, "No metadata found for session", "sessionID", ctx.SessionID())
		s.rejectSSHChannel(ctx, newChan, "missing_metadata", "No metadata found in certificate")
		return
	}

	var payload apis.SSHDirectPayload
	err := gossh.Unmarshal(newChan.ExtraData(), &payload)
	if err != nil {
		logger.Error(err, "Cannot accept extra data", "sessionID", ctx.SessionID())
		s.rejectSSHChannel(ctx, newChan, "invalid_payload", fmt.Sprintf("Invalid channel payload: %v", err))
		return
	}

	address := net.JoinHostPort(payload.Host, fmt.Sprint(payload.Port))
	// Waiting, authorization, route lookup and upstream dial share this budget.
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	release, err := s.acquireSSHTarget(ctx, dialCtx)
	if err != nil {
		reason := "admission_timeout"
		if errors.Is(err, errSSHAdmissionQueueFull) {
			reason = "admission_queue_full"
		} else if errors.Is(err, context.Canceled) {
			reason = "admission_canceled"
		}
		s.rejectSSHChannel(ctx, newChan, reason, "Target connection admission unavailable")
		return
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	dialer, target, err := s.GetDial(dialCtx, "ssh", address, certMeta)
	if err != nil {
		logger.Error(err, "Cannot get dialer", "sessionID", ctx.SessionID())
		reason := "route_unavailable"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
			apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsServiceUnavailable(err) {
			reason = "route_timeout"
		}
		s.rejectSSHChannel(ctx, newChan, reason, fmt.Sprintf("Cannot get dialer: %v", err))
		return
	}

	// Complete the upstream Dial before accepting. Legacy RemoteDialer Dial
	// confirms only a logical stream, not the eventual Agent-side target dial.
	c, err := dialer(dialCtx, "tcp", target)
	if err != nil {
		logger.Error(err, "Cannot dial SSH upstream", "sessionID", ctx.SessionID())
		s.rejectSSHChannel(ctx, newChan, "upstream_unavailable", "Target connection unavailable")
		return
	}
	defer func() { _ = c.Close() }()
	if dialCtx.Err() != nil {
		s.rejectSSHChannel(ctx, newChan, "open_canceled", "Target connection unavailable")
		return
	}
	cancel()
	ch, requests, err := newChan.Accept()
	if err != nil {
		logger.Error(err, "Cannot accept channel", "sessionID", ctx.SessionID())
		return
	}
	release()
	release = nil
	requestsDone := make(chan struct{})
	go func() { defer close(requestsDone); gossh.DiscardRequests(requests) }()
	defer func() { _ = ch.Close(); <-requestsDone }()
	utils.RelayStreams(ch, c)
}

func splitBastionLogin(login string) (user, tenantID string, err error) {
	user, tenantID, ok := strings.Cut(login, "@")
	if !ok || !security.ValidLogin(user) || !tenant.ValidID(tenantID) {
		return "", "", security.ErrInvalid
	}
	return user, tenantID, nil
}

func (s *Server) authenticateUserKey(ctx context.Context, scope, login string, key gossh.PublicKey) (string, error) {
	if s.securityKeys == nil {
		return "", security.ErrNotFound
	}
	return s.securityKeys.Authenticate(ctx, scope, login, key)
}

// sshAuthConfig runs once per connection. The public-key probe is unsigned.
// Bind observations to the permissions returned for the verified signature.
func (s *Server) sshAuthConfig(ctx ssh.Context) *gossh.ServerConfig {
	var meta map[string]string
	return &gossh.ServerConfig{
		VerifiedPublicKeyCallback: func(conn gossh.ConnMetadata, key gossh.PublicKey, perms *gossh.Permissions, _ string) (*gossh.Permissions, error) {
			if perms == nil {
				return nil, security.ErrInvalid
			}
			meta, _ = cert.GetSSHCertMeta(&gossh.Certificate{Permissions: *perms})
			if _, signed := key.(*gossh.Certificate); !signed {
				login, scope, err := splitBastionLogin(conn.User())
				if err != nil || meta[sshGuestTenantKey] != scope || meta[apis.MetaUserID] != login || meta[sshGuestFingerprintKey] != gossh.FingerprintSHA256(key) {
					return nil, security.ErrInvalid
				}
			}
			ctx.Permissions().Permissions = perms
			return perms, nil
		},
		AuthLogCallback: func(conn gossh.ConnMetadata, method string, authErr error) {
			if method != "publickey" {
				return
			}
			logger := log.FromContext(ctx)
			if authErr != nil {
				metrics.IncSSHConnection("publickey", "auth_failed")
				logger.Info("SSH authentication audit", "result", "denied", "remote", conn.RemoteAddr().String())
				return
			}
			metrics.IncSSHConnection("publickey", "auth_ok")
			scope, id, fp := meta[sshGuestTenantKey], meta[apis.MetaUserKeyID], meta[sshGuestFingerprintKey]
			logger.Info("SSH authentication audit", "result", "accepted", "tenant", scope, "keyID", id, "remote", conn.RemoteAddr().String())
			if scope == "" || fp == "" || id == "" {
				return
			}
			ip, _, err := net.SplitHostPort(conn.RemoteAddr().String())
			if err != nil {
				logger.Error(err, "Cannot read SSH source IP")
				return
			}
			at := time.Now().UTC()
			writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			for attempt := 0; attempt < 3; attempt++ {
				if err = s.securityKeys.RecordAuthentication(writeCtx, scope, id, fp, at, ip); err == nil {
					return
				}
				if writeCtx.Err() != nil {
					break
				}
			}
			logger.Error(err, "Cannot save SSH authentication summary", "tenant", scope, "keyID", id)
		},
	}
}

func (s *Server) authOption(srv *ssh.Server) error {
	srv.ServerConfigCallback = s.sshAuthConfig
	return nil
}
