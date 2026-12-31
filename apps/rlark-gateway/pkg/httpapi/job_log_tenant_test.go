package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/logquery"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

func TestSelectedTenantGuardsInteractiveWorkloadEndpoints(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	meta := metav1.ObjectMeta{Name: "empty-workload", Labels: map[string]string{tenant.IDLabel: testTenantA}}
	pod := &rlarkv1.Pod{ObjectMeta: *meta.DeepCopy()}
	pod.Namespace = "rlark-cluster"
	g := newMatrixGateway(t, stores, &rlarkv1.Job{ObjectMeta: *meta.DeepCopy()}, pod)
	// This user belongs to both tenants. Switching the selection must limit the
	// interactive endpoints even though the user could select either tenant.
	r := tenantWriteTestRouter(t, g, matrixSubjectB, "user", func(r *gin.Engine) {
		r.GET("/jobs/:name/logs", g.rlinfv1alpha1JobLogs)
		r.GET("/jobs/:name/logs/label-values", g.rlinfv1alpha1JobLogLabelValues)
		r.GET("/pods/:name/terminal", g.handlePodTerminal)
	})
	for _, url := range []string{"/jobs/empty-workload/logs", "/jobs/empty-workload/logs/label-values", "/pods/empty-workload/terminal"} {
		rec := performJSONRequestWithTenant(t, r, http.MethodGet, url, nil, testTenantB)
		require.Equal(t, http.StatusNotFound, rec.Code, url)
		require.Equal(t, CodeResourceNotFound, decodeErrorCode(t, rec.Body.Bytes()))
	}
	rec := performJSONRequestWithTenant(t, r, http.MethodGet, "/jobs/empty-workload/logs", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "\"source\":\"pod\"")
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, "/pods/empty-workload/terminal", nil, testTenantA)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

type captureJobQuery struct {
	query              logquery.Query
	result             logquery.Result
	labelFilters       map[string]string
	labelFrom, labelTo time.Time
}

func (c *captureJobQuery) Query(_ context.Context, q logquery.Query) (*logquery.Result, error) {
	c.query = q
	return &c.result, nil
}
func (c *captureJobQuery) LabelValues(_ context.Context, _ string, from, to time.Time, filters map[string]string) ([]string, error) {
	c.labelFrom, c.labelTo = from, to
	c.labelFilters = filters
	return []string{"actor-0"}, nil
}

func TestHistoricalJobQueryBindsOwnerAndJob(t *testing.T) {
	q := &captureJobQuery{}
	_, err := (&Gateway{}).queryJobLogsFromBackend(t.Context(), q, "job-a", testTenantA, time.Now(), time.Now(), "task-a", "pod-a", "training complete", "", true, 1)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"tenant": testTenantA, "job": "job-a", "task": "task-a", "pod": "pod-a", "container": "main"}, q.query.Labels)
	require.Equal(t, "training complete", q.query.Text)
	require.Empty(t, q.query.Raw)
}

func TestRunningJobLogsWithEmptyBackend(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	job := &rlarkv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "training", UID: "job-uid", Labels: map[string]string{tenant.IDLabel: testTenantA},
	}}
	job.Status.Phase = rlarkv1.JobPhaseRunning
	task := &rlarkv1.Task{ObjectMeta: metav1.ObjectMeta{
		Namespace: "rlark-cluster", Name: "training-worker", UID: "task-uid",
		Labels: map[string]string{tenant.IDLabel: testTenantA, taskJobLabel: utils.ParentLabelValue(job.Name), "rlinf.io/job-uid": string(job.UID)},
	}}
	pod := &rlarkv1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: task.Namespace, Name: "local-uid",
		Labels: map[string]string{tenant.IDLabel: testTenantA, rlarkv1.PodLabelTaskName: utils.ParentLabelValue(task.Name), rlarkv1.PodLabelTaskUID: string(task.UID)},
	}, Spec: rlarkv1.PodSpec{TaskName: task.Name, TaskNamespace: task.Namespace, PodNamespace: "ns-" + testTenantA, PodName: "worker-0"}}
	pod.Status.Phase = rlarkv1.PodPhaseRunning
	stale := pod.DeepCopy()
	stale.Name, stale.Spec.PodName = "old-uid", "worker-1"
	stale.Labels[rlarkv1.PodLabelTaskUID] = "previous-task"
	foreign := pod.DeepCopy()
	foreign.Name, foreign.Spec.PodName = "foreign-uid", "worker-2"
	foreign.Labels[tenant.IDLabel] = testTenantB
	g := newMatrixGateway(t, stores, job, task, pod, stale, foreign)
	q := &captureJobQuery{}
	g.SetApplicationSettings(&settingsFixture{raw: []byte(`{"log":{"backend":"sls"}}`)})
	g.logQuerierCache.put("sls/map[]", q)
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reads.Add(1)
		params := req.URL.Query()
		if req.URL.Path != "/api/proxy/cluster/api/kubernetes/api/v1/namespaces/"+pod.Spec.PodNamespace+"/pods/worker-0/log" ||
			params.Get("tailLines") != "1000" || params.Get("container") != "main" || params.Get("timestamps") != "true" {
			t.Errorf("unexpected Pod read: %s", req.URL)
		}
		if _, err := io.WriteString(w, "2026-05-01T09:59:59Z old\n2026-05-01T18:00:00.005+08:00 training started\nmalformed\n2026-05-01T11:00:01Z late\n"); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	g.config.ServerAddress = server.URL
	g.serverTransport = &http.Transport{}
	router := tenantWriteTestRouter(t, g, matrixSubjectB, "user", func(r *gin.Engine) {
		r.GET("/jobs/:name/logs", g.rlinfv1alpha1JobLogs)
	})
	const url = "/jobs/training/logs?from=2026-05-01T10:00:00Z&to=2026-05-01T11:00:00Z"
	get := func(extra string) string {
		t.Helper()
		rec := performJSONRequestWithTenant(t, router, http.MethodGet, url+extra, nil, testTenantA)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}
	require.JSONEq(t, `{"source":"pod","pods":[{"taskName":"training-worker","podName":"worker-0","phase":"Running","node":"","logs":"training started\n"}]}`, get("&task=training-worker"))
	require.Equal(t, int32(1), reads.Load())
	require.Equal(t, testTenantA, q.query.Labels["tenant"])
	require.Equal(t, job.Name, q.query.Labels["job"])
	q.result.HasMore = true
	require.Contains(t, get(""), `"source":"backend"`)
	q.result.HasMore = false
	for _, extra := range []string{"&task=another", "&pod=another", "&query=missing", "&cursor=next"} {
		require.NotContains(t, get(extra), "training started")
	}
	require.Equal(t, http.StatusNotFound, performJSONRequestWithTenant(t, router, http.MethodGet, url, nil, testTenantB).Code)
	q.result.Entries = []logquery.Entry{{Line: "indexed"}}
	require.Contains(t, get(""), "indexed")
	q.result.Entries = nil
	job.Status.Phase = rlarkv1.JobPhaseStopped
	_, err := g.kubeClient.RlinfV1alpha1().Jobs().Update(t.Context(), job, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Contains(t, get(""), `"source":"backend"`)
	require.NoError(t, g.kubeClient.RlinfV1alpha1().Jobs().Delete(t.Context(), job.Name, metav1.DeleteOptions{}))
	saved, err := json.Marshal(job)
	require.NoError(t, err)
	g.archiveClient = &fakeArchive{object: saved}
	require.Contains(t, get(""), `"source":"backend"`)
	require.Equal(t, int32(1), reads.Load())
}

func TestStoppedJobLogsWithoutLiveWorkers(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	job := &rlarkv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "training", UID: "job-uid", Labels: map[string]string{tenant.IDLabel: testTenantA}}}
	job.Status.Phase = rlarkv1.JobPhaseStopped
	g := newMatrixGateway(t, stores, job)
	q := &captureJobQuery{result: logquery.Result{Entries: []logquery.Entry{{Line: "final checkpoint", Labels: map[string]string{"task": "training-actor", "pod": "actor-0"}}}}}
	g.SetApplicationSettings(&settingsFixture{raw: []byte(`{"log":{"backend":"sls"}}`)})
	g.logQuerierCache.put("sls/map[]", q)
	r := tenantWriteTestRouter(t, g, matrixSubjectB, "user", func(r *gin.Engine) {
		r.GET("/jobs/:name/logs", g.rlinfv1alpha1JobLogs)
		r.GET("/jobs/:name/logs/label-values", g.rlinfv1alpha1JobLogLabelValues)
	})
	const path = "/jobs/training/logs"
	const window = "?task=training-actor&from=2026-05-01T10:00:00Z&to=2026-05-01T11:00:00Z"
	rec := performJSONRequestWithTenant(t, r, http.MethodGet, path+"/label-values"+window+"&label=pod", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"values":["actor-0"]}`, rec.Body.String())
	require.Equal(t, map[string]string{"tenant": testTenantA, "job": "training", "task": "training-actor"}, q.labelFilters)
	start := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	require.Equal(t, start, q.labelFrom)
	require.Equal(t, start.Add(time.Hour), q.labelTo)
	before := time.Now()
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, path+"/label-values", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, time.Hour, q.labelTo.Sub(q.labelFrom))
	require.False(t, q.labelTo.Before(before))
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, path+"/label-values?from=2020-01-01T00:00:00Z", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), q.labelFrom)
	require.False(t, q.labelTo.Before(before))
	require.False(t, q.labelTo.After(time.Now()))
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, path+"/label-values?to=2026-05-01T11:00:00Z", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, start, q.labelFrom)
	require.Equal(t, start.Add(time.Hour), q.labelTo)
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, path+"/label-values?from=2026-05-01T12:00:00Z&to=2026-05-01T11:00:00Z", nil, testTenantA)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec = performJSONRequestWithTenant(t, r, http.MethodGet, path+window+"&pod=actor-0", nil, testTenantA)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "final checkpoint")
	require.Equal(t, map[string]string{"tenant": testTenantA, "job": "training", "task": "training-actor", "pod": "actor-0", "container": "main"}, q.query.Labels)
	for _, url := range []string{path + window, path + "/label-values" + window} {
		rec = performJSONRequestWithTenant(t, r, http.MethodGet, url, nil, testTenantB)
		require.Equal(t, http.StatusNotFound, rec.Code)
	}
}
