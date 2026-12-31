package deviceplugin

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/embodied-runtime/pkg/netmac"
)

const testResource = "rlinf.io/device"

// podWithResource builds a Pod whose sole app container requests one unit of
// the given extended resource.
func podWithResource(resourceName string) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "app",
					Image: "app:v1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceName(resourceName): resource.MustParse("1"),
						},
					},
				},
			},
		},
	}
}

func rawJSON(t *testing.T, obj interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// ---------------------------------------------------------------------------
// Pod inspection helpers
// ---------------------------------------------------------------------------

func TestPodRequestsResource(t *testing.T) {
	pod := podWithResource(testResource)
	if !podRequestsResource(pod, testResource) {
		t.Error("app container requests the resource, want true")
	}
	if podRequestsResource(pod, "rlinf.io/device-wrong") {
		t.Error("matched a different resource, want false")
	}

	// Resource declared on an init container also counts.
	pod2 := podWithResource(testResource)
	pod2.Spec.Containers = []corev1.Container{{Name: "app", Image: "app:v1"}}
	pod2.Spec.InitContainers = []corev1.Container{{
		Name: "setup",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceName(testResource): resource.MustParse("1")},
		},
	}}
	if !podRequestsResource(pod2, testResource) {
		t.Error("init container requests the resource, want true")
	}

	// No requests at all.
	empty := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}}}
	if podRequestsResource(empty, testResource) {
		t.Error("empty requests matched, want false")
	}
}

func TestHasInitContainer(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		InitContainers: []corev1.Container{{Name: "other"}},
	}}
	if hasInitContainer(pod, devinitContainerName) {
		t.Error("found devinit container where there is none")
	}
	pod.Spec.InitContainers = append(pod.Spec.InitContainers, corev1.Container{Name: devinitContainerName})
	if !hasInitContainer(pod, devinitContainerName) {
		t.Error("did not find devinit container")
	}
}

// ---------------------------------------------------------------------------
// Container / patch construction
// ---------------------------------------------------------------------------

func TestBuildDevinitContainer(t *testing.T) {
	c := buildDevinitContainer(testResource, "rlinf/device-plugin:v1")
	if c.Name != devinitContainerName {
		t.Errorf("Name = %q, want %q", c.Name, devinitContainerName)
	}
	if c.Image != "rlinf/device-plugin:v1" {
		t.Errorf("Image = %q", c.Image)
	}
	if len(c.Command) != 2 || c.Command[0] != BinDir+"/devinit" || c.Command[1] != "setup" {
		t.Errorf("Command = %v, want [%s setup]", c.Command, BinDir+"/devinit")
	}
	got := c.Resources.Requests[corev1.ResourceName(testResource)]
	if got.Value() != 1 {
		t.Errorf("resource request = %d, want 1", got.Value())
	}
	// The extended resource must be mirrored in limits: Kubernetes requires
	// extended-resource limits to equal their requests, and clusters with a
	// LimitRanger / ResourceQuota reject containers without limits, which
	// would block the injected pod from being created.
	lim, ok := c.Resources.Limits[corev1.ResourceName(testResource)]
	if !ok || lim.Value() != 1 {
		t.Errorf("resource limit = %v ok=%v, want 1", lim, ok)
	}
	if len(c.Env) != 0 {
		t.Errorf("Env should be empty (Allocate injects socket env), got %d", len(c.Env))
	}
	if len(c.VolumeMounts) != 0 {
		t.Errorf("VolumeMounts should be empty (Allocate handles mounts), got %d", len(c.VolumeMounts))
	}
}

func TestBuildDevinitPatch_CreatesArray(t *testing.T) {
	pod := podWithResource(testResource) // no init containers
	patch, err := buildDevinitPatch(pod, testResource, "img:v1")
	if err != nil {
		t.Fatalf("buildDevinitPatch: %v", err)
	}
	var ops []patchOp
	if err := json.Unmarshal(patch, &ops); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	if len(ops) != 1 {
		t.Fatalf("got %d ops, want 1", len(ops))
	}
	if ops[0].Op != "add" || ops[0].Path != "/spec/initContainers" {
		t.Errorf("op = %s %s, want add /spec/initContainers", ops[0].Op, ops[0].Path)
	}
	// The value is an array of one container when the array is created.
	var arr []corev1.Container
	if err := jsonMarshalRoundtrip(t, ops[0].Value, &arr); err != nil {
		t.Fatalf("decode container array: %v", err)
	}
	if len(arr) != 1 || arr[0].Name != devinitContainerName {
		t.Errorf("container array = %+v", arr)
	}
}

func TestBuildDevinitPatch_Appends(t *testing.T) {
	pod := podWithResource(testResource)
	pod.Spec.InitContainers = []corev1.Container{{Name: "preexisting"}}
	patch, err := buildDevinitPatch(pod, testResource, "img:v1")
	if err != nil {
		t.Fatalf("buildDevinitPatch: %v", err)
	}
	var ops []patchOp
	if err := json.Unmarshal(patch, &ops); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	if len(ops) != 1 {
		t.Fatalf("got %d ops, want 1", len(ops))
	}
	if ops[0].Op != "add" || ops[0].Path != "/spec/initContainers/-" {
		t.Errorf("op = %s %s, want add /spec/initContainers/-", ops[0].Op, ops[0].Path)
	}
	// The value is a single container when appending.
	var c corev1.Container
	if err := jsonMarshalRoundtrip(t, ops[0].Value, &c); err != nil {
		t.Fatalf("decode container: %v", err)
	}
	if c.Name != devinitContainerName {
		t.Errorf("container name = %q, want %q", c.Name, devinitContainerName)
	}
}

// jsonMarshalRoundtrip re-marshals then unmarshals a patch value (which comes
// back from json.Unmarshal as map[string]interface{}) into a typed target so
// the test can assert on typed fields.
func jsonMarshalRoundtrip(t *testing.T, value interface{}, target interface{}) error {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, target)
}

// ---------------------------------------------------------------------------
// Handler end-to-end
// ---------------------------------------------------------------------------

func TestHandlerMutate_Injects(t *testing.T) {
	h := newDevinitHandler(testResource, "img:v1")
	pod := podWithResource(testResource)
	req := &admissionv1.AdmissionRequest{
		UID:       types.UID("abc"),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: rawJSON(t, pod)},
	}
	resp := h.Mutate(context.Background(), req)
	if !resp.Allowed {
		t.Fatal("Allowed = false, want true")
	}
	if resp.UID != types.UID("abc") {
		t.Errorf("UID = %q, want abc", resp.UID)
	}
	if resp.PatchType == nil || *resp.PatchType != admissionv1.PatchTypeJSONPatch {
		t.Fatalf("PatchType = %v, want %s", resp.PatchType, admissionv1.PatchTypeJSONPatch)
	}
	if len(resp.Patch) == 0 {
		t.Fatal("Patch is empty")
	}
}

func TestHandlerMutate_NoResource(t *testing.T) {
	h := newDevinitHandler(testResource, "img:v1")
	// Pod that does NOT request the resource.
	pod := &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "task"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:v1"}}},
	}
	req := &admissionv1.AdmissionRequest{
		UID:       types.UID("abc"),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: rawJSON(t, pod)},
	}
	resp := h.Mutate(context.Background(), req)
	if !resp.Allowed {
		t.Fatal("Allowed = false, want true")
	}
	if len(resp.Patch) != 0 {
		t.Errorf("Patch should be empty, got %s", resp.Patch)
	}
	if resp.PatchType != nil {
		t.Error("PatchType should be nil when no patch")
	}
}

func TestHandlerMutate_Idempotent(t *testing.T) {
	h := newDevinitHandler(testResource, "img:v1")
	pod := podWithResource(testResource)
	// Pre-add the devinit container so the handler should skip.
	pod.Spec.InitContainers = []corev1.Container{{Name: devinitContainerName}}
	req := &admissionv1.AdmissionRequest{
		UID:       types.UID("abc"),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: rawJSON(t, pod)},
	}
	resp := h.Mutate(context.Background(), req)
	if !resp.Allowed {
		t.Fatal("Allowed = false, want true")
	}
	if len(resp.Patch) != 0 {
		t.Errorf("Patch should be empty (idempotent), got %s", resp.Patch)
	}
}

func TestHandlerMutate_NonPodKind(t *testing.T) {
	h := newDevinitHandler(testResource, "img:v1")
	req := &admissionv1.AdmissionRequest{
		UID:       types.UID("abc"),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"},
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: []byte(`{}`)},
	}
	resp := h.Mutate(context.Background(), req)
	if !resp.Allowed {
		t.Fatal("non-Pod should be allowed without injection")
	}
	if len(resp.Patch) != 0 {
		t.Error("non-Pod should not get a patch")
	}
}

func TestHandlerMutate_BadObject(t *testing.T) {
	h := newDevinitHandler(testResource, "img:v1")
	req := &admissionv1.AdmissionRequest{
		UID:       types.UID("abc"),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: []byte("not json")},
	}
	resp := h.Mutate(context.Background(), req)
	if resp.Allowed {
		t.Fatal("Allowed = true, want false (bad object)")
	}
	if resp.Result == nil {
		t.Fatal("Result (status) should be set on denial")
	}
}

// ---------------------------------------------------------------------------
// newWebhookServer construction
// ---------------------------------------------------------------------------

// pluginForWebhookTest assembles a Plugin with the given webhook config and a
// fake clientset pre-loaded with an empty-caBundle MutatingWebhookConfiguration.
func pluginForWebhookTest(t *testing.T, wh WebhookConfig, withClientset bool) *Plugin {
	t.Helper()
	var cs kubernetes.Interface
	if withClientset {
		cs = fake.NewSimpleClientset(&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: wh.MutatingWebhookConfigName},
			Webhooks:   []admissionregistrationv1.MutatingWebhook{{Name: "mutate.example.com"}},
		})
	}
	return &Plugin{
		cfg: PluginConfig{
			HostMacvlans: []netmac.MACVLANConfig{{Name: "macvlan0", HostNIC: "eno1", IP: "172.16.0.100/24"}},
		},
		clientset:  cs,
		webhookCfg: wh,
	}
}

func TestNewWebhookServer_Disabled(t *testing.T) {
	p := pluginForWebhookTest(t, WebhookConfig{}, false)
	s, err := newWebhookServer(context.Background(), p)
	if err != nil {
		t.Fatalf("expected nil error when disabled, got %v", err)
	}
	if s != nil {
		t.Fatal("expected nil server when disabled")
	}
}

func TestNewWebhookServer_NoMacvlan(t *testing.T) {
	original := devinitBinaryExists
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = original })

	wh := WebhookConfig{Enabled: true, MutatingWebhookConfigName: "wh", ServiceName: "svc", Namespace: "ns", DevinitImage: "img:v1", CASecretName: "ca", CASecretNamespace: "ns"}
	p := pluginForWebhookTest(t, wh, true)
	p.cfg.HostMacvlans = nil
	s, err := newWebhookServer(context.Background(), p)
	if err != nil || s == nil {
		t.Fatalf("enabled webhook must serve without local macvlans: server=%v, err=%v", s, err)
	}
	server := NewServer(p, "")
	if server.deviceSrv != nil || !server.plugin.webhookCfg.Enabled {
		t.Fatal("node without local macvlans must enable admission but not device setup")
	}
}

func TestNewWebhookServer_MixedNodeNetworks(t *testing.T) {
	original := devinitBinaryExists
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = original })

	wh := WebhookConfig{
		Enabled: true, MutatingWebhookConfigName: "wh", ServiceName: "svc", Namespace: "ns",
		DevinitImage: "img:v1", CASecretName: "webhook-ca", CASecretNamespace: "ns",
	}
	network := pluginForWebhookTest(t, wh, true)
	network.cfg.Model = "camera"
	withoutNetwork := &Plugin{cfg: PluginConfig{Model: "camera"}, clientset: network.clientset, webhookCfg: wh}
	pod := podWithResource(network.cfg.EffectiveResourceName())
	var firstPatch []byte
	for _, p := range []*Plugin{network, withoutNetwork} {
		// Reserve a loopback address without changing the production server API.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p.webhookCfg.Addr = listener.Addr().String()
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := newWebhookServer(context.Background(), p)
		if err != nil || s == nil {
			t.Fatalf("local macvlans=%v: server=%v, err=%v", p.cfg.HostMacvlans, s, err)
		}
		if err := s.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Stop)
		secret, err := network.clientset.CoreV1().Secrets("ns").Get(context.Background(), wh.CASecretName, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(secret.Data["tls.crt"]) {
			t.Fatal("missing CA certificate")
		}
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "svc.ns.svc", MinVersion: tls.VersionTLS12}}
		t.Cleanup(transport.CloseIdleConnections)
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		admit := func(pod *corev1.Pod) *admissionv1.AdmissionResponse {
			t.Helper()
			review := &admissionv1.AdmissionReview{
				TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
				Request:  &admissionv1.AdmissionRequest{UID: "mixed-node", Kind: metav1.GroupVersionKind{Version: "v1", Kind: "Pod"}, Operation: admissionv1.Create, Object: runtime.RawExtension{Raw: rawJSON(t, pod)}},
			}
			resp, err := client.Post("https://"+p.webhookCfg.Addr+p.webhookCfg.EffectivePath(), "application/json", bytes.NewReader(rawJSON(t, review)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("admission status=%s", resp.Status)
			}
			var result admissionv1.AdmissionReview
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if result.Response == nil || !result.Response.Allowed || result.Response.UID != review.Request.UID {
				t.Fatalf("unexpected admission response: %+v", result.Response)
			}
			return result.Response
		}
		response := admit(pod)
		if response.PatchType == nil || *response.PatchType != admissionv1.PatchTypeJSONPatch || len(response.Patch) == 0 {
			t.Fatal("every same-model endpoint must inject devinit")
		}
		if firstPatch == nil {
			firstPatch = response.Patch
		} else if !bytes.Equal(response.Patch, firstPatch) {
			t.Fatalf("admission depends on endpoint's local network: %s != %s", response.Patch, firstPatch)
		}
		var ops []struct {
			Path  string             `json:"path"`
			Value []corev1.Container `json:"value"`
		}
		if err := json.Unmarshal(response.Patch, &ops); err != nil {
			t.Fatal(err)
		}
		if len(ops) != 1 || ops[0].Path != "/spec/initContainers" || len(ops[0].Value) != 1 || ops[0].Value[0].Name != devinitContainerName {
			t.Fatalf("unexpected patch: %s", response.Patch)
		}
		container := ops[0].Value[0]
		request := container.Resources.Requests[corev1.ResourceName(network.cfg.EffectiveResourceName())]
		limit := container.Resources.Limits[corev1.ResourceName(network.cfg.EffectiveResourceName())]
		if container.Image != wh.DevinitImage || request.Cmp(resource.MustParse("1")) != 0 || limit.Cmp(request) != 0 {
			t.Fatalf("devinit image or device request changed: %+v", container)
		}
		injected := pod.DeepCopy()
		injected.Spec.InitContainers = ops[0].Value
		if len(admit(injected).Patch) != 0 {
			t.Fatal("devinit must not be injected twice")
		}
		if len(admit(podWithResource("rlinf.io/device-franka")).Patch) != 0 {
			t.Fatal("unrelated resource must remain untouched")
		}
	}
}

func TestNewWebhookServer_NoClientset(t *testing.T) {
	wh := WebhookConfig{Enabled: true, MutatingWebhookConfigName: "wh", ServiceName: "svc", Namespace: "ns", DevinitImage: "img:v1"}
	p := pluginForWebhookTest(t, wh, false) // clientset nil
	if _, err := newWebhookServer(context.Background(), p); err == nil {
		t.Fatal("expected error when no clientset, got nil")
	}
}

func TestNewWebhookServer_NoConfigName(t *testing.T) {
	wh := WebhookConfig{Enabled: true, ServiceName: "svc", Namespace: "ns", DevinitImage: "img:v1"}
	p := pluginForWebhookTest(t, wh, true)
	if _, err := newWebhookServer(context.Background(), p); err == nil {
		t.Fatal("expected error when MutatingWebhookConfigName empty, got nil")
	}
}

func TestNewWebhookServer_NoImage(t *testing.T) {
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = func() bool { _, err := os.Stat(devinitBinaryPath); return err == nil } })

	wh := WebhookConfig{Enabled: true, MutatingWebhookConfigName: "wh", ServiceName: "svc", Namespace: "ns"}
	p := pluginForWebhookTest(t, wh, true) // no DevinitImage, no discovered initImage
	s, err := newWebhookServer(context.Background(), p)
	if err != nil {
		t.Fatalf("expected no error when no devinit image (falls back to busybox), got %v", err)
	}
	if s == nil {
		t.Fatal("expected non-nil server when no devinit image (falls back to busybox)")
	}
}

func TestNewWebhookServer_OK(t *testing.T) {
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = func() bool { _, err := os.Stat(devinitBinaryPath); return err == nil } })

	wh := WebhookConfig{
		Enabled:                   true,
		MutatingWebhookConfigName: "wh.example.com",
		ServiceName:               "device-plugin",
		Namespace:                 "rlark",
		DevinitImage:              "rlinf/device-plugin:v1",
	}
	p := pluginForWebhookTest(t, wh, true)
	s, err := newWebhookServer(context.Background(), p)
	if err != nil {
		t.Fatalf("newWebhookServer: %v", err)
	}
	if s == nil {
		t.Fatal("expected non-nil server")
	}
}

// TestNewWebhookServer_AutoDiscoversImage confirms that when DevinitImage is
// empty, the discovered device-plugin image is used as the devinit image.
func TestNewWebhookServer_AutoDiscoversImage(t *testing.T) {
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = func() bool { _, err := os.Stat(devinitBinaryPath); return err == nil } })

	wh := WebhookConfig{
		Enabled:                   true,
		MutatingWebhookConfigName: "wh.example.com",
		ServiceName:               "device-plugin",
		Namespace:                 "rlark",
	}
	p := pluginForWebhookTest(t, wh, true)
	p.disc.initImage = "auto/discovered:v1"
	s, err := newWebhookServer(context.Background(), p)
	if err != nil {
		t.Fatalf("newWebhookServer: %v", err)
	}
	if s == nil {
		t.Fatal("expected non-nil server with auto-discovered image")
	}
}

// ---------------------------------------------------------------------------
// WebhookConfig helpers
// ---------------------------------------------------------------------------

func TestWebhookConfigDefaults(t *testing.T) {
	w := WebhookConfig{}
	if w.EffectiveAddr() != ":9443" {
		t.Errorf("EffectiveAddr = %q, want :9443", w.EffectiveAddr())
	}
	if w.EffectivePath() != "/mutate" {
		t.Errorf("EffectivePath = %q, want /mutate", w.EffectivePath())
	}
	if got := w.dnsNames(); len(got) != 1 || got[0] != "localhost" {
		t.Errorf("dnsNames = %v, want [localhost]", got)
	}

	w.ServiceName = "svc"
	w.Namespace = "rlark"
	names := w.dnsNames()
	want := []string{"svc", "svc.rlark", "svc.rlark.svc", "svc.rlark.svc.cluster.local"}
	if len(names) != len(want) {
		t.Fatalf("dnsNames = %v, want %v", names, want)
	}
	for i, n := range names {
		if n != want[i] {
			t.Errorf("dnsNames[%d] = %q, want %q", i, n, want[i])
		}
	}
}

func TestNewWebhookServer_CASecretOwner(t *testing.T) {
	original := devinitBinaryExists
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = original })

	for _, kind := range []string{"DaemonSet", "ReplicaSet", ""} {
		t.Run("owner="+kind, func(t *testing.T) {
			wh := WebhookConfig{
				Enabled: true, MutatingWebhookConfigName: "wh.example.com",
				ServiceName: "device-plugin", Namespace: "rlark",
				CASecretName: "webhook-ca", CASecretNamespace: "rlark",
			}
			p := pluginForWebhookTest(t, wh, true)
			p.disc.ownerRefs = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: "plugin-pod", UID: "pod-uid"}}
			if kind != "" {
				controller, blockOwnerDeletion := true, true
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1", Kind: kind, Name: "device-plugin", UID: "controller-uid",
					Controller: &controller, BlockOwnerDeletion: &blockOwnerDeletion,
				}}}}
				p.disc.controllerRef = metav1.GetControllerOf(pod)
			}
			s, err := newWebhookServer(context.Background(), p)
			if err != nil || s == nil {
				t.Fatalf("newWebhookServer: %v", err)
			}
			secret, err := p.clientset.CoreV1().Secrets("rlark").Get(context.Background(), wh.CASecretName, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "DaemonSet" {
				if len(secret.OwnerReferences) != 1 {
					t.Fatalf("expected DaemonSet owner, got %v", secret.OwnerReferences)
				}
				owner := secret.OwnerReferences[0]
				if owner.APIVersion != "apps/v1" || owner.Kind != "DaemonSet" || owner.Name != "device-plugin" || owner.UID != "controller-uid" || owner.BlockOwnerDeletion != nil {
					t.Fatalf("unexpected CA Secret owner: %v", owner)
				}
				if p.disc.controllerRef.BlockOwnerDeletion == nil || !*p.disc.controllerRef.BlockOwnerDeletion {
					t.Fatal("modified the discovered controller reference")
				}
			} else if len(secret.OwnerReferences) != 0 {
				t.Fatalf("CA Secret must not fall back to Pod ownership: %v", secret.OwnerReferences)
			}
			if len(p.disc.ownerRefs) != 1 || p.disc.ownerRefs[0].Kind != "Pod" || p.disc.ownerRefs[0].UID != "pod-uid" {
				t.Fatal("changed controller Pod ownership")
			}
		})
	}
}
