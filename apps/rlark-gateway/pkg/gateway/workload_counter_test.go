package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	rlarkfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/metadata"
	metafake "k8s.io/client-go/metadata/fake"
	"k8s.io/client-go/rest"
	kubetesting "k8s.io/client-go/testing"
)

func TestWorkloadCounterCountsLiveOwnedMetadataAcrossPages(t *testing.T) {
	const target = "te-1234567890abcdef"
	now := metav1.Now()
	item := func(name, owner string) metav1.PartialObjectMetadata {
		return metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{
			Name: name, Labels: map[string]string{coretenant.IDLabel: owner},
		}}
	}
	deleting := item("deleting", target)
	deleting.DeletionTimestamp = &now
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := metav1.PartialObjectMetadataList{TypeMeta: metav1.TypeMeta{APIVersion: "meta.k8s.io/v1", Kind: "PartialObjectMetadataList"}}
		opts := r.URL.Query()
		if opts.Get("limit") == "" {
			t.Error("missing page size")
		}
		if selector := opts.Get("labelSelector"); selector != "" && selector != coretenant.IDLabel+"="+target {
			t.Errorf("unexpected tenant selector %q", selector)
		}
		switch r.URL.Path {
		case "/apis/rlinf.io/v1alpha1/jobs":
			if opts.Get("continue") == "" {
				page.Continue = "second"
				page.Items = []metav1.PartialObjectMetadata{item("labeled", coretenant.DefaultID), item("owned", target), deleting}
			} else {
				page.Items = []metav1.PartialObjectMetadata{
					{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}},
					item("empty-label", ""), item("other", "te-0000000000000000"),
				}
			}
		case "/apis/rlinf.io/v1alpha1/workflows":
			page.Items = []metav1.PartialObjectMetadata{item("workflow", target)}
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(page); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client, err := metadata.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	counter := workloadCounter{resources: client}

	for _, tc := range []struct {
		tenantID        string
		jobs, workflows int
	}{{coretenant.DefaultID, 3, 0}, {target, 1, 1}} {
		jobs, workflows, err := counter.CountTenantWorkloads(t.Context(), tc.tenantID)
		require.NoError(t, err)
		require.Equal(t, tc.jobs, jobs)
		require.Equal(t, tc.workflows, workflows)
	}
}

func TestTenantOverviewFromApplicationStartupRecoversFromCounterFailure(t *testing.T) {
	g := NewGateway(applicationTestConfig(t))
	ctx := t.Context()
	raw := kubefake.NewSimpleClientset()
	resources := metafake.NewSimpleMetadataClient(runtime.NewScheme())
	users, err := g.initializeApplicationData(ctx, raw, resources, "test")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, g.applicationDB.Close()) })
	key, err := access.LoadSigningKey(ctx, raw, "test")
	require.NoError(t, err)
	require.NoError(t, g.handler.InitializeResources(httpapi.Dependencies{
		KubeClient: rlarkfake.NewSimpleClientset(), RawClient: raw, Users: access.NewUserSystemProvider(users), JWTSigningKey: key,
	}))
	operator, err := users.Get(ctx, "admin")
	require.NoError(t, err)
	token, _, err := access.IssueToken(key, time.Hour, operator.ID, operator.Username, operator.Role)
	require.NoError(t, err)
	router := gin.New()
	g.RegisterRoutes(router)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	created := request(http.MethodPost, "/api/v1/tenants", `{"displayName":"OverviewTest","ownerUsername":"user"}`)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var owner struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &owner))
	require.NotEmpty(t, owner.ID)
	outage := true
	resources.PrependReactor("list", "*", func(action kubetesting.Action) (bool, runtime.Object, error) {
		if outage && action.GetResource().Resource == "workflows" {
			return true, nil, errors.New("workflow list unavailable")
		}
		list := &metav1.List{Items: []runtime.RawExtension{{Object: &metav1.PartialObjectMetadata{
			ObjectMeta: metav1.ObjectMeta{Name: "owned", Labels: map[string]string{coretenant.IDLabel: owner.ID}},
		}}}}
		return true, list, nil
	})
	path := "/api/v1/tenants/" + owner.ID + "/overview"
	require.Equal(t, http.StatusServiceUnavailable, request(http.MethodGet, path, "").Code)
	outage = false
	response := request(http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var stats struct {
		Jobs      int `json:"jobs"`
		Workflows int `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &stats))
	require.Equal(t, 1, stats.Jobs)
	require.Equal(t, 1, stats.Workflows)
}
