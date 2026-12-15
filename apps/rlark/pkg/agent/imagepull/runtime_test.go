package imagepull

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/containerd/content"
	"github.com/containerd/containerd/errdefs"
	"github.com/containerd/containerd/events"
	"github.com/containerd/containerd/images"
	"github.com/go-logr/logr/testr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestRuntimeFor(t *testing.T) {
	cases := []struct {
		in   rlarkv1alpha1.AgentType
		want ContainerRuntime
	}{
		{rlarkv1alpha1.AgentTypeKubernetes, RuntimeContainerd},
		{rlarkv1alpha1.AgentTypeDocker, RuntimeDocker},
		{rlarkv1alpha1.AgentTypeRaw, RuntimeNone},
		{"", RuntimeNone},
		{"unknown", RuntimeNone},
	}
	for _, c := range cases {
		if got := RuntimeFor(c.in); got != c.want {
			t.Errorf("RuntimeFor(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCandidateImageRefs(t *testing.T) {
	cases := []struct {
		image string
		want  []string
	}{
		// Already normalized: only the raw reference is probed.
		{"docker.io/library/nginx:1.25", []string{"docker.io/library/nginx:1.25"}},
		// CRI stores the normalized reference; the raw name must be tried first
		// so an exact match still wins.
		{"pytorch/pytorch:2.3.0", []string{"pytorch/pytorch:2.3.0", "docker.io/pytorch/pytorch:2.3.0"}},
		// Implicit ":latest" is added by CRI normalization.
		{"nginx", []string{"nginx", "docker.io/library/nginx:latest"}},
		// Unparseable references fall back to the raw value.
		{"", []string{""}},
	}
	for _, c := range cases {
		if got := candidateImageRefs(c.image); !slices.Equal(got, c.want) {
			t.Errorf("candidateImageRefs(%q) = %v, want %v", c.image, got, c.want)
		}
	}
}

func TestNewImagePuller(t *testing.T) {
	log := testr.New(t)
	if got := NewImagePuller(RuntimeNone, "", "", log); got != nil {
		t.Errorf("NewImagePuller(RuntimeNone) = %v, want nil", got)
	}
	// containerd.New eagerly dials the socket. Try the system socket and
	// the rootless socket; if neither is accessible, skip the containerd case.
	socketCandidates := []string{
		"/run/containerd/containerd.sock",
		fmt.Sprintf("/run/user/%d/containerd/containerd.sock", os.Getuid()),
	}
	containerdAvailable := false
	for _, socket := range socketCandidates {
		got := NewImagePuller(RuntimeContainerd, socket, "k8s.io", log)
		if got != nil {
			containerdAvailable = true
			break
		}
	}
	if !containerdAvailable {
		t.Skip("no containerd socket accessible, skipping containerd case")
	}
	if got := NewImagePuller(RuntimeDocker, "", "", log); got == nil {
		t.Error("NewImagePuller(RuntimeDocker) = nil, want non-nil")
	}
}

func TestFormatBytes(t *testing.T) {
	cases := []struct {
		bytes int64
		want  string
	}{
		{0, "0B"},
		{512, "512B"},
		{1024, "1.0KB"},
		{1536, "1.5KB"},
		{1048576, "1.0MB"},
		{5242880, "5.0MB"},
		{1073741824, "1.0GB"},
		{3221225472, "3.0GB"},
	}
	for _, c := range cases {
		got := formatBytes(c.bytes)
		if got != c.want {
			t.Errorf("formatBytes(%d) = %q, want %q", c.bytes, got, c.want)
		}
	}
}

// fakeExecPuller is a fake ImagePuller that records pulls and returns canned
// existence results, so puller behavior can be asserted without invoking real
// container runtime CLIs.
type fakeExecPuller struct {
	exists map[string]bool
	pulled []string
	pullFn func(image string) error
}

func (f *fakeExecPuller) Pull(ctx context.Context, image string, reporter ProgressReporter) error {
	if f.pullFn != nil {
		if err := f.pullFn(image); err != nil {
			return err
		}
	}
	f.pulled = append(f.pulled, image)
	if reporter != nil {
		reporter(Progress{Image: image, Status: "completed", Total: 1})
	}
	return nil
}

func (f *fakeExecPuller) ImageExists(ctx context.Context, image string) (bool, error) {
	if f.exists == nil {
		return false, nil
	}
	return f.exists[image], nil
}

func TestDockerPullerMonitorWindowDefault(t *testing.T) {
	p := NewImagePuller(RuntimeDocker, "", "", testr.New(t))
	dp, ok := p.(*dockerPuller)
	if !ok {
		t.Fatalf("NewImagePuller(RuntimeDocker) = %T, want *dockerPuller", p)
	}
	if dp.monitorWindow != defaultPullMonitorWindow {
		t.Errorf("monitorWindow = %s, want %s", dp.monitorWindow, defaultPullMonitorWindow)
	}
}

func TestEffectivePullMonitorWindow(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want time.Duration
	}{
		{0, defaultPullMonitorWindow},
		{-time.Second, defaultPullMonitorWindow},
		{time.Minute, time.Minute},
	}
	for _, c := range cases {
		if got := effectivePullMonitorWindow(c.in); got != c.want {
			t.Errorf("effectivePullMonitorWindow(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestPullMonitorWindowIsAbsolute(t *testing.T) {
	w := newPullMonitorWindow(time.Hour)
	if w.expired() {
		t.Fatal("fresh window must not be expired")
	}

	// The window is measured from its start and nothing extends it.
	w.start = time.Now().Add(-2 * time.Hour)
	if !w.expired() {
		t.Fatal("window must expire once its duration elapsed")
	}
}

func TestPullMonitorWindowErrorIsRecognizable(t *testing.T) {
	err := newPullMonitorWindow(time.Minute).err()
	if !errors.Is(err, ErrPullMonitorIdle) {
		t.Fatalf("err = %v, want it to wrap ErrPullMonitorIdle", err)
	}
	if !strings.Contains(err.Error(), "1m0s") {
		t.Errorf("err = %v, want the monitor window in the message", err)
	}
}

func TestIngestsStartedSince(t *testing.T) {
	since := time.Now()
	statuses := []content.Status{
		{Ref: "layer-sha256:old", StartedAt: since.Add(-time.Minute)},
		{Ref: "layer-sha256:new", StartedAt: since.Add(time.Second)},
		{Ref: "layer-sha256:boundary", StartedAt: since},
	}
	got := ingestsStartedSince(statuses, since)
	var refs []string
	for _, s := range got {
		refs = append(refs, s.Ref)
	}
	want := []string{"layer-sha256:new", "layer-sha256:boundary"}
	if !slices.Equal(refs, want) {
		t.Errorf("ingestsStartedSince() refs = %v, want %v", refs, want)
	}
}

// fakeContainerdClient implements containerdClient so the monitor loop can be
// exercised without a live containerd socket. Only the calls the monitor makes
// are implemented; the embedded interfaces in the fake stores panic if anything
// else is reached, which keeps the fake honest about the used surface.
type fakeContainerdClient struct {
	mu      sync.Mutex
	present map[string]bool
	subCtx  context.Context
	subs    int
	closed  bool

	events chan *events.Envelope
	errs   chan error

	// listFn produces the namespace-wide ingests reported on each poll.
	listFn func() []content.Status
}

func newFakeContainerdClient() *fakeContainerdClient {
	return &fakeContainerdClient{
		present: make(map[string]bool),
		events:  make(chan *events.Envelope, 4),
		errs:    make(chan error, 1),
		listFn:  func() []content.Status { return nil },
	}
}

func (f *fakeContainerdClient) Subscribe(ctx context.Context, filters ...string) (<-chan *events.Envelope, <-chan error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCtx = ctx
	f.subs++
	return f.events, f.errs
}

func (f *fakeContainerdClient) ContentStore() content.Store {
	return fakeContentStore{listFn: func() []content.Status {
		f.mu.Lock()
		fn := f.listFn
		f.mu.Unlock()
		return fn()
	}}
}

func (f *fakeContainerdClient) ImageService() images.Store {
	return fakeImageStore{getFn: func(name string) (images.Image, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.present[name] {
			return images.Image{Name: name}, nil
		}
		return images.Image{}, errdefs.ErrNotFound
	}}
}

func (f *fakeContainerdClient) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeContainerdClient) addImage(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.present[name] = true
}

func (f *fakeContainerdClient) subscriptionCtx() context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subCtx
}

func (f *fakeContainerdClient) subscriptions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subs
}

// waitForSubscription blocks until the monitor has subscribed to containerd
// events, so a test can change runtime state at a deterministic point.
func (f *fakeContainerdClient) waitForSubscription(t *testing.T) context.Context {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ctx := f.subscriptionCtx(); ctx != nil {
			return ctx
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("monitor did not subscribe to containerd events")
	return nil
}

type fakeContentStore struct {
	content.Store
	listFn func() []content.Status
}

func (f fakeContentStore) ListStatuses(ctx context.Context, filters ...string) ([]content.Status, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.listFn(), nil
}

type fakeImageStore struct {
	images.Store
	getFn func(name string) (images.Image, error)
}

func (f fakeImageStore) Get(ctx context.Context, name string) (images.Image, error) {
	if err := ctx.Err(); err != nil {
		return images.Image{}, err
	}
	return f.getFn(name)
}

func TestContainerdPullerWindowNotExtendedByUnrelatedDownloads(t *testing.T) {
	fake := newFakeContainerdClient()
	// containerd lists ingests for the whole namespace without recording which
	// image each one belongs to. Continuous download activity from another image
	// must therefore not keep this monitor alive.
	fake.listFn = func() []content.Status {
		now := time.Now()
		return []content.Status{{Ref: "layer-sha256:unrelated", Offset: 2048, Total: 8192, StartedAt: now, UpdatedAt: now}}
	}
	p := &containerdPuller{client: fake, log: testr.New(t), monitorWindow: 1200 * time.Millisecond}

	var reportedActivity bool
	err := p.Pull(context.Background(), "example.com/app:v1", func(pr Progress) {
		if pr.Status == "pulling" && pr.Downloaded > 0 {
			reportedActivity = true
		}
	})
	if !errors.Is(err, ErrPullMonitorIdle) {
		t.Fatalf("Pull() err = %v, want it to wrap ErrPullMonitorIdle", err)
	}
	if !reportedActivity {
		t.Error("expected observed node-level download activity to be reported")
	}
	if ctx := fake.subscriptionCtx(); ctx == nil || ctx.Err() == nil {
		t.Error("subscription context must be cancelled once monitoring stops")
	}
}

func TestContainerdPullerCompletesAndReleasesSubscription(t *testing.T) {
	fake := newFakeContainerdClient()
	p := &containerdPuller{client: fake, log: testr.New(t), monitorWindow: time.Minute}

	const image = "example.com/app:v1"
	progresses := make(chan Progress, 16)
	done := make(chan error, 1)
	go func() {
		done <- p.Pull(context.Background(), image, func(pr Progress) {
			select {
			case progresses <- pr:
			default:
			}
		})
	}()

	subCtx := fake.waitForSubscription(t)
	fake.addImage(image)
	fake.events <- &events.Envelope{Topic: "/images/create"}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Pull() err = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Pull did not return after the image appeared")
	}

	if subCtx.Err() == nil {
		t.Error("subscription context must be cancelled once monitoring stops")
	}
	if got := fake.subscriptions(); got != 1 {
		t.Errorf("subscriptions = %d, want 1", got)
	}

	var sawCompleted bool
	close(progresses)
	for pr := range progresses {
		if pr.Status == "completed" {
			sawCompleted = true
		}
	}
	if !sawCompleted {
		t.Error("expected a completed progress report")
	}
}

func TestContainerdPullerExistingImageSkipsSubscription(t *testing.T) {
	fake := newFakeContainerdClient()
	const image = "example.com/app:v1"
	fake.addImage(image)
	p := &containerdPuller{client: fake, log: testr.New(t), monitorWindow: time.Minute}

	if err := p.Pull(context.Background(), image, nil); err != nil {
		t.Fatalf("Pull() err = %v, want nil", err)
	}
	if got := fake.subscriptions(); got != 0 {
		t.Errorf("subscriptions = %d, want 0 for an image that is already present", got)
	}
}
