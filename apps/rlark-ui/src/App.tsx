import { useEffect, useState } from "react";
import { Check, CircleDot, CloudCog } from "lucide-react";
import type { Job } from "./data";
import { jobForClone } from "./utils/job";
import { copy, type Lang, type Theme } from "./i18n";
import { navItems } from "./constants";
import type { Page } from "./types";
import { hasTerminalSession, parseRoute, useIsAdminPath } from "./utils/route";
import { Logo, Header, PlatformFooter } from "./components/shared";
import { TerminalPage } from "./components/terminal";
import { Overview } from "./pages/Overview";
import { ClustersPage } from "./pages/Clusters";
import { ClusterManagementPage } from "./pages/ClusterManagement";
import { JobsPage } from "./pages/Jobs";
import {
  StorageClassesPage,
  StorageClassCreatePage,
  StorageClassFilesPage,
} from "./pages/Storage";
import { CreateJobModal } from "./pages/CreateJob";
import { ImageRegistriesPage } from "./pages/ImageRegistries";
import { UserLogin } from "./pages/Login";
import { SSHKeysPage } from "./pages/SSHKeys";
import { AdminApp } from "./admin/AdminApp";
import { NoTenantPage } from "./pages/Tenant";
import { TenantNotice } from "./components/TenantSwitcher";
import { UsersPage } from "./pages/Users";
import { tenantAccountName } from "./utils/tenant";
import { membershipRoleLabel } from "./utils/tenantRoleLabels";
import { AccountPage } from "./pages/Account";
import { useTenantSession } from "./useTenantSession";
import { useBackendMode, usePersistentState } from "./hooks";
import {
  clearAuthSession,
  clearCurrentTenant,
  hasAuthSession,
  UNAUTHORIZED_EVENT,
  PASSWORD_CHANGE_KEY,
} from "./api";

type NavigateOptions = {
  replace?: boolean;
  query?: Record<string, string | undefined>;
};

export default function App() {
  const isAdmin = useIsAdminPath();
  const isTerminal = window.location.pathname === "/terminal";
  const [{ page, sub }, setRoute] = useState(parseRoute);
  const [collapsed, setCollapsed] = usePersistentState(
    "rlark-sidebar-collapsed",
    false,
  );
  const [groupCollapsed, setGroupCollapsed] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [storageCreateOpen, setStorageCreateOpen] = useState(() => {
    const route = parseRoute();
    return route.page === "storageClass" && route.sub === "create";
  });
  const [storageRefreshKey, setStorageRefreshKey] = useState(0);
  const [cloneJob, setCloneJob] = useState<Job | null>(null);
  const [editJob, setEditJob] = useState<Job | null>(null);
  const [restartAfterEdit, setRestartAfterEdit] = useState(false);
  const [jobSubmitNotice, setJobSubmitNotice] = useState("");
  const [lang, setLang] = usePersistentState<Lang>("rlark-language", "zh");
  const [theme, setTheme] = usePersistentState<Theme>("rlark-theme", "light");
  const { isMockMode } = useBackendMode();
  const [userLoggedIn, setUserLoggedIn] = useState(
    () =>
      (import.meta.env.DEV && isMockMode) ||
      (typeof sessionStorage !== "undefined" && hasAuthSession("user")),
  );
  const [mustChange, setMustChange] = useState(
    () => sessionStorage.getItem(PASSWORD_CHANGE_KEY) === "1",
  );
  const terminalLoggedIn =
    (import.meta.env.DEV && isMockMode) ||
    (typeof sessionStorage !== "undefined" &&
      hasTerminalSession(sessionStorage));
  const [userName, setUserName] = useState(
    () => sessionStorage.getItem("rlark-user-name") || "user",
  );
  const tenant = useTenantSession(userLoggedIn && !isAdmin);
  const c = copy[lang];
  const showRegistry = tenant.me?.registrySelfService === true;
  const membership = tenant.tenants.find(
    (entry) => entry.id === tenant.tenantID,
  );

  useEffect(() => {
    document.title = isTerminal
      ? "WebTerminal · RLark"
      : isAdmin
        ? lang === "zh"
          ? "RLark 管理后台"
          : "RLark Admin Console"
        : lang === "zh"
          ? "RLark具身智能云原生纳管平台"
          : "RLark Cloud-Native Embodied Intelligence Platform";
    const favicon = document.querySelector<HTMLLinkElement>("#app-favicon");
    if (favicon) {
      favicon.href = "/favicon.png";
    }
  }, [isAdmin, isTerminal, lang]);

  const navigate = (
    next: Page,
    name?: string,
    options: NavigateOptions = {},
  ) => {
    const sub = name ?? "";
    const encodedSub = name ? encodeURIComponent(name) : "";
    setGroupCollapsed(false);
    setRoute({ page: next, sub });
    let path: string;
    if (next === "overview" && !sub) {
      path = "/";
    } else if (next === "clusters-management") {
      path = encodedSub ? `/clusters/${encodedSub}` : "/clusters";
    } else if (next === "clusters-nodes") {
      path = encodedSub ? `/nodes/${encodedSub}` : "/nodes";
    } else {
      path = `/${next}${encodedSub ? "/" + encodedSub : ""}`;
    }
    const params = new URLSearchParams();
    Object.entries(options.query ?? {}).forEach(([key, value]) => {
      if (value) params.set(key, value);
    });
    if (params.size) path += `?${params.toString()}`;
    window.history[options.replace ? "replaceState" : "pushState"](
      {},
      "",
      path,
    );
  };

  useEffect(() => {
    const onPop = () => {
      setGroupCollapsed(false);
      setRoute(parseRoute());
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  useEffect(() => {
    const onUnauthorized = () => setUserLoggedIn(false);
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);

  // A tenant-scoped console is unusable without a tenant: both an empty
  // membership list and a TENANT_REQUIRED rejection land on /no-tenant instead
  // of letting every page retry a request that cannot succeed.
  const tenantRequired =
    tenant.needsTenant || tenant.error?.kind === "tenant-required";
  useEffect(() => {
    if (isAdmin || isTerminal || mustChange || !userLoggedIn || tenant.loading)
      return;
    if (tenantRequired && page !== "no-tenant") {
      navigate("no-tenant", undefined, { replace: true });
    } else if (!tenantRequired && !tenant.error && page === "no-tenant") {
      navigate("overview", undefined, { replace: true });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    tenantRequired,
    page,
    mustChange,
    isAdmin,
    isTerminal,
    userLoggedIn,
    tenant.loading,
    tenant.error,
  ]);

  useEffect(() => {
    if (!jobSubmitNotice) return;
    const timer = window.setTimeout(() => setJobSubmitNotice(""), 4000);
    return () => window.clearTimeout(timer);
  }, [jobSubmitNotice]);

  if (isAdmin) return <AdminApp />;
  if (!userLoggedIn && !(isTerminal && terminalLoggedIn)) {
    return (
      <UserLogin
        lang={lang}
        onLogin={(name, restricted) => {
          setMustChange(restricted);
          if (restricted) navigate("users", "account", { replace: true });
          setUserName(name);
          setUserLoggedIn(true);
        }}
      />
    );
  }

  if (mustChange) {
    return (
      <main className={`account-first-password theme-${theme}`}>
        <AccountPage
          copy={c}
          me={tenant.me}
          tenants={tenant.tenants}
          tenantID={tenant.tenantID}
          passwordOnly
          onChanged={() => {
            setMustChange(false);
            tenant.reload();
            navigate("users", "account", { replace: true });
          }}
        />
      </main>
    );
  }

  if (isTerminal) {
    const params = new URLSearchParams(window.location.search);
    const workerCRName = params.get("worker") ?? "";
    const jobName = params.get("job") ?? "";
    const workerStatus = params.get("status") ?? "";
    if (!workerCRName) {
      return (
        <div className="terminal-page-error">
          {lang === "zh"
            ? "缺少 Worker 参数，无法连接终端。"
            : "Missing worker parameter, cannot open the terminal."}
        </div>
      );
    }
    return (
      <TerminalPage
        workerCRName={workerCRName}
        workerName={workerCRName}
        jobName={jobName}
        workerStatus={workerStatus}
        lang={lang}
      />
    );
  }

  if (tenant.loading && !(page === "users" && sub === "account" && tenant.me)) {
    return (
      <main className="page-content" role="status">
        {lang === "zh" ? "正在加载账号…" : "Loading account…"}
      </main>
    );
  }

  const signOut = () => {
    clearAuthSession();
    clearCurrentTenant();
    setUserName("user");
    setUserLoggedIn(false);
  };

  if (tenant.error && !tenantRequired) {
    return (
      <main className={`page-content theme-${theme}`}>
        <TenantNotice
          copy={c}
          kind={
            tenant.error.kind === "other"
              ? "service-unavailable"
              : tenant.error.kind
          }
          message={tenant.errorText}
          onRetry={tenant.reload}
        />
        <button type="button" className="secondary-button" onClick={signOut}>
          {lang === "zh" ? "退出登录" : "Sign out"}
        </button>
      </main>
    );
  }

  const currentSection = navItems
    .find((item) => item.id === page)
    ?.children?.find((child) => child.section === sub);

  return (
    <div
      className={
        "app-shell theme-" + theme + (collapsed ? " sidebar-collapsed" : "")
      }
    >
      <aside className="sidebar">
        <Logo lang={lang} />
        <nav>
          <span className="nav-label">{c.nav.workspace}</span>
          {navItems
            .filter((item) => item.id !== "users" || tenant.enabled)
            .map((item) => {
              if (item.id === "image-registries" && !showRegistry) return null;
              const Icon = item.icon;
              const children = item.children?.filter(
                (child) => !child.capability || tenant.allow(child.capability),
              );
              const isParent = !!children?.length;
              const itemLabel = c.nav[item.id];
              const isActive =
                page === item.id ||
                (item.id === "storageClass" && page === "files");
              const expanded = isParent && isActive && !groupCollapsed;

              return (
                <div key={item.id} className={isParent ? "nav-parent" : ""}>
                  <button
                    aria-label={itemLabel}
                    title={itemLabel}
                    aria-expanded={isParent ? expanded : undefined}
                    className={
                      isParent
                        ? `nav-parent-btn${isActive ? " nav-parent-expanded" : ""}`
                        : isActive
                          ? "active"
                          : ""
                    }
                    onClick={() => {
                      if (isParent && isActive)
                        setGroupCollapsed(!groupCollapsed);
                      else navigate(item.id, children?.[0]?.section);
                    }}
                  >
                    <Icon size={18} />
                    <span>{itemLabel}</span>
                  </button>
                  {expanded && (
                    <div className="nav-children">
                      {children.map((child) => {
                        const ChildIcon = child.icon;
                        const active = sub === child.section;
                        return (
                          <a
                            key={child.section}
                            href={`/${item.id}/${child.section}`}
                            aria-label={c.nav[child.label]}
                            title={c.nav[child.label]}
                            aria-current={active ? "page" : undefined}
                            className={active ? "active" : undefined}
                            onClick={(event) => {
                              if (
                                event.button !== 0 ||
                                event.ctrlKey ||
                                event.metaKey ||
                                event.shiftKey ||
                                event.altKey
                              )
                                return;
                              event.preventDefault();
                              if (!active) navigate(item.id, child.section);
                            }}
                          >
                            <ChildIcon size={16} />
                            <span>{c.nav[child.label]}</span>
                          </a>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
        </nav>
        <div className="sidebar-bottom">
          {isMockMode && (
            <div className="environment-card">
              <span>
                <CloudCog size={16} />
              </span>
              <div>
                <small>{c.common.env}</small>
                <strong>
                  {lang === "zh" ? "Mock 环境" : "Mock environment"}
                </strong>
                <b className="env-meta">{c.common.envMeta}</b>
              </div>
              <i />
            </div>
          )}
          <button onClick={() => setCollapsed(!collapsed)}>
            <CircleDot size={17} />
            <span>{c.common.collapse}</span>
          </button>
        </div>
      </aside>
      <main className="main-area" key={tenant.tenantID}>
        <Header
          title={c.nav[currentSection?.label ?? page]}
          lang={lang}
          theme={theme}
          copy={c}
          onLangChange={setLang}
          onThemeChange={setTheme}
          showMockEnvironment={isMockMode}
          userName={tenantAccountName(tenant.me, membership) || userName}
          onCreate={() => setCreateOpen(true)}
          userRoleLabel={membership && membershipRoleLabel(membership, c)}
          onOpenAccount={
            tenant.enabled ? () => navigate("users", "account") : undefined
          }
          onOpenAccess={
            tenant.enabled && tenant.allow("member.read")
              ? () => navigate("users", "access")
              : undefined
          }
          onLogout={signOut}
        />
        {jobSubmitNotice && (
          <div
            className="job-action-notice app-job-submit-notice"
            role="status"
          >
            <Check size={16} />
            <span>{jobSubmitNotice}</span>
            <button
              type="button"
              onClick={() => setJobSubmitNotice("")}
              aria-label={lang === "zh" ? "关闭提示" : "Dismiss notification"}
            >
              ×
            </button>
          </div>
        )}
        {page === "overview" && (
          <Overview navigate={navigate} copy={c} isMockMode={isMockMode} />
        )}{" "}
        {page === "clusters-management" && (
          <ClusterManagementPage
            copy={c}
            workerOnly
            selectedClusterID={sub}
            onSelectCluster={(id?: string) =>
              navigate("clusters-management", id, { replace: !id })
            }
            onSelectNode={(name: string, namespace?: string) =>
              navigate("clusters-nodes", `${namespace ?? ""}/${name}`)
            }
          />
        )}{" "}
        {page === "clusters-nodes" && (
          <ClustersPage
            subjectID={tenant.me?.id}
            copy={c}
            initialView="nodes"
            selectedNodeName={sub}
            onNavigate={(name?: string) =>
              navigate("clusters-nodes", name, { replace: !name })
            }
            onTaskNavigate={(name: string) => navigate("jobs", name)}
          />
        )}{" "}
        {page === "jobs" && (
          <JobsPage
            canReadMembers={tenant.enabled && tenant.allow("member.read")}
            subjectID={tenant.me?.id}
            copy={c}
            isMockMode={isMockMode}
            selectedName={sub}
            onSelect={(name?: string) =>
              navigate("jobs", name, { replace: !name })
            }
            onSelectNode={(name: string) => navigate("clusters-nodes", name)}
            onSelectCluster={(id: string) =>
              navigate("clusters-management", id)
            }
            onCreate={() => {
              setCloneJob(null);
              setEditJob(null);
              setRestartAfterEdit(false);
              setCreateOpen(true);
            }}
            onClone={(job) => {
              setCloneJob(jobForClone(job, tenant.me?.id));
              setEditJob(null);
              setRestartAfterEdit(false);
              setCreateOpen(true);
            }}
            onEditAndRestart={(job) => {
              setEditJob(job);
              setCloneJob(null);
              setRestartAfterEdit(true);
              setCreateOpen(true);
            }}
          />
        )}{" "}
        {page === "storageClass" && (
          <StorageClassesPage
            copy={c}
            selectedName={sub === "create" ? undefined : sub}
            onSelect={(name?: string) =>
              navigate("storageClass", name, { replace: !name })
            }
            onCreate={() => setStorageCreateOpen(true)}
            onBrowseFiles={(storageClass) => navigate("files", storageClass)}
            refreshKey={storageRefreshKey}
          />
        )}
        {page === "files" && (
          <StorageClassFilesPage
            copy={c}
            sub={sub}
            onBack={() =>
              navigate("storageClass", undefined, { replace: true })
            }
          />
        )}
        {page === "image-registries" &&
          (showRegistry ? (
            <ImageRegistriesPage
              key={tenant.tenantID}
              tenants={tenant.tenants}
              copy={c}
              canWrite={
                tenant.me?.registrySelfServiceWrite === true &&
                tenant.allow("resource.write")
              }
              selectedID={sub || undefined}
              onSelect={(id) => navigate("image-registries", id)}
            />
          ) : (
            <p role="status">{c.tenant.notConfigured}</p>
          ))}
        {page === "ssh-keys" && <SSHKeysPage copy={c} />}
        {page === "users" && (
          <UsersPage copy={c} tenant={tenant} section={sub} />
        )}
        {page === "no-tenant" && <NoTenantPage copy={c} />}
        <PlatformFooter />
      </main>
      {createOpen && (
        <CreateJobModal
          onClose={() => {
            setCreateOpen(false);
            setCloneJob(null);
            setEditJob(null);
            setRestartAfterEdit(false);
          }}
          onSuccess={(message, jobName) => {
            setCreateOpen(false);
            setCloneJob(null);
            setEditJob(null);
            setRestartAfterEdit(false);
            setJobSubmitNotice(message);
            navigate("jobs", jobName, { replace: true });
          }}
          copy={c}
          cloneJob={cloneJob}
          editJob={editJob}
          restartAfterSave={restartAfterEdit}
        />
      )}
      {storageCreateOpen && (
        <StorageClassCreatePage
          copy={c}
          onCreated={() => setStorageRefreshKey((key) => key + 1)}
          onBack={() => {
            setStorageCreateOpen(false);
            if (sub === "create") navigate("storageClass");
          }}
        />
      )}
    </div>
  );
}
