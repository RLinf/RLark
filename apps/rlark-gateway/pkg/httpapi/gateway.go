package httpapi

import (
	"context"
	"encoding/json"
	"k8s.io/client-go/kubernetes"
	"net/http"
	"sync"

	versioned "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	listerv1alpha1 "github.com/rlinf/rlark/api/kubeclients/listers/rlark.io/v1alpha1"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/storage"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Gateway provides HTTP handlers for resource CRUD APIs.
type Gateway struct {
	config Config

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

	storageClients   map[string]*storage.Client
	storageClientsMu sync.RWMutex

	imagesMu sync.RWMutex
	images   map[string]imageUsage

	serverTransport     *http.Transport
	jwtSigningKey       []byte
	users               userProvider
	tenants             tenant.Provider
	applicationSettings SettingsStore
	logQuerierCache     logQuerierCache
}

// SettingsStore is the Gateway-owned settings boundary. Revision fences updates.
type SettingsStore interface {
	LoadSettings(context.Context) (json.RawMessage, int64, error)
	SaveSettings(context.Context, json.RawMessage, int64) error
}

// SetApplicationSettings binds application storage before serving requests.
func (g *Gateway) SetApplicationSettings(store SettingsStore) { g.applicationSettings = store }

func (g *Gateway) managementNamespace() string {
	return g.config.KubeClientConfig.DefaultNamespace()
}

// NewGateway constructs a Gateway without starting external dependencies.
func NewGateway(config Config) *Gateway {
	g := &Gateway{
		config:         config,
		storageClients: make(map[string]*storage.Client),
		tenants:        tenant.StaticProvider{},
	}
	return g
}

// Dependencies contains the clients and identity providers supplied at startup.
type Dependencies struct {
	KubeClient    versioned.Interface
	RawClient     kubernetes.Interface
	PodLister     listerv1alpha1.PodLister
	Users         access.UserProvider
	JWTSigningKey []byte
}

// InitializeResources binds startup dependencies and loads image history.
// Call before serving requests; it does not start background workers.
func (g *Gateway) InitializeResources(deps Dependencies) error {
	g.kubeClient = deps.KubeClient
	g.rawClient = deps.RawClient
	g.podLister = deps.PodLister
	g.users = deps.Users
	g.jwtSigningKey = deps.JWTSigningKey
	g.accessors = registerAccessors(g.kubeClient)
	return g.initializeImageUsage()
}

type archiveService interface {
	archiveapi.Reader
	archiveapi.JobTagReader
	RestoreJob(context.Context, archiveapi.Scope, string) (*rlarkiov1alpha1.Job, error)
}

// SetServerTransport binds the Server transport before serving requests.
func (g *Gateway) SetServerTransport(transport *http.Transport) {
	g.serverTransport = transport
	if g.config.CoreArchive || g.config.DBConfigPath != "" {
		g.archiveClient = coreclient.New(g.config.ServerAddress, transport)
	}
}
