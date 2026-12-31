package httpapi

import (
	"github.com/gin-gonic/gin"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// RegisterRoutes registers the routes. It also installs the per-request
// middleware stack (request_id → tracing → trace logger) so that every
// route served by the gateway — including ones mounted by tests — has a
// correlation anchor and an OTel span covering its execution.
func (g *Gateway) RegisterRoutes(r gin.IRouter) {
	r.Use(log.RequestIDMiddleware())
	r.Use(telemetry.GinTracing())
	r.Use(log.TracingLogger())
	r.Use(g.auditRefusals)
	g.routeScopes = make(map[string]RouteTenancy)

	auth := r.Group("/api/v1/auth")
	{
		g.route(auth, TenancyNeutral, http.MethodPost, "/login", g.handleLogin)
	}

	api := r.Group("/api/v1", g.requireJWT(), restrictMustChangePassword())
	rlinfv1alpha1 := api.Group("/rlinf.io/v1alpha1")
	adminAPI := api.Group("", requireAdmin())
	adminRlinfv1alpha1 := rlinfv1alpha1.Group("", requireAdmin())

	g.route(api, TenancyNeutral, http.MethodGet, "/api-reference", g.handleAPIReference)
	users := api.Group("/users")
	{
		if !g.config.TenantMVP {
			g.route(users, TenancyNeutral, http.MethodPut, "/me/default-tenant", g.handleSetDefaultTenant)
		}
		g.route(users, TenancyNeutral, http.MethodGet, "/me", g.handleGetUser)
		g.route(users, TenancyNeutral, http.MethodPatch, "/me", g.handleRenameAccount)
		g.route(users, TenancyNeutral, http.MethodPatch, "/me/password", g.handleChangePassword)
		g.route(users, TenancyNeutral, http.MethodGet, "/:id", g.handleGetUser)
	}
	g.route(adminAPI, TenancyPlatform, http.MethodGet, "/users", g.handleListUsers)
	g.route(adminAPI, TenancyPlatform, http.MethodPost, "/users/:username/reset-password", g.handleResetPassword)
	g.route(adminAPI, TenancyPlatform, http.MethodPost, "/users/by-id/:userId/reset-password", g.handleResetPassword)
	// MVP provisions the account and its membership together. It has no
	// operation for attaching or detaching an existing directory account.
	if !g.config.TenantMVP {
		g.route(adminAPI, TenancyPlatform, http.MethodPost, "/users", g.handleCreateUser)
		g.route(adminAPI, TenancyPlatform, http.MethodDelete, "/users/:username", g.handleDeleteUser)
	}
	tenants := api.Group("/tenants")
	{
		g.route(tenants, TenancyScoped, http.MethodGet, "", g.handleListTenants)
		g.route(tenants, TenancyPlatform, http.MethodPost, "", g.handleCreateTenant)
		g.route(tenants, TenancyScoped, http.MethodGet, "/:id", g.handleGetTenant)
		if !g.config.TenantMVP {
			g.route(tenants, TenancyScoped, http.MethodPatch, "/:id", g.handleUpdateTenant)
			g.route(tenants, TenancyScoped, http.MethodPost, "/:id/suspend", g.handleSuspendTenant)
			g.route(tenants, TenancyScoped, http.MethodPost, "/:id/resume", g.handleResumeTenant)
			g.route(tenants, TenancyScoped, http.MethodGet, "/:id/overview", g.handleTenantOverview)
			g.route(tenants, TenancyScoped, http.MethodGet, "/:id/events", g.handleTenantEvents)
			g.route(tenants, TenancyScoped, http.MethodDelete, "/:id/members/:memberId", g.handleDeleteMember)
			g.route(tenants, TenancyScoped, http.MethodPost, "/:id/owner", g.handleTransferOwner)
		}
		g.route(tenants, TenancyScoped, http.MethodGet, "/:id/members", g.handleListMembers)
		g.route(tenants, TenancyScoped, http.MethodPost, "/:id/members", g.handleAddMember)
		g.route(tenants, TenancyScoped, http.MethodPatch, "/:id/members/:memberId", g.handleUpdateMember)
		g.route(tenants, TenancyScoped, http.MethodGet, "/:id/usage-bindings", g.handleListUsageBindings)
		g.route(tenants, TenancyScoped, http.MethodPost, "/:id/usage-bindings", g.handleCreateUsageBinding)
		g.route(tenants, TenancyScoped, http.MethodDelete, "/:id/usage-bindings/:bindingId", g.handleDeleteUsageBinding)
	}

	// Clusters API
	clusters := api.Group("/clusters", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(clusters, TenancyScoped, http.MethodGet, "", g.listClusters)
		g.route(clusters, TenancyScoped, http.MethodGet, "/:cluster_id", g.getCluster)
	}
	adminClusters := adminAPI.Group("/clusters")
	{
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/node-service", g.createNodeServiceCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "", g.createCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/cordon", g.cordonCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/uncordon", g.uncordonCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/drain", g.drainCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/undrain", g.undrainCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/delist", g.delistCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/delete", g.deleteCluster)
		g.route(adminClusters, TenancyPlatform, http.MethodPost, "/:cluster_id/restore", g.restoreCluster)
		access := adminClusters.Group("/:cluster_id/access")
		g.route(access, TenancyPlatform, http.MethodGet, "", g.manageAccess("get"))
		g.route(access, TenancyPlatform, http.MethodDelete, "", g.manageAccess("delete"))
		g.route(access, TenancyPlatform, http.MethodPut, "/credential", g.manageAccess("credential"))
		g.route(access, TenancyPlatform, http.MethodPost, "/test", g.manageAccess("test"))
		g.route(access, TenancyPlatform, http.MethodPut, "/mode", g.manageAccess("mode"))
	}

	// Node and Domain reads are visible to a tenant when the tenant owns the
	// object or holds an unexpired usage binding for it. The group-level read
	// guard resolves the current tenant and enforces capability admission; the
	// per-object visibility filter lives in the handler.
	nodes := rlinfv1alpha1.Group("/nodes", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(nodes, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListNodes)
		g.route(nodes, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetNode)
	}
	adminNodes := adminRlinfv1alpha1.Group("/nodes")
	{
		g.route(adminNodes, TenancyPlatform, http.MethodPost, "", g.rlinfv1alpha1CreateNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPut, "/:name", g.rlinfv1alpha1UpdateNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPatch, "/:name", g.rlinfv1alpha1PatchNode)
		g.route(adminNodes, TenancyPlatform, http.MethodDelete, "/:name", g.rlinfv1alpha1DeleteNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPost, "/:name/drain", g.drainNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPost, "/:name/undrain", g.undrainNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPost, "/:name/uncordon", g.uncordonNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPost, "/:name/recover", g.recoverNode)
		g.route(adminNodes, TenancyPlatform, http.MethodPatch, "/:name/patch-labels", g.patchNodeLabelsRelay)
		g.route(adminNodes, TenancyPlatform, http.MethodPatch, "/:name/patch-annotations", g.patchNodeAnnotationsRelay)
	}

	// Tenant-scoped resources resolve the caller's current tenant and pass
	// capability admission before reaching a handler. The group-level read
	// guard covers every route (reads stay allowed in a suspended tenant);
	// mutating routes add a write or execute guard on top. The single-tenant mode
	// applies the same operator/member boundary without a tenant lookup.
	workflows := rlinfv1alpha1.Group("/workflows", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(workflows, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListWorkflows)
		g.route(workflows, TenancyScoped, http.MethodPost, "", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1CreateWorkflow)
		g.route(workflows, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetWorkflow)
		g.route(workflows, TenancyScoped, http.MethodPut, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1UpdateWorkflow)
		g.route(workflows, TenancyScoped, http.MethodPatch, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1PatchWorkflow)
		g.route(workflows, TenancyScoped, http.MethodDelete, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1DeleteWorkflow)
	}

	jobs := rlinfv1alpha1.Group("/jobs", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(jobs, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListJobs)
		g.route(jobs, TenancyScoped, http.MethodGet, "/tags", g.rlinfv1alpha1ListJobTags)
		g.route(jobs, TenancyScoped, http.MethodPost, "", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1CreateJob)
		g.route(jobs, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetJob)
		g.route(jobs, TenancyScoped, http.MethodPut, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1UpdateJob)
		g.route(jobs, TenancyScoped, http.MethodPatch, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1PatchJob)
		g.route(jobs, TenancyScoped, http.MethodDelete, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1DeleteJob)
		g.route(jobs, TenancyScoped, http.MethodPost, "/:name/start", g.tenantGuard(tenant.CapabilityResourceExecute), g.rlinfv1alpha1StartJob)
		g.route(jobs, TenancyScoped, http.MethodGet, "/:name/logs", g.rlinfv1alpha1JobLogs)
		g.route(jobs, TenancyScoped, http.MethodGet, "/:name/logs/label-values", g.rlinfv1alpha1JobLogLabelValues)
	}

	tasks := rlinfv1alpha1.Group("/tasks", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(tasks, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListTasksWithProxy)
		g.route(tasks, TenancyScoped, http.MethodPost, "", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1CreateTask)
		g.route(tasks, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetTaskWithProxy)
		g.route(tasks, TenancyScoped, http.MethodPut, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1UpdateTask)
		g.route(tasks, TenancyScoped, http.MethodPatch, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1PatchTask)
		g.route(tasks, TenancyScoped, http.MethodDelete, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1DeleteTask)
		g.route(tasks, TenancyScoped, "*", "/:name/tensorboard/*path", g.tenantGuard(tenant.CapabilityResourceExecute), g.handleTaskTensorBoardProxy)
	}

	pods := rlinfv1alpha1.Group("/pods", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(pods, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListPods)
		g.route(pods, TenancyScoped, http.MethodGet, "/:name/events", g.handlePodEvents)
		g.route(pods, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetPod)
		g.route(pods, TenancyScoped, http.MethodPatch, "/:name", g.tenantGuard(tenant.CapabilityWorkloadWrite), g.rlinfv1alpha1PatchPod)
		g.route(pods, TenancyScoped, http.MethodGet, "/:name/terminal", g.tenantGuard(tenant.CapabilityResourceExecute), g.handlePodTerminal)
	}

	domains := rlinfv1alpha1.Group("/domains", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(domains, TenancyScoped, http.MethodGet, "", g.rlinfv1alpha1ListDomains)
		g.route(domains, TenancyScoped, http.MethodGet, "/:name", g.rlinfv1alpha1GetDomain)
	}
	adminDomains := adminRlinfv1alpha1.Group("/domains")
	{
		g.route(adminDomains, TenancyPlatform, http.MethodPost, "", g.rlinfv1alpha1CreateDomain)
		g.route(adminDomains, TenancyPlatform, http.MethodPut, "/:name", g.rlinfv1alpha1UpdateDomain)
		g.route(adminDomains, TenancyPlatform, http.MethodPatch, "/:name", g.rlinfv1alpha1PatchDomain)
		g.route(adminDomains, TenancyPlatform, http.MethodDelete, "/:name", g.rlinfv1alpha1DeleteDomain)
	}

	certificates := adminAPI.Group("/certificates")
	{
		g.route(certificates, TenancyPlatform, http.MethodGet, "/agent", g.handleListAgentCerts)
		g.route(certificates, TenancyPlatform, http.MethodGet, "/access", g.handleAccessCredentials)
		g.route(certificates, TenancyPlatform, http.MethodPost, "/access/:id/revoke", g.handleAccessCredentials)
		g.route(certificates, TenancyPlatform, http.MethodGet, "/agent/:cluster_id", g.handleGetAgentCert)
		g.route(certificates, TenancyPlatform, http.MethodPost, "/agent", g.handleSignAgentCert)
		g.route(certificates, TenancyPlatform, http.MethodPost, "/node-service", g.handleSignNodeServiceCert)
		g.route(certificates, TenancyPlatform, http.MethodPost, "/revoke", g.handleRevokeCertificate)
	}

	sshUserKeys := api.Group("/ssh-user-keys")
	{
		g.route(sshUserKeys, TenancyScoped, http.MethodGet, "", g.tenantGuard(tenant.CapabilityResourceRead), g.handleListSSHUserKeys)
		g.route(sshUserKeys, TenancyScoped, http.MethodGet, "/directory", g.tenantGuard(tenant.CapabilityResourceRead), g.handleSSHDirectory)
		g.route(sshUserKeys, TenancyScoped, http.MethodPatch, "/:id", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleRenameSSHUserKey)
		g.route(sshUserKeys, TenancyScoped, http.MethodPost, "", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleCreateSSHUserKey)
		g.route(sshUserKeys, TenancyScoped, http.MethodDelete, "/:id", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleDeleteSSHUserKey)
	}
	g.route(api, TenancyScoped, http.MethodPost, "/snapshots/query", g.tenantGuard(tenant.CapabilityResourceRead), g.handleSnapshotQuery)

	images := api.Group("/images", g.tenantGuard(tenant.CapabilityResourceRead))
	{
		g.route(images, TenancyScoped, http.MethodGet, "", g.listImages)
	}

	// Image Registry APIs
	imageRegistries := api.Group("/image-registries", g.tenantGuard(tenant.CapabilityResourceRead), g.registryAccess)
	{
		g.route(imageRegistries, TenancyScoped, http.MethodGet, "", g.handleListImageRegistries)
		g.route(imageRegistries, TenancyScoped, http.MethodPost, "", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleCreateImageRegistry)
		g.route(imageRegistries, TenancyScoped, http.MethodGet, "/:id", g.handleGetImageRegistry)
		g.route(imageRegistries, TenancyScoped, http.MethodPut, "/:id", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleUpdateImageRegistry)
		g.route(imageRegistries, TenancyScoped, http.MethodDelete, "/:id", g.tenantGuard(tenant.CapabilityResourceWrite), g.handleDeleteImageRegistry)
	}

	// System Config APIs
	systemConfig := api.Group("/system-config")
	{
		g.route(systemConfig, TenancyNeutral, http.MethodGet, "", g.handleGetSystemConfig)
	}
	adminSystemConfig := adminAPI.Group("/system-config")
	{
		g.route(adminSystemConfig, TenancyPlatform, http.MethodPut, "", g.handleUpdateSystemConfig)
	}

	// Storage APIs
	storage := api.Group("/storage")
	{
		g.route(storage, TenancyScoped, http.MethodGet, "/storageclass", g.tenantGuard(tenant.CapabilityResourceRead), g.listStorageClass)
		g.route(storage, TenancyScoped, http.MethodGet, "/storageclass/:name", g.tenantGuard(tenant.CapabilityResourceRead), g.getStorageClass)
		g.route(storage, TenancyNeutral, http.MethodGet, "/storageclass/provider", g.listProvider)
		g.route(storage, TenancyScoped, http.MethodPost, "/storageclass", g.tenantGuard(tenant.CapabilityResourceWrite), g.createStorageClass)
		g.route(storage, TenancyScoped, http.MethodPut, "/storageclass/:name", g.tenantGuard(tenant.CapabilityResourceWrite), g.updateStorageClass)
		g.route(storage, TenancyScoped, http.MethodDelete, "/storageclass/:name", g.tenantGuard(tenant.CapabilityResourceWrite), g.deleteStorageClass)

		scFiles := storage.Group("/storageclass/:name")
		{
			g.route(scFiles, TenancyScoped, http.MethodGet, "/list", g.tenantGuard(tenant.CapabilityResourceRead), g.listStorageClassFiles)
			g.route(scFiles, TenancyScoped, http.MethodPost, "/upload", g.tenantGuard(tenant.CapabilityResourceWrite), g.uploadStorageClassFile)
			g.route(scFiles, TenancyScoped, http.MethodGet, "/object/*key", g.tenantGuard(tenant.CapabilityResourceRead), g.getStorageClassObject)
			g.route(scFiles, TenancyScoped, http.MethodDelete, "/object/*key", g.tenantGuard(tenant.CapabilityResourceWrite), g.deleteStorageClassObject)
		}
	}
	// Addon Catalog APIs
	addons := adminAPI.Group("/addons")
	{
		g.route(addons, TenancyPlatform, http.MethodGet, "", g.listAddonCatalog)
		g.route(addons, TenancyPlatform, http.MethodGet, "/:name", g.getAddonCatalog)
	}

	// Installed Addons API (all clusters or filtered by ?cluster=)
	installedAddons := adminAPI.Group("/installed-addons")
	{
		g.route(installedAddons, TenancyPlatform, http.MethodGet, "", g.listInstalledAddons)
	}

	// Cluster Addon APIs
	clusterAddons := adminAPI.Group("/clusters/:cluster_id/addons")
	{
		g.route(clusterAddons, TenancyPlatform, http.MethodGet, "", g.listClusterAddons)
		g.route(clusterAddons, TenancyPlatform, http.MethodPost, "", g.installClusterAddon)
		g.route(clusterAddons, TenancyPlatform, http.MethodGet, "/:name", g.getClusterAddon)
		g.route(clusterAddons, TenancyPlatform, http.MethodPut, "/:name", g.updateClusterAddon)
		g.route(clusterAddons, TenancyPlatform, http.MethodDelete, "/:name", g.deleteClusterAddon)
	}

	// Upgrade Job APIs
	upgradeJobs := adminAPI.Group("/upgrade-jobs")
	{
		g.route(upgradeJobs, TenancyPlatform, http.MethodGet, "", g.rlinfv1alpha1ListUpgradeJobs)
		g.route(upgradeJobs, TenancyPlatform, http.MethodPost, "", g.rlinfv1alpha1CreateUpgradeJob)
		g.route(upgradeJobs, TenancyPlatform, http.MethodGet, "/:name", g.rlinfv1alpha1GetUpgradeJob)
		g.route(upgradeJobs, TenancyPlatform, http.MethodDelete, "/:name", g.rlinfv1alpha1DeleteUpgradeJob)
	}

	// Admin-only data-plane node management (list all K8s nodes including
	// unmanaged ones, and manage/unmanage individual nodes).
	adminDataPlaneNodes := adminAPI.Group("/data-plane-nodes")
	{
		g.route(adminDataPlaneNodes, TenancyPlatform, http.MethodGet, "", g.listDataPlaneNodes)
		g.route(adminDataPlaneNodes, TenancyPlatform, http.MethodGet, "/:agent_id", g.listDataPlaneNodesForCluster)
		g.route(adminDataPlaneNodes, TenancyPlatform, http.MethodPost, "/:agent_id/nodes/:node_name/manage", g.manageDataPlaneNode)
		g.route(adminDataPlaneNodes, TenancyPlatform, http.MethodPost, "/:agent_id/nodes/:node_name/unmanage", g.unmanageDataPlaneNode)
	}
}

// --- Node handlers ---

func (g *Gateway) rlinfv1alpha1ListNodes(c *gin.Context)  { g.handleListNodes(c) }
func (g *Gateway) rlinfv1alpha1CreateNode(c *gin.Context) { g.handleKubeCreate("nodes")(c) }
func (g *Gateway) rlinfv1alpha1GetNode(c *gin.Context)    { g.getInventoryNode(c) }
func (g *Gateway) rlinfv1alpha1UpdateNode(c *gin.Context) { g.handleKubeUpdate("nodes")(c) }
func (g *Gateway) rlinfv1alpha1PatchNode(c *gin.Context)  { g.handleKubePatch("nodes")(c) }

// --- Workflow handlers ---

func (g *Gateway) rlinfv1alpha1ListWorkflows(c *gin.Context)  { g.handleList("workflows")(c) }
func (g *Gateway) rlinfv1alpha1CreateWorkflow(c *gin.Context) { g.handleKubeCreate("workflows")(c) }
func (g *Gateway) rlinfv1alpha1GetWorkflow(c *gin.Context)    { g.handleGet("workflows")(c) }
func (g *Gateway) rlinfv1alpha1UpdateWorkflow(c *gin.Context) { g.handleKubeUpdate("workflows")(c) }
func (g *Gateway) rlinfv1alpha1PatchWorkflow(c *gin.Context)  { g.handleKubePatch("workflows")(c) }
func (g *Gateway) rlinfv1alpha1DeleteWorkflow(c *gin.Context) { g.handleKubeDelete("workflows")(c) }

// --- Job handlers ---

func (g *Gateway) rlinfv1alpha1ListJobs(c *gin.Context)    { g.handleListJobs(c) }
func (g *Gateway) rlinfv1alpha1ListJobTags(c *gin.Context) { g.handleListJobTags(c) }
func (g *Gateway) rlinfv1alpha1CreateJob(c *gin.Context)   { g.handleKubeCreate("jobs")(c) }
func (g *Gateway) rlinfv1alpha1GetJob(c *gin.Context)      { g.handleGet("jobs")(c) }
func (g *Gateway) rlinfv1alpha1UpdateJob(c *gin.Context)   { g.handleKubeUpdate("jobs")(c) }
func (g *Gateway) rlinfv1alpha1PatchJob(c *gin.Context)    { g.handleKubePatch("jobs")(c) }
func (g *Gateway) rlinfv1alpha1DeleteJob(c *gin.Context)   { g.handleKubeDelete("jobs")(c) }
func (g *Gateway) rlinfv1alpha1StartJob(c *gin.Context)    { g.handleStartJob(c) }

// --- Task handlers ---

func (g *Gateway) rlinfv1alpha1CreateTask(c *gin.Context) { g.handleKubeCreate("tasks")(c) }
func (g *Gateway) rlinfv1alpha1UpdateTask(c *gin.Context) { g.handleKubeUpdate("tasks")(c) }
func (g *Gateway) rlinfv1alpha1PatchTask(c *gin.Context)  { g.handleKubePatch("tasks")(c) }
func (g *Gateway) rlinfv1alpha1DeleteTask(c *gin.Context) { g.handleKubeDelete("tasks")(c) }

// --- Pod handlers ---

func (g *Gateway) rlinfv1alpha1ListPods(c *gin.Context) { g.handleList("pods")(c) }
func (g *Gateway) rlinfv1alpha1GetPod(c *gin.Context)   { g.handleGet("pods")(c) }
func (g *Gateway) rlinfv1alpha1PatchPod(c *gin.Context) { g.handleKubePatch("pods")(c) }

// --- Domain handlers ---

func (g *Gateway) rlinfv1alpha1ListDomains(c *gin.Context)  { g.handleList("domains")(c) }
func (g *Gateway) rlinfv1alpha1CreateDomain(c *gin.Context) { g.handleKubeCreate("domains")(c) }
func (g *Gateway) rlinfv1alpha1GetDomain(c *gin.Context)    { g.handleGet("domains")(c) }
func (g *Gateway) rlinfv1alpha1UpdateDomain(c *gin.Context) { g.handleKubeUpdate("domains")(c) }
func (g *Gateway) rlinfv1alpha1PatchDomain(c *gin.Context)  { g.handleKubePatch("domains")(c) }
func (g *Gateway) rlinfv1alpha1DeleteDomain(c *gin.Context) { g.handleKubeDelete("domains")(c) }

// --- UpgradeJob handlers ---

func (g *Gateway) rlinfv1alpha1ListUpgradeJobs(c *gin.Context)  { g.handleList("upgradejobs")(c) }
func (g *Gateway) rlinfv1alpha1CreateUpgradeJob(c *gin.Context) { g.handleKubeCreate("upgradejobs")(c) }
func (g *Gateway) rlinfv1alpha1GetUpgradeJob(c *gin.Context)    { g.handleGet("upgradejobs")(c) }
func (g *Gateway) rlinfv1alpha1DeleteUpgradeJob(c *gin.Context) { g.handleKubeDelete("upgradejobs")(c) }
