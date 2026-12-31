package httpapi

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/storage"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"k8s.io/apimachinery/pkg/util/validation"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

// StorageClassData 定义StorageClass的响应数据结构.
type StorageClassData struct {
	Name             string   `json:"name"`
	StorageClassName string   `json:"storageClassName"`
	Clusters         []string `json:"clusters"`
	Description      string   `json:"description"`
	Bucket           string   `json:"bucket"`
	Provider         string   `json:"provider"`
	Endpoint         string   `json:"endpoint"`
	Region           string   `json:"region"`
	PathStyle        bool     `json:"pathStyle"`
	AccessKeyId      string   `json:"accessKeyId"`
	TenantID         string   `json:"tenantID"`
	CreatedBy        string   `json:"createdBy,omitempty"`
	CreatedAt        string   `json:"createdAt"`
}

// Provider 定义存储提供商信息.
type Provider struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// listStorageClass reads StorageClass declarations from the management plane.
// The distribution controllers own delivery to the data plane, so listing does
// not need to contact cluster agents.
func (g *Gateway) listStorageClass(c *gin.Context) {
	scope, ok := g.declarationScope(c)
	if !ok {
		return
	}
	secrets, err := g.listDeclarationSecrets(c.Request.Context(), storageClassReplicationLabel, scope)
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list storage class replications: %v", err), err)
		return
	}
	requestedClusters := parseStorageClassClusters(c.Query("clusters"))
	data := make(map[string]*StorageClassData, len(secrets))
	duplicate := make(map[string]bool)
	for i := range secrets {
		item, err := storageClassData(&secrets[i])
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage class data")
			return
		}
		if len(requestedClusters) != 0 {
			item.Clusters = intersectStorageClassClusters(item.Clusters, requestedClusters)
			if len(item.Clusters) == 0 {
				continue
			}
		}
		key := item.Name
		if previous, exists := data[key]; exists && !duplicate[key] {
			delete(data, key)
			data[previous.StorageClassName] = previous
			duplicate[key] = true
		}
		if duplicate[key] || common.IsStorageClassID(key) {
			key = item.StorageClassName
		}
		data[key] = item
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "success": true})
}

func storageClassData(secret *v1.Secret) (*StorageClassData, error) {
	id, stored, err := storageClassFromSecret(secret)
	if err != nil {
		return nil, err
	}
	return &StorageClassData{
		Name: stored.Name, StorageClassName: id, Clusters: stored.Clusters, Description: stored.Description, Bucket: stored.Bucket,
		Provider: stored.Provider, Endpoint: stored.Endpoint, Region: stored.Region, PathStyle: stored.PathStyle,
		AccessKeyId: maskStorageAccessKeyID(stored.AccessKeyID), TenantID: tenant.IDOf(secret), CreatedBy: secret.Annotations[tenant.CreatedByAnnotation], CreatedAt: secret.CreationTimestamp.UTC().Format(time.RFC3339),
	}, nil
}

func (g *Gateway) getStorageClass(c *gin.Context) {
	secret, ok := g.authorizedStorageClass(c)
	if !ok {
		return
	}
	item, err := storageClassData(secret)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage class data")
		return
	}
	c.JSON(http.StatusOK, item)
}

const storageAccessKeyMask = "*****"

func maskStorageAccessKeyID(value string) string {
	if len(value) <= 4 {
		return storageAccessKeyMask
	}
	return value[:2] + storageAccessKeyMask + value[len(value)-2:]
}

func isMaskedStorageAccessKeyID(value string) bool {
	return strings.Contains(value, storageAccessKeyMask)
}

func parseStorageClassClusters(value string) map[string]struct{} {
	clusters := map[string]struct{}{}
	for _, cluster := range strings.Split(value, ",") {
		cluster = strings.TrimSpace(cluster)
		if cluster != "" {
			clusters[cluster] = struct{}{}
		}
	}
	return clusters
}

func intersectStorageClassClusters(clusters []string, requested map[string]struct{}) []string {
	filtered := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		if _, ok := requested[cluster]; ok {
			filtered = append(filtered, cluster)
		}
	}
	return filtered
}

// listProvider 列出支持的存储提供商. 目录由 storage.Providers 单一维护,
// 与创建/更新时的 provider 校验共用同一份数据, 避免客户端提交 rclone 无法
// 识别的取值.
func (g *Gateway) listProvider(c *gin.Context) {
	providers := make([]Provider, 0, len(storage.Providers))
	for _, provider := range storage.Providers {
		providers = append(providers, Provider{Name: provider.DisplayName, Value: provider.Value})
	}

	c.JSON(http.StatusOK, gin.H{
		"data":    providers,
		"success": true,
	})
}

// annoStorageClassDescription is the annotation key under which a human-readable
// description of a rlark-managed StorageClass is stored.
const annoStorageClassDescription = "rlark.io/description"

const annoStorageClassName = "rlark.io/name"

const (
	storageClassVersion           = "v1"
	storageClassCreateAttempts    = 3
	storageClassValidationTimeout = 10 * time.Second
	storageClassNamespacePrefix   = "rlark-"
	storageClassReplicationLabel  = "rlark.io/storageclass-replication"
	storageClassDeliveryLabel     = common.StorageClassDeliveryLabel

	CodeStorageClassRequiredFields = "STORAGE_CLASS_REQUIRED_FIELDS"
)

type storedStorageClass struct {
	Version     string   `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Clusters    []string `json:"clusters"`
	Provider    string   `json:"provider"`
	Endpoint    string   `json:"endpoint"`
	AccessKeyID string   `json:"access_key_id"`
	AccessKey   string   `json:"access_key_secret"`
	Bucket      string   `json:"bucket"`
	Region      string   `json:"region"`
	PathStyle   bool     `json:"path_style"`
}

func newStorageClassID() string {
	return "sc-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}

func storageClassReplicationName(id string) string { return id + "-replication" }
func storageClassDeliveryName(id string) string    { return id + "-delivery" }

func parseStorageClassID(name string) (string, bool) {
	const suffix = "-replication"
	if !strings.HasSuffix(name, suffix) {
		return "", false
	}
	id := strings.TrimSuffix(name, suffix)
	return id, common.IsStorageClassID(id)
}

// CreateStorageClassRequest defines the payload for creating a rclone-backed
// StorageClass across one or more clusters. The S3-compatible remote config is
// stored in a per-class Secret referenced by the StorageClass.
type CreateStorageClassRequest struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Description string `json:"description"`

	Clusters []string `json:"clusters"`

	Provider        string `json:"provider"`
	Endpoint        string `json:"endpoint"`
	AccessKeyId     string `json:"access_key_id"`
	AccessKeySecret string `json:"access_key_secret"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	PathStyle       bool   `json:"path_style"`
}

// ssSecretTemplate is the rclone remote config rendered into the StorageClass
// Secret from a CreateStorageClassRequest.
const ssSecretTemplate = `
[s3]
type = s3
provider = {{ .Provider }}
endpoint = {{ .Endpoint }}
access_key_id = {{ .AccessKeyId }}
secret_access_key = {{ .AccessKeySecret }}
{{- if .Region }}
region = {{ .Region}}
{{- end }}
force_path_style = {{ .PathStyle }}
no_check_bucket = true
`

var ssSecretTmpl = template.Must(template.New("ss-secret").Parse(ssSecretTemplate))

// createStorageClass stores a Replication declaration. The Replication and
// Delivery controllers apply the StorageClass bundle to selected clusters.
func (g *Gateway) createStorageClass(c *gin.Context) {
	var req CreateStorageClassRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	stored, err := normalizeStorageClass(req)
	if err != nil {
		respondStorageClassValidationError(c, err)
		return
	}
	tenantID, createdBy, createdByUsername, ok := g.resolveWriteIdentity(c)
	if !ok {
		return
	}
	if err := validateStorageClassCredentials(c.Request.Context(), stored); err != nil {
		respondStorageClassCredentialValidationError(c, err)
		return
	}
	for range storageClassCreateAttempts {
		id := newStorageClassID()
		secret, err := buildStorageClassReplicationSecret(g.managementNamespace(), id, tenantID, stored)
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
			return
		}
		tenant.SetIdentity(secret, tenantID, createdBy, createdByUsername)
		if _, err := g.rawClient.CoreV1().Secrets(secret.Namespace).Create(c.Request.Context(), secret, metav1.CreateOptions{}); err != nil {
			if errors.IsAlreadyExists(err) {
				continue
			}
			respondKubeError(c, fmt.Sprintf("create storage class replication: %v", err), err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to allocate storage class id")
}

// updateStorageClass updates the Replication declaration selected by the legacy
// name route while retaining its stable internal identity.
func (g *Gateway) updateStorageClass(c *gin.Context) {
	secret, ok := g.authorizedStorageClass(c)
	if !ok {
		return
	}
	id, existing, err := storageClassFromSecret(secret)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage class data")
		return
	}
	name := existing.Name
	var req CreateStorageClassRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	if req.Name == "" {
		req.Name = name
	}
	if req.Name != name {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "storage class name cannot be changed")
		return
	}
	if req.AccessKeyId == "" || isMaskedStorageAccessKeyID(req.AccessKeyId) {
		req.AccessKeyId = existing.AccessKeyID
	}
	if req.AccessKeySecret == "" {
		req.AccessKeySecret = existing.AccessKey
	}
	stored, err := normalizeStorageClass(req)
	if err != nil {
		respondStorageClassValidationError(c, err)
		return
	}
	if err := validateStorageClassCredentials(c.Request.Context(), stored); err != nil {
		respondStorageClassCredentialValidationError(c, err)
		return
	}
	rebuilt, err := buildStorageClassReplicationSecret(secret.Namespace, id, tenant.IDOf(secret), stored)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to build storage class")
		return
	}
	secret.Data = rebuilt.Data
	if _, err := g.rawClient.CoreV1().Secrets(secret.Namespace).Update(c.Request.Context(), secret, metav1.UpdateOptions{}); err != nil {
		respondKubeError(c, "failed to update storage class declaration", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// deleteStorageClass deletes the Replication declaration selected by the legacy
// name route. Distribution finalizers clean up Delivery declarations and local objects.
func (g *Gateway) deleteStorageClass(c *gin.Context) {
	secret, ok := g.authorizedStorageClass(c)
	if !ok {
		return
	}
	if err := g.rawClient.CoreV1().Secrets(secret.Namespace).Delete(c.Request.Context(), secret.Name, declarationDeleteOptions(secret)); err != nil {
		if errors.IsNotFound(err) {
			respondError(c, http.StatusNotFound, CodeResourceNotFound, "storage class not found")
			return
		}
		respondKubeError(c, fmt.Sprintf("delete storage class replication: %v", err), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

type storageClassValidationError struct {
	fields []string
}

func (e *storageClassValidationError) Error() string {
	return strings.Join(e.fields, ", ") + " are required"
}

func requiredStorageClassFields(req CreateStorageClassRequest) []string {
	var fields []string
	if strings.TrimSpace(req.Name) == "" {
		fields = append(fields, "name")
	}
	if strings.TrimSpace(req.Bucket) == "" {
		fields = append(fields, "bucket")
	}
	if strings.TrimSpace(req.AccessKeySecret) == "" {
		fields = append(fields, "access_key_secret")
	}
	return fields
}

func respondStorageClassValidationError(c *gin.Context, err error) {
	var validationErr *storageClassValidationError
	if stderrors.As(err, &validationErr) {
		respondErrorWithDetails(c, http.StatusBadRequest, CodeStorageClassRequiredFields, validationErr.Error(), map[string]any{"fields": validationErr.fields})
		return
	}
	respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
}

var validateStorageClassCredentials = func(ctx context.Context, stored storedStorageClass) error {
	config := storage.DefaultConfig()
	config.Provider = stored.Provider
	config.Endpoint = stored.Endpoint
	config.AccessKeyId = stored.AccessKeyID
	config.SecretAccessKey = stored.AccessKey
	config.Region = stored.Region
	config.UsePathStyle = stored.PathStyle
	config.Bucket = stored.Bucket
	client, err := storage.NewClient(config)
	if err != nil {
		return fmt.Errorf("create storage client: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, storageClassValidationTimeout)
	defer cancel()
	if err := client.ValidateBucketCredentials(ctx); err != nil {
		return fmt.Errorf("head storage bucket: %w", err)
	}
	return nil
}

func respondStorageClassCredentialValidationError(c *gin.Context, err error) {
	log.FromContext(c.Request.Context()).Error(err, "storage credential validation failed")
	respondError(c, http.StatusBadRequest, CodeInvalidRequest, "storage credentials cannot access the configured bucket")
}

func normalizeStorageClass(req CreateStorageClassRequest) (storedStorageClass, error) {
	name := strings.TrimSpace(req.Name)
	if fields := requiredStorageClassFields(req); len(fields) != 0 {
		return storedStorageClass{}, &storageClassValidationError{fields: fields}
	}
	clusters := make([]string, 0, len(req.Clusters))
	for _, cluster := range req.Clusters {
		cluster = strings.TrimSpace(cluster)
		if cluster == "" {
			return storedStorageClass{}, fmt.Errorf("cluster IDs must not be empty")
		}
		if problems := validation.IsDNS1123Label(cluster); len(problems) != 0 {
			return storedStorageClass{}, fmt.Errorf("invalid cluster ID %q: %s", cluster, strings.Join(problems, "; "))
		}
		clusters = append(clusters, cluster)
	}
	if len(clusters) == 0 {
		return storedStorageClass{}, fmt.Errorf("clusters is required")
	}
	sort.Strings(clusters)
	clusters = slices.Compact(clusters)
	// Provider 必须来自已知目录: rclone 对未知 provider 只记录告警并回退到通用
	// 配置, 错误取值在数据面只表现为挂载后的 I/O 错误. 这里同时把历史客户端提交
	// 的展示名(如 "Aliyun OSS")改写为 canonical 取值.
	provider, ok := storage.LookupProvider(req.Provider)
	if !ok {
		return storedStorageClass{}, fmt.Errorf("unsupported provider %q", req.Provider)
	}
	// Endpoint 只描述服务端地址, 不含 bucket: AWS SDK 与 rclone 都会自行按
	// virtual-hosted 规则拼接 bucket.
	endpoint, err := storage.NormalizeEndpoint(provider.Value, req.Endpoint, req.Region)
	if err != nil {
		return storedStorageClass{}, err
	}
	return storedStorageClass{
		Version: storageClassVersion, Name: name, Description: req.Description, Clusters: clusters,
		Provider: provider.Value, Endpoint: endpoint, AccessKeyID: req.AccessKeyId, AccessKey: req.AccessKeySecret,
		Bucket: req.Bucket, Region: strings.TrimSpace(req.Region),
		PathStyle: storage.EffectivePathStyle(provider.Value, req.PathStyle),
	}, nil
}

func buildStorageClassReplicationSecret(namespace, id, tenantID string, stored storedStorageClass) (*v1.Secret, error) {
	workloadNamespace, err := tenant.WorkloadNamespace(tenantID)
	if err != nil {
		return nil, err
	}
	req := CreateStorageClassRequest{
		Name: stored.Name, Namespace: workloadNamespace, Description: stored.Description, Clusters: stored.Clusters,
		Provider: stored.Provider, Endpoint: stored.Endpoint, AccessKeyId: stored.AccessKeyID, AccessKeySecret: stored.AccessKey,
		Bucket: stored.Bucket, Region: stored.Region, PathStyle: stored.PathStyle,
	}
	var config strings.Builder
	if err := ssSecretTmpl.Execute(&config, req); err != nil {
		return nil, fmt.Errorf("render secret config: %w", err)
	}
	secretName := id + "-secret"
	storageSecret := v1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: req.Namespace, Labels: map[string]string{"controller": "rlark", tenant.IDLabel: tenantID}},
		StringData: map[string]string{"remote": "s3", "remotePath": req.Bucket, "configData": config.String()},
	}
	annotations := map[string]string{annoStorageClassDescription: req.Description}
	if problems := validation.IsValidLabelValue(req.Name); len(problems) == 0 {
		annotations[annoStorageClassName] = req.Name
	}
	storageClass := storagev1.StorageClass{
		TypeMeta: metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass"},
		ObjectMeta: metav1.ObjectMeta{
			Name: id, Labels: map[string]string{"controller": "rlark", tenant.IDLabel: tenantID}, Annotations: annotations,
		},
		Provisioner: "rclone.csi.veloxpack.io", ReclaimPolicy: ptr.To(v1.PersistentVolumeReclaimRetain),
		VolumeBindingMode: ptr.To(storagev1.VolumeBindingImmediate), AllowVolumeExpansion: ptr.To(true),
		Parameters: map[string]string{
			"remote": "s3", "remotePath": req.Bucket,
			common.CSINodePublishSecretName:      secretName,
			common.CSINodePublishSecretNamespace: req.Namespace,
		},
		// allow-other 与 umask=000 解决 FUSE 的访问限制: rclone mount 由以 root 运行
		// 的 CSI Node 插件建立, 内核 FUSE 默认只允许挂载者本人访问挂载点, 非 root
		// 业务容器会直接收到 EACCES; 对象存储本身没有 POSIX 权限, 放开模拟权限位后
		// 实际访问控制仍由 StorageClass 绑定的凭据 Secret 决定.
		MountOptions: []string{"vfs-cache-mode=writes", "dir-cache-time=5m", "attr-timeout=1m", "poll-interval=5s", "vfs-write-back=1s", "vfs-cache-max-age=10m", "buffer-size=64M", "transfers=8", "checkers=16", "fast-list", "allow-other", "umask=000"},
	}
	storageManifests, err := yaml.Marshal([]any{storageSecret, storageClass})
	if err != nil {
		return nil, fmt.Errorf("marshal storage class manifests: %w", err)
	}
	deliveryConfig := distribution.Config{Apply: distribution.ApplyPolicy{Mode: "ServerSideApply", ConflictPolicy: "Fail", DeletionPolicy: "Delete"}}
	deliveryConfig.Security.AllowClusterScoped = true
	deliveryConfigYAML, err := yaml.Marshal(deliveryConfig)
	if err != nil {
		return nil, fmt.Errorf("marshal delivery config: %w", err)
	}
	delivery := v1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   storageClassDeliveryName(id),
			Labels: map[string]string{storageClassDeliveryLabel: "true", tenant.IDLabel: tenantID},
		},
		Type: distribution.DeliverySecretType,
		Data: map[string][]byte{"config": deliveryConfigYAML, "manifests": storageManifests},
	}
	deliveryManifest, err := yaml.Marshal([]v1.Secret{delivery})
	if err != nil {
		return nil, fmt.Errorf("marshal delivery secret manifest: %w", err)
	}
	replicationConfig := distribution.Config{Apply: distribution.ApplyPolicy{Mode: "ServerSideApply", ConflictPolicy: "Fail", DeletionPolicy: "Delete"}}
	replicationConfig.Targets.Namespaces = &distribution.GlobSelector{Exclude: []string{"rlark-system"}}
	replicationConfig.Targets.Namespaces.Include = append(replicationConfig.Targets.Namespaces.Include, req.Clusters...)
	replicationConfigYAML, err := yaml.Marshal(replicationConfig)
	if err != nil {
		return nil, fmt.Errorf("marshal replication config: %w", err)
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("marshal storage class: %w", err)
	}
	return &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      storageClassReplicationName(id),
			Namespace: namespace,
			Labels:    map[string]string{storageClassReplicationLabel: "true", tenant.IDLabel: tenantID},
		},
		Type: distribution.ReplicationSecretType,
		Data: map[string][]byte{"storageclass": storedJSON, "config": replicationConfigYAML, "manifests": deliveryManifest},
	}, nil
}

func storageClassFromSecret(secret *v1.Secret) (string, storedStorageClass, error) {
	id, ok := parseStorageClassID(secret.Name)
	if !ok || secret.Labels[storageClassReplicationLabel] != "true" || secret.Type != distribution.ReplicationSecretType {
		return "", storedStorageClass{}, fmt.Errorf("secret %q is not a storage class replication", secret.Name)
	}
	var stored storedStorageClass
	if err := json.Unmarshal(secret.Data["storageclass"], &stored); err != nil {
		return "", storedStorageClass{}, fmt.Errorf("decode stored storage class: %w", err)
	}
	if stored.Version != storageClassVersion {
		return "", storedStorageClass{}, fmt.Errorf("unsupported storage class version %q", stored.Version)
	}
	// 读取历史记录时把 provider 的展示名改写为 canonical 取值, 并按该 provider
	// 实际支持的寻址方式修正 path_style, 使旧记录与新写入的记录行为一致.
	if provider, ok := storage.LookupProvider(stored.Provider); ok {
		stored.Provider = provider.Value
		stored.PathStyle = storage.EffectivePathStyle(provider.Value, stored.PathStyle)
	}
	return id, stored, nil
}

// authorizedStorageClass resolves both stable IDs and legacy display names in the
// caller's scope. Ambiguous names require the ID. Consumers operate on this
// exact object so a second lookup cannot change the authorization target.
func (g *Gateway) authorizedStorageClass(c *gin.Context) (*v1.Secret, bool) {
	scope, ok := g.declarationScope(c)
	if !ok {
		return nil, false
	}
	name := c.Param("name")
	secrets, err := g.listDeclarationSecrets(c.Request.Context(), storageClassReplicationLabel, scope)
	if err != nil {
		respondKubeError(c, "failed to read storage declaration", err)
		return nil, false
	}
	var found *v1.Secret
	for i := range secrets {
		id, stored, err := storageClassFromSecret(&secrets[i])
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage declaration")
			return nil, false
		}
		if name == id {
			return &secrets[i], true
		}
		if stored.Name == name {
			if found != nil {
				respondError(c, http.StatusConflict, CodeResourceConflict, "ambiguous storage class name; specify the storage class ID")
				return nil, false
			}
			found = &secrets[i]
		}
	}
	if found == nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "storage class not found")
		return nil, false
	}
	return found, true
}

// Construct the client from the authorized snapshot. Caching by display name
// can select a different tenant or retain credentials after rotation.
func storageClientFor(secret *v1.Secret) (*storage.Client, error) {
	_, stored, err := storageClassFromSecret(secret)
	if err != nil {
		return nil, fmt.Errorf("decode storage class declaration: %w", err)
	}
	config := storage.DefaultConfig()
	config.Provider = stored.Provider
	config.Endpoint = stored.Endpoint
	config.AccessKeyId = stored.AccessKeyID
	config.SecretAccessKey = stored.AccessKey
	config.Region = stored.Region
	config.UsePathStyle = stored.PathStyle
	config.Bucket = stored.Bucket
	client, err := storage.NewClient(config)
	if err != nil {
		return nil, fmt.Errorf("create storage client: %w", err)
	}
	return client, nil
}

func (g *Gateway) storageObjectClient(c *gin.Context) (*storage.Client, *v1.Secret, bool) {
	secret, ok := g.authorizedStorageClass(c)
	if !ok {
		return nil, nil, false
	}
	client, err := storageClientFor(secret)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, "storage credentials are unavailable")
		return nil, nil, false
	}
	return client, secret, true
}

// listStorageClassFiles handles GET /api/v1/storage/storageclass/:name/list
// with query parameters: prefix, delimiter, marker, maxKeys.
func (g *Gateway) listStorageClassFiles(c *gin.Context) {

	client, _, ok := g.storageObjectClient(c)
	if !ok {
		return
	}

	prefix := c.Query("prefix")
	delimiter := c.Query("delimiter")
	marker := c.Query("marker")
	if !storage.ValidObjectPath(prefix, true) || !storage.ValidObjectPath(marker, true) {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid object prefix or marker")
		return
	}
	maxKeysStr := c.Query("maxKeys")

	// Default to "/" so folders are grouped as common prefixes. Callers that
	// want a flat listing can explicitly pass an empty delimiter.
	if _, ok := c.GetQuery("delimiter"); !ok {
		delimiter = "/"
	}

	var maxKeys int
	if maxKeysStr != "" {
		if mk, err := strconv.Atoi(maxKeysStr); err == nil {
			maxKeys = mk
		}
	}

	options := &storage.ListOptions{
		Prefix:    prefix,
		MaxKeys:   maxKeys,
		Delimiter: delimiter,
		Marker:    marker,
	}

	result, err := client.ListObjectsWithDelimiter(options)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"objects":         result.Objects,
		"common_prefixes": result.CommonPrefixes,
		"is_truncated":    result.IsTruncated,
		"next_marker":     result.NextMarker,
		"max_keys":        result.MaxKeys,
	})
}

// uploadStorageClassFile handles POST /api/v1/storage/storageclass/:name/upload.
func (g *Gateway) uploadStorageClassFile(c *gin.Context) {

	client, _, ok := g.storageObjectClient(c)
	if !ok {
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "No file uploaded")
		return
	}
	defer utils.CloseIO(file)

	objectKey, err := client.UploadFileFromMultipart(header)
	if stderrors.Is(err, storage.ErrInvalidObjectKey) {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "invalid object key")
		return
	}
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"key": objectKey})
}

// getStorageClassObject handles GET /api/v1/storage/storageclass/:name/object/*key
// It returns a presigned URL for downloading the object.
func (g *Gateway) getStorageClassObject(c *gin.Context) {
	client, secret, ok := g.storageObjectClient(c)
	if !ok {
		return
	}
	// gin's *key catch-all includes the leading slash; strip it so the object
	// key doesn't start with "/", which would produce a "//" in the presigned
	// URL path. Browsers/HTTP clients normalize "//" to "/", breaking the
	// signature and causing SignatureDoesNotMatch from OSS.
	key := strings.TrimPrefix(c.Param("key"), "/")
	if !storage.ValidObjectPath(key, false) {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid object key")
		return
	}

	maxSeconds := g.config.StorageURLTTLSeconds
	if maxSeconds == 0 {
		maxSeconds = 300
	}
	expireSeconds := maxSeconds
	if requested, supplied := c.GetQuery("expire"); supplied {
		parsed, err := strconv.ParseInt(requested, 10, 64)
		if err != nil || parsed < 1 {
			respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "expire must be a positive number of seconds")
			return
		}
		expireSeconds = min(parsed, maxSeconds)
	}
	url, err := client.GetObjectURL(key, expireSeconds)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	id, _ := parseStorageClassID(secret.Name) // authorizedStorageClass validates the declaration format.
	if g.tenancy != nil {
		if err := g.tenancy.stores.RecordStorageDownload(c.Request.Context(), tenant.IDOf(secret), c.GetString(authSubjectKey), id, key, expireSeconds); err != nil {
			storeUnavailableError().respond(c)
			return
		}
	} else {
		log.FromContext(c.Request.Context()).Info("issued storage download URL", "tenant", tenant.IDOf(secret), "subject", c.GetString(authSubjectKey), "storageClass", id, "objectKey", key, "expiresIn", expireSeconds)
	}
	c.JSON(http.StatusOK, gin.H{"url": url})
}

// deleteStorageClassObject handles DELETE /api/v1/storage/storageclass/:name/object/*key.
func (g *Gateway) deleteStorageClassObject(c *gin.Context) {
	client, _, ok := g.storageObjectClient(c)
	if !ok {
		return
	}
	key := strings.TrimPrefix(c.Param("key"), "/")
	if !storage.ValidObjectPath(key, false) {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid object key")
		return
	}

	err := client.DeleteObject(key)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Object deleted successfully"})
}
