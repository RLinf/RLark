// Package imagepull implements node-level image pull progress monitoring for the node-agent.
//
// The Puller watches management Tasks and monitors the progress of image pulls
// initiated by other components (e.g., kubelet, ctr, the CRI plugin). It does
// NOT actively pull images itself. Instead, it interacts with the container
// runtime (containerd or docker) to observe pull progress:
//
//   - Kubernetes -> containerd (via the containerd Go client over containerd.sock)
//   - Docker     -> docker     (via the `docker` CLI for existence checks)
//   - Raw        -> none       (skipped, no container runtime)
//
// For containerd, the Puller subscribes to containerd events and polls the
// content store to report download progress. Progress reporting is best-effort:
// it never writes back to the Task status and only updates Node status via the
// ProgressPatcher.
//
// Monitoring is deliberately bounded: each monitored image gets its own child
// context and a fixed observation window, both released when monitoring stops.
// containerd lists content-store ingests per namespace without recording which
// image an ingest belongs to, so download activity observed while monitoring
// cannot be attributed to the monitored image and never extends its window.
package imagepull

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/containerd/containerd"
	"github.com/containerd/containerd/content"
	"github.com/containerd/containerd/errdefs"
	"github.com/containerd/containerd/events"
	"github.com/containerd/containerd/images"
	"github.com/distribution/reference"
	"github.com/go-logr/logr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// ContainerRuntime identifies the container runtime available on a node.
type ContainerRuntime string

const (
	RuntimeContainerd ContainerRuntime = "containerd"
	RuntimeDocker     ContainerRuntime = "docker"
	RuntimeNone       ContainerRuntime = "none"
)

const (
	// contentStorePollInterval is how often the containerd content store is
	// polled for active download progress.
	contentStorePollInterval = 1 * time.Second
	// imageExistCheckInterval is how often the docker puller polls for image
	// existence (docker has no content store API to monitor).
	imageExistCheckInterval = 2 * time.Second
	// defaultPullMonitorWindow bounds how long a single monitor keeps observing
	// an image. Monitoring only observes a pull owned by another component
	// (kubelet), which may never happen on this node: the Pod can be scheduled
	// elsewhere, stay unschedulable, or be deleted. An unbounded monitor would
	// pin a worker, hold a containerd event subscription open, and keep a stale
	// "pulling" entry in the Node status forever.
	//
	// The window is absolute rather than renewed by observed activity, because
	// containerd's content store lists ingests for the whole namespace without
	// recording which image each ingest belongs to. Renewing the window with
	// that activity would let unrelated downloads on a busy node keep a monitor
	// alive forever for an image nobody pulls on this node.
	defaultPullMonitorWindow = 30 * time.Minute
)

// ErrPullMonitorIdle reports that monitoring stopped because the image was not
// confirmed present within the monitor window. It is an expected outcome, not a
// pull failure: the image is simply not being pulled on this node right now.
// The Puller re-arms monitoring a bounded number of times so a pull that starts
// later is still observed.
var ErrPullMonitorIdle = errors.New("image pull monitor idle")

// RuntimeFor maps an AgentType to the container runtime used for image pulling.
func RuntimeFor(agentType rlarkv1alpha1.AgentType) ContainerRuntime {
	switch agentType {
	case rlarkv1alpha1.AgentTypeKubernetes:
		return RuntimeContainerd
	case rlarkv1alpha1.AgentTypeDocker:
		return RuntimeDocker
	default:
		return RuntimeNone
	}
}

// Progress represents the current progress of an image pull operation.
type Progress struct {
	Image      string
	Downloaded int64
	Total      int64
	Speed      float64
	Status     string
	Message    string
}

// ProgressReporter is a callback function invoked during image pulling
// to report progress updates.
type ProgressReporter func(Progress)

// ImagePuller monitors image pull progress and reports whether an image is
// already present in the local container runtime. It does NOT initiate pulls;
// it only observes pulls initiated by other components.
type ImagePuller interface {
	// Pull waits for the given image to be pulled by another component (e.g.,
	// kubelet) and reports progress via the optional reporter. It returns nil
	// when the image is fully present locally.
	Pull(ctx context.Context, image string, reporter ProgressReporter) error
	// ImageExists reports whether the image is already present locally.
	// It is best-effort: a false negative triggers a harmless wait, while a
	// false positive returns immediately.
	ImageExists(ctx context.Context, image string) (bool, error)
}

// NewImagePuller constructs the ImagePuller for the given runtime.
// It returns nil for RuntimeNone; callers must handle the nil (skip) case.
func NewImagePuller(rt ContainerRuntime, socket, namespace string, log logr.Logger) ImagePuller {
	switch rt {
	case RuntimeContainerd:
		client, err := containerd.New(socket, containerd.WithDefaultNamespace(namespace))
		if err != nil {
			log.Error(err, "failed to create containerd client, image monitoring disabled", "socket", socket)
			return nil
		}
		return &containerdPuller{
			client:        client,
			socket:        socket,
			namespace:     namespace,
			log:           log,
			monitorWindow: defaultPullMonitorWindow,
		}
	case RuntimeDocker:
		return &dockerPuller{log: log, monitorWindow: defaultPullMonitorWindow}
	default:
		return nil
	}
}

// --- containerd ---

// containerdClient is the subset of the containerd client used for monitoring.
// Declaring it here keeps the monitor loop, its context handling, and its
// activity attribution testable without a live containerd socket.
type containerdClient interface {
	Subscribe(ctx context.Context, filters ...string) (<-chan *events.Envelope, <-chan error)
	ContentStore() content.Store
	ImageService() images.Store
	Close() error
}

// containerdPuller monitors containerd's content store to track image pull
// progress. It does NOT initiate image pulls; it only watches for pulls
// initiated by other components (e.g., kubelet, ctr, the CRI plugin).
//
// The Puller subscribes to containerd's event bus for /images/create/ events
// and polls ContentStore().ListStatuses() to report download progress. Each
// monitored image gets its own child context so the subscription and its
// goroutine are released when monitoring stops.
type containerdPuller struct {
	client    containerdClient
	socket    string
	namespace string
	log       logr.Logger
	// monitorWindow bounds how long one monitor observes the image. Zero falls
	// back to defaultPullMonitorWindow.
	monitorWindow time.Duration
}

// Close releases the process-owned runtime connection after monitoring stops.
func (p *containerdPuller) Close() error { return p.client.Close() }

func (p *containerdPuller) Pull(ctx context.Context, image string, reporter ProgressReporter) error {
	// Fast path: image already exists locally.
	exists, err := p.imageExists(ctx, image)
	if err != nil {
		return fmt.Errorf("check image existence for %s: %w", image, err)
	}
	if exists {
		if reporter != nil {
			reporter(Progress{Image: image, Status: "completed", Message: "image already present"})
		}
		return nil
	}

	// No progress is reported yet. Arming a monitor only means this node started
	// observing; it is not evidence that anything pulls the image here. Reporting
	// a "pulling" entry at this point surfaces a pull hint for every task start,
	// including starts that reuse an image which is already present but was not
	// confirmed by the existence check.
	//
	// Every monitor runs on its own child context so that returning — on
	// success, on an elapsed window, or on error — cancels the containerd event
	// subscription below. Reusing the caller's long-lived context would leak one
	// subscription, its gRPC stream, and its goroutine per monitored image.
	monitorCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	window := newPullMonitorWindow(p.monitorWindow)
	p.log.V(1).Info("monitoring image pull progress", "image", image, "socket", p.socket, "namespace", p.namespace, "monitorWindow", window.timeout)

	// Subscribe to containerd events for image creation. This lets us detect
	// when the pull completes (image is created in the image store) without
	// excessive polling. The filter uses containerd's selector syntax
	// (topic=="<value>") rather than a bare topic string, since '/' is a
	// quote rune in the filter grammar and "/images/create/" fails to parse.
	eventCh, errCh := p.client.Subscribe(monitorCtx, `topic=="/images/create"`)

	ticker := time.NewTicker(contentStorePollInterval)
	defer ticker.Stop()

	var (
		lastDownloaded int64 = -1
		lastTotal      int64 = -1
		lastBlobCount        = -1
		lastMsg        string
		startTime      time.Time
	)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-eventCh:
			// An image event was received; check if our target image is now available.
			if exists, _ := p.imageExists(monitorCtx, image); exists {
				if reporter != nil {
					reporter(Progress{
						Image:   image,
						Status:  "completed",
						Message: "image pulled successfully",
					})
				}
				return nil
			}

		case err := <-errCh:
			if err != nil {
				p.log.V(1).Info("containerd event subscription error", "error", err)
			}

		case <-ticker.C:
			// Check if image now exists (covers the case where we missed the event).
			if exists, _ := p.imageExists(monitorCtx, image); exists {
				if reporter != nil {
					reporter(Progress{
						Image:   image,
						Status:  "completed",
						Message: "image pulled successfully",
					})
				}
				return nil
			}

			// Give up once the window elapses: the image was not confirmed
			// present on this node, and node-level download activity cannot
			// prove otherwise.
			if window.expired() {
				return window.err()
			}

			if reporter == nil {
				continue
			}

			// Poll the content store for active downloads.
			statuses, err := p.client.ContentStore().ListStatuses(monitorCtx)
			if err != nil {
				p.log.V(1).Info("failed to list content statuses", "error", err)
				continue
			}
			statuses = ingestsStartedSince(statuses, window.start)

			if len(statuses) > 0 {
				if startTime.IsZero() {
					startTime = time.Now()
				}

				var downloaded, total int64
				for _, s := range statuses {
					downloaded += s.Offset
					total += s.Total
				}

				// Only report when something changed to avoid flooding.
				var msg string
				if total > 0 {
					msg = fmt.Sprintf("downloading: %s / %s (%d blobs)", formatBytes(downloaded), formatBytes(total), len(statuses))
				} else {
					msg = fmt.Sprintf("downloading: %s (%d blobs)", formatBytes(downloaded), len(statuses))
				}

				if downloaded == lastDownloaded && total == lastTotal &&
					len(statuses) == lastBlobCount && msg == lastMsg {
					continue
				}

				lastDownloaded = downloaded
				lastTotal = total
				lastBlobCount = len(statuses)
				lastMsg = msg

				var speed float64
				elapsed := time.Since(startTime).Seconds()
				if elapsed > 0 && downloaded > 0 {
					speed = float64(downloaded) / elapsed
				}

				reporter(Progress{
					Image:      image,
					Downloaded: downloaded,
					Total:      total,
					Speed:      speed,
					Status:     "pulling",
					Message:    msg,
				})
			} else if lastDownloaded > 0 {
				// Downloads finished but image not yet created — extraction in progress.
				msg := "extracting layers"
				if msg != lastMsg {
					lastMsg = msg
					reporter(Progress{
						Image:   image,
						Status:  "pulling",
						Message: msg,
					})
				}
			}
			// Otherwise no download activity has been observed yet, so nothing is
			// reported: an armed monitor alone does not prove the image is being
			// pulled on this node.
		}
	}
}

// ingestsStartedSince drops content-store ingests that were already running
// when monitoring started.
//
// containerd lists ingests for the whole namespace and does not record which
// image an ingest belongs to, so this start-time comparison is the only
// attribution available: an ingest that predates the monitor provably belongs
// to an earlier pull and must not be reported as this image's progress. Ingests
// that start later may still belong to another image pulled concurrently on the
// same node, so the remaining figures describe node-level download activity and
// never extend the monitor window.
func ingestsStartedSince(statuses []content.Status, since time.Time) []content.Status {
	kept := make([]content.Status, 0, len(statuses))
	for _, s := range statuses {
		if s.StartedAt.Before(since) {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

// effectivePullMonitorWindow resolves a configured monitor window, falling back
// to the default when unset.
func effectivePullMonitorWindow(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultPullMonitorWindow
	}
	return d
}

// pullMonitorWindow bounds how long a single monitor observes one image. The
// window is absolute: it is never extended by observed download activity,
// because that activity cannot be attributed to the monitored image.
type pullMonitorWindow struct {
	timeout time.Duration
	start   time.Time
}

func newPullMonitorWindow(timeout time.Duration) *pullMonitorWindow {
	return &pullMonitorWindow{timeout: effectivePullMonitorWindow(timeout), start: time.Now()}
}

// expired reports whether the monitor window has elapsed.
func (w *pullMonitorWindow) expired() bool { return time.Since(w.start) >= w.timeout }

// err describes why monitoring stopped. It wraps ErrPullMonitorIdle so callers
// can tell an abandoned monitor from a real pull failure.
func (w *pullMonitorWindow) err() error {
	return fmt.Errorf("%w: image not confirmed present within %s", ErrPullMonitorIdle, w.timeout)
}

func (p *containerdPuller) ImageExists(ctx context.Context, image string) (bool, error) {
	return p.imageExists(ctx, image)
}

// imageExists checks whether the image is present in the containerd image store.
func (p *containerdPuller) imageExists(ctx context.Context, image string) (bool, error) {
	for _, ref := range candidateImageRefs(image) {
		exists, err := p.imageExistsByRef(ctx, ref)
		if err != nil || exists {
			return exists, err
		}
	}
	return false, nil
}

func (p *containerdPuller) imageExistsByRef(ctx context.Context, ref string) (bool, error) {
	_, err := p.client.ImageService().Get(ctx, ref)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// candidateImageRefs returns the references to probe for image existence, in
// order: the value written in the Task spec first, then the Docker-normalized
// form that containerd's CRI plugin stores. CRI normalizes the reference
// before pulling (for example "pytorch/pytorch:2.3.0" becomes
// "docker.io/pytorch/pytorch:2.3.0"), so probing only the raw value would
// never observe image creation for names without a registry host or tag and
// would leave the pull monitor running forever.
func candidateImageRefs(image string) []string {
	refs := []string{image}
	normalized, err := reference.ParseDockerRef(image)
	if err != nil {
		return refs
	}
	if ref := normalized.String(); ref != image {
		refs = append(refs, ref)
	}
	return refs
}

// --- docker ---

// dockerPuller monitors docker image availability. Unlike containerd, docker
// does not expose a content store API for progress monitoring, so the Pull
// method simply waits for the image to appear (pulled by another component)
// and reports status transitions only.
type dockerPuller struct {
	log logr.Logger
	// monitorWindow bounds how long one monitor waits for the image to appear.
	// Zero falls back to defaultPullMonitorWindow.
	monitorWindow time.Duration
}

func (p *dockerPuller) Pull(ctx context.Context, image string, reporter ProgressReporter) error {
	exists, err := p.imageExists(ctx, image)
	if err != nil {
		return fmt.Errorf("check image existence for %s: %w", image, err)
	}
	if exists {
		if reporter != nil {
			reporter(Progress{Image: image, Status: "completed", Message: "image already present"})
		}
		return nil
	}

	window := newPullMonitorWindow(p.monitorWindow)
	p.log.V(1).Info("monitoring image availability", "image", image, "monitorWindow", window.timeout)

	ticker := time.NewTicker(imageExistCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			exists, err := p.imageExists(ctx, image)
			if err != nil {
				p.log.V(1).Info("failed to check image existence", "image", image, "error", err)
				continue
			}
			if exists {
				if reporter != nil {
					reporter(Progress{Image: image, Status: "completed", Message: "image pulled successfully"})
				}
				return nil
			}
			// docker exposes no download progress, so an image that has not
			// appeared yet yields nothing to report. Publishing a waiting entry
			// here would show a pull hint for every task start regardless of
			// whether docker is pulling anything.
			if window.expired() {
				return window.err()
			}
		}
	}
}

func (p *dockerPuller) ImageExists(ctx context.Context, image string) (bool, error) {
	return p.imageExists(ctx, image)
}

func (p *dockerPuller) imageExists(ctx context.Context, image string) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", image)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}

// formatBytes formats a byte count into a human-readable string.
func formatBytes(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1fGB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1fMB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.1fKB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%dB", bytes)
	}
}
