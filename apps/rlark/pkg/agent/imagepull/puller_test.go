package imagepull

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr/testr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	clientfeatures "k8s.io/client-go/features"
	clientfeaturestesting "k8s.io/client-go/features/testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// newTestPuller builds a Puller wired to a fake runtime and (optionally) a
// fake local Kubernetes client. Workers are NOT started; tests drain p.jobs
// synchronously via drain to keep behavior deterministic.
func newTestPuller(t *testing.T, runtime ImagePuller, agentType rlarkv1alpha1.AgentType, nodeName string, kube *fake.Clientset) *Puller {
	t.Helper()
	p := &Puller{
		log:         testr.New(t),
		runtime:     runtime,
		agentType:   agentType,
		nodeName:    nodeName,
		localKube:   kube,
		states:      make(map[types.UID]*taskState),
		inflight:    make(map[string]struct{}),
		jobs:        make(chan pullJob, jobsBuffer),
		progressMap: make(map[string]*imageProgressState),
	}
	return p
}

// drain processes all queued pull jobs synchronously so tests can assert on
// what was actually pulled.
func drain(t *testing.T, p *Puller) {
	t.Helper()
	for {
		select {
		case job := <-p.jobs:
			p.processJob(context.Background(), job)
		default:
			return
		}
	}
}

func sortedPulled(f *fakeExecPuller) []string {
	out := append([]string(nil), f.pulled...)
	sort.Strings(out)
	return out
}

func TestMatchNodeSelector(t *testing.T) {
	labels := map[string]string{"disktype": "ssd", "arch": "arm64", "zone": "z1"}
	cases := []struct {
		name     string
		labels   map[string]string
		selector map[string]string
		want     bool
	}{
		{"empty selector matches", labels, nil, true},
		{"exact match", labels, map[string]string{"disktype": "ssd"}, true},
		{"exact mismatch", labels, map[string]string{"disktype": "hdd"}, false},
		{"comma In match", labels, map[string]string{"disktype": "hdd,ssd,nvme"}, true},
		{"comma In mismatch", labels, map[string]string{"disktype": "hdd,nvme"}, false},
		{"comma with spaces", labels, map[string]string{"disktype": " hdd , ssd "}, true},
		{"multi-key AND all match", labels, map[string]string{"disktype": "ssd", "arch": "arm64"}, true},
		{"multi-key AND one fails", labels, map[string]string{"disktype": "ssd", "arch": "amd64"}, false},
		{"missing key fails", labels, map[string]string{"gpu": "true"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := matchNodeSelector(c.labels, c.selector); got != c.want {
				t.Errorf("matchNodeSelector(%v, %v) = %v, want %v", c.labels, c.selector, got, c.want)
			}
		})
	}
}

func TestRuntimeKindMatchesAgent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		kind      rlarkv1alpha1.RuntimeKind
		agentType rlarkv1alpha1.AgentType
		want      bool
	}{
		{name: "Kubernetes", kind: rlarkv1alpha1.RuntimeKindKubernetes, agentType: rlarkv1alpha1.AgentTypeKubernetes, want: true},
		{name: "Docker", kind: "Docker", agentType: rlarkv1alpha1.AgentTypeDocker, want: true},
		{name: "Raw", kind: "Raw", agentType: rlarkv1alpha1.AgentTypeRaw, want: true},
		{name: "mismatch", kind: rlarkv1alpha1.RuntimeKindKubernetes, agentType: rlarkv1alpha1.AgentTypeDocker, want: false},
		{name: "unknown", kind: "example.io/custom", agentType: rlarkv1alpha1.AgentTypeKubernetes, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := runtimeKindMatchesAgent(tt.kind, tt.agentType); got != tt.want {
				t.Errorf("runtimeKindMatchesAgent(%q, %q) = %v, want %v", tt.kind, tt.agentType, got, tt.want)
			}
		})
	}
}

// mkTask builds a Task whose ResourceVersion and spec Generation both advance
// with rev, which is what a spec change looks like. Status-only writes bump
// only ResourceVersion; tests that need one set Generation explicitly.
func mkTask(uid, rv string, agentType rlarkv1alpha1.AgentType, images []string, selector map[string]string) *rlarkv1alpha1.Task {
	generation, _ := strconv.ParseInt(rv, 10, 64)
	task := &rlarkv1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "t-" + uid,
			Namespace:       "rlark-system",
			UID:             types.UID(uid),
			ResourceVersion: rv,
			Generation:      generation,
		},
		Spec: rlarkv1alpha1.TaskSpec{
			Runtime:   rlarkv1alpha1.TaskRuntimeSpec{Kind: rlarkv1alpha1.RuntimeKind(agentType)},
			Placement: rlarkv1alpha1.TaskPlacementSpec{NodeSelector: selector},
			Workload:  rlarkv1alpha1.TaskWorkloadSpec{Template: &corev1.PodTemplateSpec{}},
		},
	}
	for _, img := range images {
		task.Spec.Workload.Template.Spec.Containers = append(task.Spec.Workload.Template.Spec.Containers, corev1.Container{Image: img})
	}
	return task
}

func TestHandle_DockerPullsAllImages(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine", "redis:7"}, nil))
	drain(t, p)

	if got := sortedPulled(rt); !equalStrings(got, []string{"nginx:alpine", "redis:7"}) {
		t.Errorf("pulled = %v, want [nginx:alpine redis:7]", got)
	}
}

func TestHandle_IdempotentSameResourceVersion(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)
	task := mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil)

	p.handle(task)
	drain(t, p)
	// Second handle with same rv and image already pulled -> no-op.
	p.handle(task)
	drain(t, p)

	if got := sortedPulled(rt); !equalStrings(got, []string{"nginx:alpine"}) {
		t.Errorf("pulled = %v, want single [nginx:alpine]", got)
	}
}

func TestHandle_ResourceVersionChangePullsOnlyNewImages(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)
	p.handle(mkTask("u1", "2", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine", "redis:7"}, nil))
	drain(t, p)

	if got := sortedPulled(rt); !equalStrings(got, []string{"nginx:alpine", "redis:7"}) {
		t.Errorf("pulled = %v, want [nginx:alpine redis:7]", got)
	}
	// nginx pulled exactly once across both events.
	if count := countOccurrences(rt.pulled, "nginx:alpine"); count != 1 {
		t.Errorf("nginx:alpine pulled %d times, want 1", count)
	}
}

func TestHandle_RuntimeKindMismatchSkips(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeKubernetes, "node1", fake.NewSimpleClientset())

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	if len(rt.pulled) != 0 {
		t.Errorf("expected no pulls on agent-type mismatch, got %v", rt.pulled)
	}
}

func TestHandle_NoImagesSkips(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, nil, nil))
	drain(t, p)

	if len(rt.pulled) != 0 {
		t.Errorf("expected no pulls for image-less task, got %v", rt.pulled)
	}
}

func TestHandle_KubernetesNodeSelectorMismatchSkips(t *testing.T) {
	rt := &fakeExecPuller{}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node1", Labels: map[string]string{"disktype": "ssd"}}}
	kube := fake.NewSimpleClientset(node)
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeKubernetes, "node1", kube)

	// Selector asks for hdd; node is ssd -> skip.
	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeKubernetes, []string{"nginx:alpine"}, map[string]string{"disktype": "hdd"}))
	drain(t, p)

	if len(rt.pulled) != 0 {
		t.Errorf("expected no pulls when node selector mismatches, got %v", rt.pulled)
	}
}

func TestHandle_KubernetesNodeSelectorMatchPulls(t *testing.T) {
	rt := &fakeExecPuller{}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node1", Labels: map[string]string{"disktype": "ssd"}}}
	kube := fake.NewSimpleClientset(node)
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeKubernetes, "node1", kube)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeKubernetes, []string{"nginx:alpine"}, map[string]string{"disktype": "ssd"}))
	drain(t, p)

	if got := sortedPulled(rt); !equalStrings(got, []string{"nginx:alpine"}) {
		t.Errorf("expected pull on node-selector match, got %v", got)
	}
}

func TestHandle_KubernetesMissingIdentitySkipsAndRecovers(t *testing.T) {
	rt := &fakeExecPuller{}
	// Unknown local identity cannot justify broadening placement.
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeKubernetes, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeKubernetes, []string{"nginx:alpine"}, map[string]string{"disktype": "ssd"}))
	drain(t, p)

	if got := sortedPulled(rt); len(got) != 0 {
		t.Errorf("expected no pulls without node identity, got %v", got)
	}
	p.nodeName = "node"
	p.localKube = fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Labels: map[string]string{"disktype": "ssd"}}})
	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeKubernetes, []string{"nginx:alpine"}, map[string]string{"disktype": "ssd"}))
	drain(t, p)
	if got := sortedPulled(rt); !equalStrings(got, []string{"nginx:alpine"}) {
		t.Fatalf("recovery pulls=%v", got)
	}
}

func TestHandle_ImageExistsShortCircuitsPull(t *testing.T) {
	rt := &fakeExecPuller{exists: map[string]bool{"nginx:alpine": true}}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	if len(rt.pulled) != 0 {
		t.Errorf("expected no pull when image already exists, got %v", rt.pulled)
	}
	// State should still record it as pulled so subsequent events skip.
	if !pulledFor(t, p, "u1", "nginx:alpine") {
		t.Errorf("expected image marked pulled in task state")
	}
}

func TestHandle_ImageExistsClearsStaleProgress(t *testing.T) {
	rt := &fakeExecPuller{exists: map[string]bool{"nginx:alpine": true}}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	// Simulate an entry left behind by an earlier pull that never reported its
	// cleanup (patch failure or agent restart). A cloned Job that reuses this
	// image must not keep showing it.
	p.progressMu.Lock()
	p.progressMap["nginx:alpine"] = &imageProgressState{
		image: "nginx:alpine", downloaded: 512, total: 1024, status: "pulling",
	}
	p.progressMu.Unlock()

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	if got := fakePatcher.callCount(); got != 1 {
		t.Fatalf("expected 1 progress report to clear the stale entry, got %d", got)
	}
	if got := fakePatcher.lastProgress(); len(got) != 0 {
		t.Errorf("expected an empty progress report, got %v", got)
	}
	p.progressMu.Lock()
	_, exists := p.progressMap["nginx:alpine"]
	p.progressMu.Unlock()
	if exists {
		t.Error("expected stale progress entry to be removed")
	}
}

func TestHandle_PullFailureDoesNotMarkPulled(t *testing.T) {
	rt := &fakeExecPuller{pullFn: func(string) error { return context.DeadlineExceeded }}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	if pulledFor(t, p, "u1", "nginx:alpine") {
		t.Errorf("expected image NOT marked pulled on failure")
	}
}

func TestDeleteClearsState(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)
	task := mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil)

	p.handle(task)
	drain(t, p)
	p.onDelete(task)

	// After delete, re-handling dispatches again (state was cleared).
	p.handle(task)
	drain(t, p)

	if count := countOccurrences(rt.pulled, "nginx:alpine"); count != 2 {
		t.Errorf("expected image pulled twice (once before delete, once after), got %d", count)
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	// Give workers a moment to start, then cancel.
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("Run returned %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancel")
	}
}

func TestRunClearsStaleProgressOnStartup(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for fakePatcher.callCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}

	// The previous process may have left entries on the Node status; an empty
	// report at startup removes them.
	if fakePatcher.callCount() == 0 {
		t.Fatal("expected an empty progress report at startup")
	}
	if got := fakePatcher.lastProgress(); len(got) != 0 {
		t.Errorf("expected startup report to contain no progress, got %v", got)
	}
}

// --- helpers ---

func pulledFor(t *testing.T, p *Puller, uid, image string) bool {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.states[types.UID(uid)]
	if !ok {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	_, exists := st.pulled[image]
	return exists
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func countOccurrences(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}

// --- progress patcher tests ---

type fakeProgressPatcher struct {
	mu         sync.Mutex
	calls      int
	err        error
	failures   int
	progresses []rlarkv1alpha1.PullProgress
}

func (f *fakeProgressPatcher) PatchPullProgress(ctx context.Context, nodeName, namespace string, progresses []rlarkv1alpha1.PullProgress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.progresses = append([]rlarkv1alpha1.PullProgress(nil), progresses...)
	if f.failures > 0 {
		f.failures--
		return fmt.Errorf("transient patch failure")
	}
	return f.err
}

func (f *fakeProgressPatcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeProgressPatcher) lastProgress() []rlarkv1alpha1.PullProgress {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.progresses
}

func TestReportProgressRetriesTransientFailure(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	patcher := &fakeProgressPatcher{failures: 1}
	p.patcher = patcher
	p.mgmtNS = "test-ns"

	p.reportProgress(context.Background(), nil)

	if got := patcher.callCount(); got != 2 {
		t.Fatalf("expected 2 patch attempts, got %d", got)
	}
}

func TestReportProgressStopsAfterMaxAttempts(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	patcher := &fakeProgressPatcher{err: fmt.Errorf("permanent failure")}
	p.patcher = patcher
	p.mgmtNS = "test-ns"

	p.reportProgress(context.Background(), nil)

	if got := patcher.callCount(); got != progressReportAttempts {
		t.Fatalf("expected %d patch attempts, got %d", progressReportAttempts, got)
	}
}

func TestBuildPullProgressMergePatch(t *testing.T) {
	progresses := []rlarkv1alpha1.PullProgress{
		{Image: "nginx:alpine", Downloaded: 1024, Total: 2048, Speed: 100, Status: "pulling"},
	}
	patch, err := buildPullProgressMergePatch(progresses)
	if err != nil {
		t.Fatalf("buildPullProgressMergePatch returned error: %v", err)
	}
	if len(patch) == 0 {
		t.Error("expected non-empty patch")
	}
}

func TestProgressReporterStoring(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	p.patcher = &fakeProgressPatcher{}
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")
	reporter(Progress{Image: "nginx:alpine", Downloaded: 512, Total: 1024, Speed: 50, Status: "pulling"})

	p.progressMu.Lock()
	state, ok := p.progressMap["nginx:alpine"]
	p.progressMu.Unlock()
	if !ok {
		t.Fatal("expected progress state to be stored")
	}
	if state.downloaded != 512 {
		t.Errorf("downloaded = %d, want 512", state.downloaded)
	}
	if state.total != 1024 {
		t.Errorf("total = %d, want 1024", state.total)
	}
}

func TestProgressReporterCompletionTriggersReport(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")
	reporter(Progress{Image: "nginx:alpine", Status: "completed"})

	if fakePatcher.calls < 1 {
		t.Error("expected progress report to be called on completion")
	}
}

func TestProgressReporterNoPatcherNoReport(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	// patcher is nil, nodeName is set -> should not panic

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")
	reporter(Progress{Image: "nginx:alpine", Status: "completed"})
	// should not panic
}

func TestProgressReporterNoNodeNameNoReport(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")
	reporter(Progress{Image: "nginx:alpine", Status: "completed"})

	if fakePatcher.calls != 0 {
		t.Error("expected no report when nodeName is empty")
	}
}

func TestProgressReporterChangeDetection(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")

	// First report: should always report
	reporter(Progress{Image: "nginx:alpine", Downloaded: 100, Total: 1000, Speed: 10, Status: "pulling", Message: "fetching: 10.0%"})
	if fakePatcher.calls != 1 {
		t.Errorf("expected 1 call, got %d", fakePatcher.calls)
	}

	// Same data: should not report (no change)
	reporter(Progress{Image: "nginx:alpine", Downloaded: 100, Total: 1000, Speed: 10, Status: "pulling", Message: "fetching: 10.0%"})
	if fakePatcher.calls != 1 {
		t.Errorf("expected still 1 call (no change), got %d", fakePatcher.calls)
	}

	// Changed data but throttle not elapsed: should not report yet
	reporter(Progress{Image: "nginx:alpine", Downloaded: 200, Total: 1000, Speed: 20, Status: "pulling", Message: "fetching: 20.0%"})
	if fakePatcher.calls != 1 {
		t.Errorf("expected still 1 call (throttle not elapsed), got %d", fakePatcher.calls)
	}

	// Status change is a terminal state transition: always reports
	reporter(Progress{Image: "nginx:alpine", Status: "failed", Message: "pull failed"})
	if fakePatcher.calls != 2 {
		t.Errorf("expected 2 calls (terminal always reports), got %d", fakePatcher.calls)
	}
}

func TestProgressReporterThrottleAllowsChange(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")

	// First report
	reporter(Progress{Image: "nginx:alpine", Downloaded: 100, Total: 1000, Speed: 10, Status: "pulling", Message: "fetching: 10.0%"})
	if fakePatcher.calls != 1 {
		t.Errorf("expected 1 call, got %d", fakePatcher.calls)
	}

	// Wait for throttle to pass
	time.Sleep(progressReportThrottle + 10*time.Millisecond)

	// Changed data after throttle: should report
	reporter(Progress{Image: "nginx:alpine", Downloaded: 200, Total: 1000, Speed: 20, Status: "pulling", Message: "fetching: 20.0%"})
	if fakePatcher.calls != 2 {
		t.Errorf("expected 2 calls (changed + throttle elapsed), got %d", fakePatcher.calls)
	}
}

func TestProgressReporterFailedStatus(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	reporter := p.makeProgressReporter(context.Background(), "nginx:alpine")
	reporter(Progress{Image: "nginx:alpine", Status: "failed", Message: "pull failed: context deadline exceeded"})

	if fakePatcher.calls < 1 {
		t.Error("expected progress report to be called on failure")
	}
}

func TestCleanupProgress(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	// Add some progress state
	p.progressMu.Lock()
	p.progressMap["nginx:alpine"] = &imageProgressState{
		image: "nginx:alpine", downloaded: 100, total: 1000, status: "completed",
	}
	p.progressMap["redis:7"] = &imageProgressState{
		image: "redis:7", downloaded: 500, total: 2000, status: "pulling",
	}
	p.progressMu.Unlock()

	// Clean up one image
	p.cleanupProgress(context.Background(), "nginx:alpine")

	p.progressMu.Lock()
	_, exists := p.progressMap["nginx:alpine"]
	remaining := len(p.progressMap)
	p.progressMu.Unlock()

	if exists {
		t.Error("expected nginx:alpine to be removed from progress map")
	}
	if remaining != 1 {
		t.Errorf("expected 1 remaining entry, got %d", remaining)
	}

	// Clean up last image: reportProgress is called with an empty list so the
	// management Node CR's pullProgress field is cleared of stale entries.
	fakePatcher.calls = 0
	p.cleanupProgress(context.Background(), "redis:7")
	if fakePatcher.calls != 1 {
		t.Errorf("expected 1 report to clear stale entries when progress map becomes empty, got %d calls", fakePatcher.calls)
	}
}

func TestProgressMapCleanupOnProcessJobComplete(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	// After successful pull + cleanup, progressMap should be empty
	p.progressMu.Lock()
	count := len(p.progressMap)
	p.progressMu.Unlock()

	if count != 0 {
		t.Errorf("expected progressMap to be empty after cleanup, got %d entries", count)
	}
}

func TestProgressMapCleanupOnProcessJobFailure(t *testing.T) {
	rt := &fakeExecPuller{pullFn: func(string) error { return context.DeadlineExceeded }}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	fakePatcher := &fakeProgressPatcher{}
	p.patcher = fakePatcher
	p.mgmtNS = "test-ns"

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	// After failed pull + cleanup, progressMap should be empty
	p.progressMu.Lock()
	count := len(p.progressMap)
	p.progressMu.Unlock()

	if count != 0 {
		t.Errorf("expected progressMap to be empty after cleanup on failure, got %d entries", count)
	}
}

func TestDispatchDeduplicatesInflightImage(t *testing.T) {
	rt := &fakeExecPuller{}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "", nil)

	// Two Task events (e.g. an update followed by an informer resync) arrive
	// before the first monitor runs. Only one monitor may be queued, otherwise
	// resyncs exhaust the worker pool with duplicate monitors for one image.
	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	p.handle(mkTask("u1", "2", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))

	if got := len(p.jobs); got != 1 {
		t.Fatalf("queued jobs = %d, want 1", got)
	}

	drain(t, p)

	p.mu.Lock()
	inflight := len(p.inflight)
	p.mu.Unlock()
	if inflight != 0 {
		t.Errorf("inflight = %d after the job finished, want 0", inflight)
	}
	if got := countOccurrences(rt.pulled, "nginx:alpine"); got != 1 {
		t.Errorf("nginx:alpine monitored %d times, want 1", got)
	}
}

func TestProcessJob_IdleMonitorClearsProgressAndCanBeRearmed(t *testing.T) {
	attempts := 0
	rt := &fakeExecPuller{pullFn: func(string) error {
		attempts++
		return fmt.Errorf("stopped monitoring: %w", ErrPullMonitorIdle)
	}}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	p.patcher = &fakeProgressPatcher{}
	p.mgmtNS = "test-ns"

	p.handle(mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)

	// An abandoned monitor must not leave a stale "pulling" entry behind, and
	// must not claim the image was pulled.
	p.progressMu.Lock()
	count := len(p.progressMap)
	p.progressMu.Unlock()
	if count != 0 {
		t.Errorf("progressMap has %d entries after an idle monitor, want 0", count)
	}
	if pulledFor(t, p, "u1", "nginx:alpine") {
		t.Error("expected image NOT marked pulled after an idle monitor")
	}

	// A later Task event re-arms monitoring for the same image.
	p.handle(mkTask("u1", "2", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)
	if attempts != 2 {
		t.Errorf("pull attempts = %d, want 2 (monitoring re-armed by a later event)", attempts)
	}
}

func TestHandle_RearmingIsBoundedPerTaskGeneration(t *testing.T) {
	attempts := 0
	rt := &fakeExecPuller{pullFn: func(string) error {
		attempts++
		return fmt.Errorf("stopped monitoring: %w", ErrPullMonitorIdle)
	}}
	p := newTestPuller(t, rt, rlarkv1alpha1.AgentTypeDocker, "node1", nil)
	p.patcher = &fakeProgressPatcher{}
	p.mgmtNS = "test-ns"

	// Re-evaluating the same Task generation keeps re-arming monitoring, but only
	// up to the budget: an image that nothing pulls on this node must not flap
	// its Node status entry forever.
	task := mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil)
	for i := 0; i < maxMonitorRearms+3; i++ {
		p.handle(task)
		drain(t, p)
	}
	if attempts != maxMonitorRearms {
		t.Fatalf("pull attempts = %d, want %d", attempts, maxMonitorRearms)
	}

	// A status-only write bumps ResourceVersion but not the spec generation. The
	// budget must stay exhausted, otherwise a long-lived task whose status is
	// rewritten continuously keeps re-arming monitoring forever.
	statusUpdate := task.DeepCopy()
	statusUpdate.ResourceVersion = "2"
	for i := 0; i < 5; i++ {
		statusUpdate.ResourceVersion = statusUpdate.ResourceVersion + "0"
		p.handle(statusUpdate)
		drain(t, p)
	}
	if attempts != maxMonitorRearms {
		t.Fatalf("pull attempts = %d after status-only updates, want %d", attempts, maxMonitorRearms)
	}

	// A new spec generation is new desired state and resets the budget.
	p.handle(mkTask("u1", "3", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	drain(t, p)
	if attempts != maxMonitorRearms+1 {
		t.Errorf("pull attempts = %d, want %d after a new spec generation", attempts, maxMonitorRearms+1)
	}
}

// --- informer-driven recovery ---

// taskListerWatcher is a minimal ListerWatcher so tests can drive a real
// SharedIndexInformer. Recovery after monitoring was abandoned has to be
// observable through the informer entry points the agent actually uses, not
// only through a direct handle() call.
type taskListerWatcher struct {
	initial *rlarkv1alpha1.TaskList
	watcher *watch.FakeWatcher
}

func (lw *taskListerWatcher) List(options metav1.ListOptions) (runtime.Object, error) {
	return lw.initial.DeepCopy(), nil
}

func (lw *taskListerWatcher) Watch(options metav1.ListOptions) (watch.Interface, error) {
	return lw.watcher, nil
}

// idleMonitorCounter is a runtime whose monitoring always ends at the end of its
// window, which is what happens when nothing pulls the image on this node.
type idleMonitorCounter struct {
	mu       sync.Mutex
	attempts int
}

func (c *idleMonitorCounter) Pull(ctx context.Context, image string, reporter ProgressReporter) error {
	c.mu.Lock()
	c.attempts++
	c.mu.Unlock()
	return fmt.Errorf("stopped monitoring: %w", ErrPullMonitorIdle)
}

func (c *idleMonitorCounter) ImageExists(ctx context.Context, image string) (bool, error) {
	return false, nil
}

func (c *idleMonitorCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempts
}

// startInformerPuller runs a Puller wired to a real SharedIndexInformer that
// already holds task, and returns the watcher driving further Task events.
func startInformerPuller(t *testing.T, rt ImagePuller, task *rlarkv1alpha1.Task, resync, reeval time.Duration) *watch.FakeWatcher {
	t.Helper()
	// The streaming WatchList path waits for an initial-events bookmark that
	// this fake ListerWatcher does not send, so use the list+watch path.
	clientfeaturestesting.SetFeatureDuringTest(t, clientfeatures.WatchListClient, false)
	fw := watch.NewFake()
	lw := &taskListerWatcher{
		initial: &rlarkv1alpha1.TaskList{
			ListMeta: metav1.ListMeta{ResourceVersion: task.ResourceVersion},
			Items:    []rlarkv1alpha1.Task{*task},
		},
		watcher: fw,
	}
	informer := cache.NewSharedIndexInformer(lw, &rlarkv1alpha1.Task{}, resync, cache.Indexers{})
	p := NewPuller(PullerConfig{
		Runtime:             rt,
		AgentType:           rlarkv1alpha1.AgentTypeDocker,
		NodeName:            "node1",
		ProgressPatcher:     &fakeProgressPatcher{},
		ManagementNamespace: "test-ns",
	}, informer, testr.New(t))
	p.reevalInterval = reeval

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go informer.Run(ctx.Done())
	go func() {
		defer close(stopped)
		_ = p.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		fw.Stop()
		<-stopped
	})
	if !cache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		t.Fatal("informer cache did not sync")
	}
	return fw
}

func waitForAttempts(t *testing.T, rt *idleMonitorCounter, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if rt.count() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pull attempts = %d, want at least %d", rt.count(), want)
}

func TestInformerResyncRearmsAbandonedMonitor(t *testing.T) {
	rt := &idleMonitorCounter{}
	task := mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil)
	// An informer resync delivers an update whose ResourceVersion is unchanged.
	// It must still re-arm monitoring that was abandoned, otherwise recovery
	// would depend on the Task being written again. One second is the smallest
	// resync period a SharedIndexInformer accepts.
	fw := startInformerPuller(t, rt, task, time.Second, 0)

	waitForAttempts(t, rt, maxMonitorRearms)

	// The budget bounds re-arming: further resyncs change nothing.
	time.Sleep(500 * time.Millisecond)
	if got := rt.count(); got != maxMonitorRearms {
		t.Fatalf("pull attempts = %d, want exactly %d", got, maxMonitorRearms)
	}

	// A new Task revision is new desired state and resets the budget.
	fw.Modify(mkTask("u1", "2", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil))
	waitForAttempts(t, rt, maxMonitorRearms+1)
}

func TestPeriodicReevaluationRearmsAbandonedMonitor(t *testing.T) {
	rt := &idleMonitorCounter{}
	task := mkTask("u1", "1", rlarkv1alpha1.AgentTypeDocker, []string{"nginx:alpine"}, nil)
	// Resync is disabled here, which is a supported informer configuration. The
	// periodic re-evaluation of cached Tasks is then the only thing that can
	// recover monitoring, so a pull starting later is still reported.
	startInformerPuller(t, rt, task, 0, 200*time.Millisecond)

	waitForAttempts(t, rt, maxMonitorRearms)

	time.Sleep(500 * time.Millisecond)
	if got := rt.count(); got != maxMonitorRearms {
		t.Fatalf("pull attempts = %d, want exactly %d", got, maxMonitorRearms)
	}
}
