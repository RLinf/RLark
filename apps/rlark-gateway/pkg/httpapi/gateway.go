package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"k8s.io/client-go/kubernetes"

	versioned "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	listerv1alpha1 "github.com/rlinf/rlark/api/kubeclients/listers/rlark.io/v1alpha1"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"

	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Gateway provides HTTP handlers for resource CRUD APIs.
type Gateway struct {
	config           Config
	sshPolicyChanges chan struct{}

	kubeClient versioned.Interface
	rawClient  kubernetes.Interface
	nodeLister nodeLister

	// podLister is a cached view of rlark Pod CRs, backed by a shared
	// informer. It is used by the TensorBoard proxy handler to look up
	// the data-plane pod name for a task without hitting the API server
	// on every request.
	podLister listerv1alpha1.PodLister

	accessors map[string]*resourceAccessor

	archiveClient archiveService

	routeScopes map[string]RouteTenancy

	imagesMu sync.RWMutex
	images   map[imageHistoryKey]imageUsage

	serverTransport          *http.Transport
	nodeSigner               NodeServiceSigner
	jwtSigningKey            []byte
	users                    userProvider
	externalSSHUserDirectory bool
	usersAuthoritative       bool
	tenants                  tenant.Provider
	applicationSettings      SettingsStore
	clusterAccess            clusteraccess.Store
	accessService            *clusteraccess.Service
	accessMetrics            *accessMetrics
	logQuerierCache          logQuerierCache
	// tenancy enables store-backed current-tenant resolution; nil keeps the
	// legacy single-tenant behavior. Set via SetTenancy.
	tenancy *tenancyResolver
}

// SettingsStore is the Gateway-owned settings boundary. Revision fences updates.
type SettingsStore interface {
	LoadSettings(context.Context) (json.RawMessage, int64, error)
	SaveSettings(context.Context, json.RawMessage, int64) error
}

// SetApplicationSettings binds application storage before serving requests.
func (g *Gateway) SetApplicationSettings(store SettingsStore) { g.applicationSettings = store }

// SetClusterAccess binds the optional routing store before serving requests.
func (g *Gateway) SetClusterAccess(store clusteraccess.Store) {
	g.clusterAccess = store
	if store != nil {
		g.accessService = clusteraccess.NewService(store, g.config.ClusterAccessEndpoints)
	}
}

func (g *Gateway) managementNamespace() string {
	return g.config.KubeClientConfig.DefaultNamespace()
}

// NewGateway constructs a Gateway without starting external dependencies.
func NewGateway(config Config) *Gateway {
	g := &Gateway{
		config: config, sshPolicyChanges: make(chan struct{}, 1),
		tenants: tenant.StaticProvider{},
	}
	return g
}

// Dependencies contains the clients and identity providers supplied at startup.
type Dependencies struct {
	KubeClient versioned.Interface
	RawClient  kubernetes.Interface
	PodLister  listerv1alpha1.PodLister
	Users      access.UserSystemProvider
	// UsersAuthoritative selects Users for both login and per-request identity
	// checks. Tenant membership and roles remain with the tenancy store.
	UsersAuthoritative bool
	JWTSigningKey      []byte
}

// InitializeResources binds startup dependencies and loads image history.
// Call before serving requests; it does not start background workers.
func (g *Gateway) InitializeResources(deps Dependencies) error {
	if deps.UsersAuthoritative && deps.Users == nil {
		return errors.New("authoritative user provider is required")
	}
	g.kubeClient = deps.KubeClient
	g.rawClient = deps.RawClient
	g.podLister = deps.PodLister
	g.externalSSHUserDirectory = deps.UsersAuthoritative
	g.usersAuthoritative = deps.UsersAuthoritative
	g.users = deps.Users
	if g.tenancy != nil && !g.usersAuthoritative {
		g.users = storeUserProvider(g.tenancy.stores)
	}
	g.jwtSigningKey = deps.JWTSigningKey
	g.accessors = registerAccessors(g.kubeClient)
	return g.initializeImageUsage()
}

type archiveService interface {
	archiveapi.Reader
	archiveapi.JobTagReader
	DeleteJobSnapshot(context.Context, archiveapi.DeleteJobRequest, string) error
	RestoreJob(context.Context, archiveapi.RestoreRequest, string) (*rlarkiov1alpha1.Job, error)
}

// SetServerTransport binds the Server transport before serving requests.
func (g *Gateway) SetServerTransport(transport *http.Transport) {
	g.serverTransport = transport
	if g.config.CoreArchive || g.config.DBConfigPath != "" {
		g.archiveClient = coreclient.New(g.config.ServerAddress, transport)
	}
	g.nodeSigner = nil
	if transport != nil {
		g.nodeSigner = newHTTPNodeServiceSigner(g.config.ServerAddress, transport)
	}
}

// SetNodeServiceSigner binds the scoped signer before serving requests. It does
// not change the legacy Kubernetes Agent certificate workflow.
func (g *Gateway) SetNodeServiceSigner(signer NodeServiceSigner) {
	g.nodeSigner = signer
}
