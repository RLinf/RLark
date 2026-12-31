package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const gatewayManager = "rlark-gateway"
const sshManagerConfigVersion = "gateway.rlark.io/v1alpha1"

type sshManagerConfig struct {
	APIVersion string    `json:"apiVersion"`
	OwnerID    string    `json:"ownerID"`
	Name       string    `json:"name"`
	Notes      string    `json:"notes,omitempty"`
	Access     sshAccess `json:"access"`
}
type sshAccess struct {
	Login   string `json:"login"`
	Forward string `json:"forward"`
}

var sshOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func validKeyName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 128 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func personalPolicy(active bool) security.SSHAccessPolicy {
	if !active {
		return security.SSHAccessPolicy{}
	}
	return security.SSHAccessPolicy{LoginPodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{security.AuthorizedKeyLabel: "true"}}}
}

func personalLogin(owner string) string { return "account:" + owner }

func personalInput(owner string, req createSSHUserKeyRequest) (security.CreateKey, error) {
	if !sshOwnerPattern.MatchString(owner) || !validKeyName(req.Name) {
		return security.CreateKey{}, security.ErrInvalid
	}
	cfg := sshManagerConfig{APIVersion: sshManagerConfigVersion, OwnerID: owner, Name: req.Name, Notes: req.Notes, Access: sshAccess{Login: "authorizedKeys", Forward: "none"}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return security.CreateKey{}, err
	}
	return security.ValidateCreate(security.CreateKey{LoginName: personalLogin(owner), PublicKey: req.PublicKey, ManagedBy: gatewayManager, ManagerRef: req.Name, ManagerConfig: raw, AccessPolicy: personalPolicy(true)})
}

func readConfig(k security.Key) (sshManagerConfig, error) {
	var cfg sshManagerConfig
	if k.ManagedBy != gatewayManager || k.Version == "" || json.Unmarshal(k.ManagerConfig, &cfg) != nil || cfg.APIVersion != sshManagerConfigVersion || cfg.Access != (sshAccess{Login: "authorizedKeys", Forward: "none"}) || !sshOwnerPattern.MatchString(cfg.OwnerID) || !validKeyName(cfg.Name) || k.LoginName != personalLogin(cfg.OwnerID) || cfg.Name != k.ManagerRef {
		return sshManagerConfig{}, security.ErrConflict
	}
	return cfg, nil
}

func sshItem(scope string, k security.Key) (sshUserKeyItem, error) {
	if k.TenantID != scope {
		return sshUserKeyItem{}, security.ErrConflict
	}
	cfg, err := readConfig(k)
	if err != nil {
		return sshUserKeyItem{}, err
	}
	return sshUserKeyItem{ID: k.ID, OwnerID: cfg.OwnerID, Name: cfg.Name, User: cfg.Name, PublicKey: k.PublicKey, AddedAt: k.CreatedAt, LoginName: k.LoginName, Status: &k.Status, Notes: cfg.Notes}, nil
}

// keyManager is the management subset of the Core credential API.
type keyManager interface {
	ListPublicKeys(ctx context.Context, scope, login string, limit, offset int) (*security.PublicKeyPage, error)
	GetPublicKey(ctx context.Context, scope, id string) (*security.Key, error)
	Create(ctx context.Context, scope string, input security.CreateKey) (*security.Key, error)
	Update(ctx context.Context, scope, id, version string, input security.CreateKey) error
	DeletePublicKey(ctx context.Context, scope, id, version string) error
}

func (g *Gateway) keyManager() (keyManager, error) {
	if g.config.CoreSecurity {
		return remoteKeys{g}, nil
	}
	if g.rawClient == nil {
		return nil, errors.New("SSH key store unavailable")
	}
	return security.NewSecretKeys(g.rawClient.CoreV1().Secrets(g.managementNamespace())), nil
}

type remoteKeys struct{ g *Gateway }

func publicKeysPath(scope string) string {
	return "/api/core/v1/tenants/" + url.PathEscape(scope) + "/ssh-public-keys"
}

func (r remoteKeys) call(ctx context.Context, method, path string, query url.Values, input, output any, version string) error {
	data, status, err := r.g.callVersionedCoreSecurity(ctx, method, path, query, input, version)
	if err != nil {
		return err
	}
	switch status {
	case 400:
		return security.ErrInvalid
	case 404:
		return security.ErrNotFound
	case 409:
		return security.ErrConflict
	case 200, 201, 204:
		if output != nil {
			return json.Unmarshal(data, output)
		}
		return nil
	default:
		return fmt.Errorf("SSH credential request returned HTTP %d", status)
	}
}

func (r remoteKeys) ListPublicKeys(ctx context.Context, scope, login string, limit, offset int) (*security.PublicKeyPage, error) {
	var p security.PublicKeyPage
	query := url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	if login != "" {
		query.Set("subject", login)
	}
	err := r.call(ctx, http.MethodGet, publicKeysPath(scope), query, nil, &p, "")
	return &p, err
}

func (r remoteKeys) GetPublicKey(ctx context.Context, scope, id string) (*security.Key, error) {
	var k security.Key
	err := r.call(ctx, http.MethodGet, publicKeysPath(scope)+"/"+url.PathEscape(id), nil, nil, &k, "")
	return &k, err
}

func (r remoteKeys) Create(ctx context.Context, scope string, input security.CreateKey) (*security.Key, error) {
	var k security.Key
	err := r.call(ctx, http.MethodPost, publicKeysPath(scope), nil, input, &k, "")
	return &k, err
}

func (r remoteKeys) Update(ctx context.Context, scope, id, version string, input security.CreateKey) error {
	return r.call(ctx, http.MethodPatch, publicKeysPath(scope)+"/"+url.PathEscape(id), nil, input, nil, version)
}

func (r remoteKeys) DeletePublicKey(ctx context.Context, scope, id, version string) error {
	return r.call(ctx, http.MethodDelete, publicKeysPath(scope)+"/"+url.PathEscape(id), nil, nil, nil, version)
}

func listSSHKeys(ctx context.Context, store keyManager, scope, login string) ([]security.Key, error) {
	var keys []security.Key
	for {
		p, err := store.ListPublicKeys(ctx, scope, login, 100, len(keys))
		if err != nil {
			return nil, err
		}
		for _, k := range p.Items {
			if k.TenantID != scope || k.Version == "" || k.ID == "" {
				return nil, errors.New("unverified SSH registration")
			}
			keys = append(keys, k)
		}
		if !p.HasMore {
			return keys, nil
		}
		if len(p.Items) == 0 {
			return nil, errors.New("invalid SSH key page")
		}
	}
}

func (g *Gateway) sshCatalog(c *gin.Context, scope, login string) ([]sshUserKeyItem, bool) {
	store, err := g.keyManager()
	if err != nil {
		sshError(c, err)
		return nil, false
	}
	keys, err := listSSHKeys(c.Request.Context(), store, scope, login)
	if err != nil {
		sshError(c, err)
		return nil, false
	}
	items := []sshUserKeyItem{}
	for _, k := range keys {
		if k.ManagedBy != gatewayManager {
			continue
		}
		item, err := sshItem(scope, k)
		if err != nil {
			// The envelope was verified by listSSHKeys. Leave an unknown
			// manager format untouched and exclude it from workload admission.
			log.FromContext(c.Request.Context()).Error(err, "Skipping incompatible SSH key configuration", "tenant", scope, "key_id", k.ID)
			continue
		}
		items = append(items, item)
	}
	return items, true
}
