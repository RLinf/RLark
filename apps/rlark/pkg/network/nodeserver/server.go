package nodeserver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// PodCred holds pod credentials.
type PodCred interface {
	IP() string
	IPPrefixLength() int
}

// CredGetter retrieves values.
type CredGetter[C PodCred] func(ctx context.Context, pid int32) (C, error)

// DialGetter retrieves values.
type DialGetter[C PodCred] func(ctx context.Context, cred C, host string, query url.Values) (utils.Dial, error)

// HostsGetter retrieves values.
type HostsGetter[C PodCred] func(ctx context.Context, cred C) (map[string]string, error)

// NodeServer is a server.
type NodeServer[C PodCred] struct {
	config             Config
	getCred            CredGetter[C]
	getDial            DialGetter[C]
	getHosts           HostsGetter[C]
	marshalCred        func(C) (string, error)
	unmarshalCred      func(string) (C, error)
	localServiceDialer utils.Dial

	connectionsMu       sync.Mutex
	connections         map[*utils.WrapConn]net.Conn
	connectionsWG       sync.WaitGroup
	connectionsStopping bool
	stopConnections     context.CancelFunc
}

type Lifecycle interface {
	SetReady(bool)
}

// NewNodeServer creates a new NodeServer.
func NewNodeServer[C PodCred](
	config Config,
	getCred CredGetter[C], getDial DialGetter[C], getHosts HostsGetter[C],
	marshalCred func(C) (string, error), unmarshalCred func(string) (C, error),
) *NodeServer[C] {
	return &NodeServer[C]{
		config:        config,
		getCred:       getCred,
		getDial:       getDial,
		getHosts:      getHosts,
		marshalCred:   marshalCred,
		unmarshalCred: unmarshalCred,
		connections:   make(map[*utils.WrapConn]net.Conn),
	}
}

func (s *NodeServer[C]) startLocalService() func() {
	// Unbuffered admission ensures every successful dial reaches HTTP Accept.
	// Buffered peers are not tracked by http.Server.Close and can leak on stop.
	l, d := utils.NetPipe()
	s.localServiceDialer = d
	r := s.localServiceRouter()

	srv := http.Server{Handler: r}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(l)
	}()
	return sync.OnceFunc(func() {
		_ = srv.Close() // This private in-memory server is process-owned, not a workload.
		_ = l.Close()
		<-done
	})
}

func (s *NodeServer[C]) localServiceRouter() http.Handler {
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/get_ip", s.handleGetIP)
	r.GET("/get_hosts", s.handleGetHosts)
	r.GET("/watch_hosts", s.handleWatchHosts)
	return r
}

// Run starts the instance listener, publishes the stable socket entry, and
// marks the lifecycle ready only after all dependencies have initialized.
func (s *NodeServer[C]) Run(ctx context.Context, lifecycle Lifecycle) (runErr error) {
	logger := log.FromContext(ctx)
	connectionCtx, stopConnections := context.WithCancel(context.WithoutCancel(ctx))
	s.stopConnections = stopConnections
	defer stopConnections()
	stopLocalService := s.startLocalService()
	defer stopLocalService()
	l, publication, err := s.config.ListenPrepared(ctx)
	if err != nil {
		return err
	}
	defer func() {
		lifecycle.SetReady(false)
		_ = l.Close()
		stopLocalService()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := publication.Cleanup(cleanupCtx); err != nil {
			logger.Error(err, "Node socket cleanup failed")
			runErr = errors.Join(runErr, err)
		}
	}()
	if err := publication.Publish(ctx); err != nil {
		return err
	}
	lifecycle.SetReady(true)
	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		<-watchCtx.Done()
		lifecycle.SetReady(false)
		_ = l.Close()
		stopLocalService()
	}()
	defer func() { stopWatch(); <-watchDone }()

	logger.Info("Node server listening", "address", publication.InstanceAddress(), "stableAddress", s.config.UnixSocketAddress)

	for {
		select {
		case <-ctx.Done():
			stopLocalService()
			return s.drainConnections(logger)
		default:
			conn, err := l.Accept()
			if err != nil {
				if ctx.Err() != nil {
					stopLocalService()
					return s.drainConnections(logger)
				}
				lifecycle.SetReady(false)
				_ = l.Close()
				stopLocalService()
				return errors.Join(err, s.drainConnections(logger))
			}
			pid, err := GetPeerProcess(conn)
			if err != nil {
				logger.Error(err, "Failed to get peer process")
				_ = conn.Close()
				continue
			}
			credCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			cred, err := s.getCred(credCtx, pid)
			cancel()
			if err != nil {
				logger.Error(err, "Failed to get credentials", "pid", pid)
				_ = conn.Close()
				continue
			}
			if ctx.Err() != nil {
				_ = conn.Close()
				continue
			}
			metrics.IncConnections()
			wrappedConn := utils.NewWrapConn(conn)
			s.trackConnection(wrappedConn)
			go func() {
				defer s.untrackConnection(wrappedConn)
				s.handleConnection(connectionCtx, wrappedConn, cred)
			}()
		}
	}
}

func (s *NodeServer[C]) trackConnection(conn *utils.WrapConn) {
	s.connectionsMu.Lock()
	s.connections[conn] = nil
	s.connectionsWG.Add(1)
	s.connectionsMu.Unlock()
}

func (s *NodeServer[C]) setUpstreamConnection(conn *utils.WrapConn, upstream net.Conn) bool {
	s.connectionsMu.Lock()
	_, tracked := s.connections[conn]
	accepted := tracked && !s.connectionsStopping
	if accepted {
		s.connections[conn] = upstream
	}
	s.connectionsMu.Unlock()
	if !accepted {
		_ = upstream.Close()
	}
	return accepted
}

func (s *NodeServer[C]) untrackConnection(conn *utils.WrapConn) {
	s.connectionsMu.Lock()
	delete(s.connections, conn)
	s.connectionsMu.Unlock()
	s.connectionsWG.Done()
}

func (s *NodeServer[C]) drainConnections(logger logr.Logger) error {
	drained := make(chan struct{})
	go func() {
		s.connectionsWG.Wait()
		close(drained)
	}()

	if s.config.DrainTimeout <= 0 {
		<-drained
		return nil
	}

	timer := time.NewTimer(s.config.DrainTimeout)
	defer timer.Stop()
	select {
	case <-drained:
		return nil
	case <-timer.C:
		logger.Info("Node server drain timed out", "timeout", s.config.DrainTimeout)
		s.closeConnections()
		<-drained
		return nil
	}
}

func (s *NodeServer[C]) closeConnections() {
	s.connectionsMu.Lock()
	s.connectionsStopping = true
	connections := make([]net.Conn, 0, len(s.connections)*2)
	for conn, upstream := range s.connections {
		connections = append(connections, conn)
		if upstream != nil {
			connections = append(connections, upstream)
		}
	}
	s.connectionsMu.Unlock()
	if s.stopConnections != nil {
		s.stopConnections()
	}
	for _, conn := range connections {
		_ = conn.Close()
	}
}

// handleConnection 处理来自本地进程的连接请求，读取目标地址并通过 dialer 连接到目标。
func (s *NodeServer[C]) handleConnection(ctx context.Context, conn *utils.WrapConn, cred C) {
	logger := log.FromContext(ctx)

	metrics.IncActive()
	defer metrics.DecActive()

	start := time.Now()
	path := PathUpstream
	status := ReasonProxyStatusSuccess
	var errorReason string
	defer func() {
		metrics.ObserveProxyRequest(path, status, time.Since(start))
		if errorReason != "" {
			metrics.IncProxyError(path, errorReason)
		}
	}()

	defer func() { _ = conn.Close() }()
	setupCtx, cancelSetup := context.WithTimeout(ctx, 30*time.Second)
	defer cancelSetup()
	stopClient := closeConnectionOnCancel(setupCtx, conn)
	defer stopClient()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))

	network, host, port, query, err := utils.ReadTargetFromConn(conn)
	if err != nil {
		logger.Error(err, "Failed to read target from connection")
		status = ReasonProxyStatusSetup
		errorReason = ReasonReadTargetFailed
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	logger.V(1).Info("Received connection", "network", network, "host", host, "port", port)

	var conn2 net.Conn
	// 如果 host 为 0.0.0.0，则表示连接的是本地服务，此时使用 localServiceDialer 连接本地服务。
	// 否则，使用 getDial 获取到目标的 dialer，并连接到目标。
	if host == "0.0.0.0" {
		path = PathLocalService
		credName, err := s.marshalCred(cred)
		if err != nil {
			logger.Error(err, "Failed to marshal credentials")
			status = ReasonProxyStatusSetup
			errorReason = ReasonCredLookupFailed
			return
		}
		localCtx := utils.WithRemoteAddr(setupCtx, &net.UnixAddr{
			Net:  "pod",
			Name: credName,
		})
		conn2, err = s.localServiceDialer(localCtx)
		if err != nil {
			logger.Error(err, "Failed to connect to local service")
			status = ReasonProxyStatusSetup
			errorReason = ReasonDialLocalFailed
			return
		}
		defer func() { _ = conn2.Close() }()
	} else {
		dial, err := s.getDial(setupCtx, cred, host, query)
		if err != nil {
			logger.Error(err, "Failed to get target", "host", host)
			status = ReasonProxyStatusSetup
			errorReason = ReasonDialTargetFailed
			return
		}
		conn2, err = dial(setupCtx)
		if err != nil {
			logger.Error(err, "Failed to connect to target", "host", host, "port", port)
			status = ReasonProxyStatusSetup
			errorReason = ReasonDialTargetFailed
			return
		}
		defer func() { _ = conn2.Close() }()
	}
	// Track before writing the forwarding header: shutdown must also see a
	// target blocked on that write, not only fully established relays.
	if !s.setUpstreamConnection(conn, conn2) {
		return
	}
	stopUpstream := closeConnectionOnCancel(setupCtx, conn2)
	defer stopUpstream()

	if host != "0.0.0.0" {
		targetUrl := &url.URL{
			Scheme:   network,
			Host:     net.JoinHostPort(host, port),
			RawQuery: query.Encode(),
		}
		proxyData := []byte(targetUrl.String() + "\n")
		n, err := conn2.Write(proxyData)
		if err == nil && n != len(proxyData) {
			err = io.ErrShortWrite
		}
		if err != nil {
			logger.Error(err, "Failed to write target to proxy", "host", host, "port", port)
			status = ReasonProxyStatusSetup
			errorReason = ReasonWriteTargetFailed
			return
		}
	}
	stopClient()
	stopUpstream()
	if setupCtx.Err() != nil {
		status = ReasonProxyStatusSetup
		errorReason = ReasonContextCanceled
		return
	}
	cancelSetup()

	err1, err2 := utils.RelayConnections(conn, conn2, "sidecar", "upstream")
	if err1 != nil {
		logger.Error(err1, "Error relaying connection", "host", host, "port", port)
		status = ReasonProxyStatusRelay
		if errorReason == "" {
			errorReason = ReasonRelayError
		}
	}
	if err2 != nil {
		logger.Error(err2, "Error relaying connection", "host", host, "port", port)
		status = ReasonProxyStatusRelay
		if errorReason == "" {
			errorReason = ReasonRelayError
		}
	}
}

// Return a joined, idempotent stop so successful setup transfers ownership to
// the relay without a timer closing established traffic later.
func closeConnectionOnCancel(ctx context.Context, conn net.Conn) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.Close(); close(done) })
	return sync.OnceFunc(func() {
		if !stop() {
			<-done
		}
	})
}

func (s *NodeServer[C]) handleGetIP(ctx *gin.Context) {
	// 按照上面 Dial 的逻辑，这里 RemoteAddr 获取到的格式为 marshaledCred。
	cred, err := s.unmarshalCred(ctx.Request.RemoteAddr)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ip, ipNet, err := net.ParseCIDR(fmt.Sprintf("%s/%d", cred.IP(), cred.IPPrefixLength()))
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	prefixLength, _ := ipNet.Mask.Size()
	ctx.JSON(http.StatusOK, PodIPInfo{
		IP:           ip.String(),
		PrefixLength: prefixLength,
	})
}

func (s *NodeServer[C]) handleGetHosts(ctx *gin.Context) {
	// 按照上面 Dial 的逻辑，这里 RemoteAddr 获取到的格式为 marshaledCred。
	cred, err := s.unmarshalCred(ctx.Request.RemoteAddr)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	hosts, err := s.getHosts(ctx.Request.Context(), cred)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, hosts)
}

func (s *NodeServer[C]) handleWatchHosts(ctx *gin.Context) {
	cred, err := s.unmarshalCred(ctx.Request.RemoteAddr)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	version := ctx.Query("version")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()

	for {
		hosts, err := s.getHosts(ctx.Request.Context(), cred)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		currentVersion := hostsVersion(hosts)
		if currentVersion != version {
			ctx.Header("ETag", currentVersion)
			ctx.JSON(http.StatusOK, hosts)
			return
		}

		select {
		case <-ctx.Request.Context().Done():
			return
		case <-timeout.C:
			ctx.Status(http.StatusNoContent)
			return
		case <-ticker.C:
		}
	}
}

func hostsVersion(hosts map[string]string) string {
	data, _ := json.Marshal(hosts)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}
