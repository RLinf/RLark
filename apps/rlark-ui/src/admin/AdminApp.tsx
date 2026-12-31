import { AdminTenantFilter } from "../components/AdminTenantFilter";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  AlertCircle,
  ArrowRight,
  CircleDot,
  CloudCog,
  Eye,
  EyeOff,
} from "lucide-react";
import { type Copy, type Lang, type Theme, copy } from "../i18n";
import { adminNavItems } from "../constants";
import { ApiPage } from "../pages/Api";
import { DomainsPage } from "../pages/Domains";
import { ClusterManagementPage } from "../pages/ClusterManagement";
import {
  StorageClassesPage,
  StorageClassCreatePage,
  StorageClassFilesPage,
} from "../pages/Storage";
import { canLeaveEnrollment } from "../utils/enrollmentNavigation";
import { AddonsPage } from "./Addons";
import { UpgradeJobsPage } from "./UpgradeJobs";
import { AdminPage } from "./AdminPage";
import { AdminDashboard } from "./AdminDashboard";
import { Header, Logo, PlatformFooter } from "../components/shared";
import { useBackendMode, usePersistentState } from "../hooks";
import { SSHKeysPage } from "../pages/SSHKeys";
import { AdminTenantsPage } from "./Tenants";
import { ImageRegistriesPage } from "../pages/ImageRegistries";
import { SystemConfigPage } from "../pages/SystemConfig";
import { JobsPage } from "../pages/Jobs";
import { parseAdminRoute } from "../utils/route";
import {
  clearAuthSession,
  readCurrentTenant,
  writeCurrentTenant,
  hasAuthSession,
  storeAuthSession,
  UNAUTHORIZED_EVENT,
} from "../api";
import type { TenantSummary } from "../utils/tenant";
import { authApi, tenantsApi } from "../backend";

export function AdminLogin({
  lang,
  theme,
  onLogin,
}: {
  copy: Copy;
  lang: Lang;
  onLangChange: (l: Lang) => void;
  theme: Theme;
  onThemeChange: (t: Theme) => void;
  onLogin: (username: string) => void;
}) {
  const zh = lang === "zh";
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!error) return;
    const timer = window.setTimeout(() => setError(""), 4000);
    return () => window.clearTimeout(timer);
  }, [error]);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password.trim()) {
      setError(zh ? "请输入账号和密码" : "Please enter username and password");
      return;
    }
    setLoading(true);
    setError("");
    authApi
      .login(username.trim(), password)
      .then((result) => {
        if (!result.token || !result.role) {
          throw new Error(zh ? "登录响应无效" : "Invalid login response");
        }
        if (result.role === "user") {
          throw new Error(
            zh
              ? "这是租户用户账号，请从用户平台登录"
              : "This is a tenant user account. Sign in to the platform console.",
          );
        }
        if (result.role !== "admin") {
          throw new Error(
            zh ? "该账号没有管理员权限" : "Administrator access required",
          );
        }
        writeCurrentTenant("");
        storeAuthSession(result.token, result.role);
        sessionStorage.setItem("rlark-admin-auth", "1");
        sessionStorage.setItem("rlark-admin-user-name", username.trim());
        onLogin(username.trim());
      })
      .catch((err) => {
        setError(
          err.status === 401
            ? zh
              ? "账号或密码错误"
              : "Invalid credentials"
            : err.message,
        );
        setLoading(false);
      });
  };

  return (
    <div className={"admin-login-page theme-" + theme}>
      <div className="admin-login-body">
        <div className="admin-login-panel">
          <form
            className="admin-login-card admin-login-card-management"
            onSubmit={handleSubmit}
          >
            <div className="user-login-brand admin-login-card-brand">
              <img
                src={`/rlark-logo-${lang}-light.png`}
                alt="RLark"
                className="user-login-brand-logo brand-logo-light"
              />
              <img
                src={`/rlark-logo-${lang}-dark.svg`}
                alt="RLark"
                className="user-login-brand-logo brand-logo-dark"
              />
              <span className="admin-login-badge">ADMIN</span>
            </div>
            <div className="user-login-heading">
              <h2>{zh ? "管理后台登录" : "Admin Login"}</h2>
              <p className="muted">
                {zh
                  ? "请输入后台管理员账号和密码"
                  : "Enter your platform administrator credentials"}
              </p>
            </div>
            <div className="admin-login-field">
              <label>{zh ? "账号" : "Username"}</label>
              <input
                type="text"
                value={username}
                onChange={(e) => {
                  setUsername(e.target.value);
                  setError("");
                }}
                placeholder="admin"
                autoComplete="username"
              />
            </div>
            <div className="admin-login-field">
              <label>{zh ? "密码" : "Password"}</label>
              <div className="admin-login-password">
                <input
                  type={showPassword ? "text" : "password"}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value);
                    setError("");
                  }}
                  placeholder={zh ? "请输入密码" : "Enter password"}
                  autoComplete="current-password"
                />
                <button
                  type="button"
                  className="admin-login-password-toggle"
                  aria-label={
                    showPassword
                      ? zh
                        ? "隐藏密码"
                        : "Hide password"
                      : zh
                        ? "显示密码"
                        : "Show password"
                  }
                  aria-pressed={showPassword}
                  onClick={() => setShowPassword((visible) => !visible)}
                >
                  {showPassword ? <EyeOff size={18} /> : <Eye size={18} />}
                </button>
              </div>
            </div>
            {error && (
              <div
                className="login-inline-error"
                role="alert"
                aria-live="assertive"
              >
                <AlertCircle size={14} />
                <span>{error}</span>
              </div>
            )}
            <button
              type="submit"
              className="primary-button admin-login-btn"
              disabled={loading}
            >
              <span>
                {loading
                  ? zh
                    ? "登录中…"
                    : "Signing in…"
                  : zh
                    ? "登录"
                    : "Sign In"}
              </span>
              {!loading && <ArrowRight size={16} />}
            </button>
            <a className="admin-login-back" href="/">
              <ArrowRight size={13} />
              {zh ? "返回前台" : "Back to Console"}
            </a>
          </form>
        </div>
      </div>
    </div>
  );
}

export function AdminApp() {
  const [lang, setLang] = usePersistentState<Lang>("rlark-language", "zh");
  const [theme, setTheme] = usePersistentState<Theme>("rlark-theme", "light");
  const { isMockMode } = useBackendMode();
  const [loggedIn, setLoggedIn] = useState(
    () =>
      (import.meta.env.DEV && isMockMode) ||
      (typeof sessionStorage !== "undefined" && hasAuthSession("admin")),
  );
  const [userName, setUserName] = useState(
    () => sessionStorage.getItem("rlark-admin-user-name") || "admin",
  );
  const [collapsed, setCollapsed] = usePersistentState(
    "rlark-sidebar-collapsed",
    false,
  );
  const [storageRefreshKey, setStorageRefreshKey] = useState(0);
  const initialRoute = parseAdminRoute();
  const [adminPage, setAdminPage] = useState(initialRoute.page);
  const [adminSub, setAdminSub] = useState(initialRoute.sub);
  const historyPosition = useRef(0);
  const currentPath = useRef(window.location.pathname);
  const restoringHistory = useRef(false);
  const c = copy[lang];
  const zh = lang === "zh";

  const resourcePage = [
    "image-registries",
    "storageClass",
    "files",
    "domains",
  ].includes(adminPage);
  const [resourceTenant, setResourceTenant] = useState(readCurrentTenant);
  const [tenants, setTenants] = useState<TenantSummary[]>([]);
  const [tenantError, setTenantError] = useState("");
  useEffect(() => {
    if (!loggedIn || !resourcePage) return;
    const controller = new AbortController();
    tenantsApi
      .list(undefined, controller.signal)
      .then((response) => {
        if (controller.signal.aborted) return;
        setTenants(response.items || []);
        setTenantError("");
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setTenantError(String(err));
      });
    return () => controller.abort();
  }, [loggedIn, resourcePage]);

  const adminPageTitle = useMemo(() => {
    const item = adminNavItems
      .flatMap((navItem) => [navItem, ...(navItem.children ?? [])])
      .find((navItem) => navItem.id === adminPage);
    return item ? (zh ? item.zh : item.en) : "";
  }, [adminPage, zh]);

  const navigate = (id: string, sub?: string) => {
    if (!canLeaveEnrollment()) return;
    if (id === "create-cluster") {
      id = "clusters-list";
      sub = "_create";
    }
    if (
      !["image-registries", "storageClass", "files", "domains"].includes(id)
    ) {
      writeCurrentTenant("");
      setResourceTenant("");
    }
    setAdminPage(id);
    setAdminSub(sub ?? "");
    let path = id === "dashboard" && !sub ? "/admin" : `/admin/${id}`;
    if (sub) path += "/" + encodeURIComponent(sub);
    historyPosition.current += 1;
    currentPath.current = path;
    window.history.pushState(
      { rlarkAdminPosition: historyPosition.current },
      "",
      path,
    );
  };

  useEffect(() => {
    window.history.replaceState(
      { ...window.history.state, rlarkAdminPosition: 0 },
      "",
    );
    const onPop = () => {
      if (restoringHistory.current) {
        restoringHistory.current = false;
        return;
      }
      const position = window.history.state?.rlarkAdminPosition;
      if (!canLeaveEnrollment()) {
        if (
          typeof position === "number" &&
          position !== historyPosition.current
        ) {
          restoringHistory.current = true;
          window.history.go(historyPosition.current - position);
        } else {
          window.history.pushState(
            { rlarkAdminPosition: historyPosition.current },
            "",
            currentPath.current,
          );
        }
        return;
      }
      historyPosition.current = typeof position === "number" ? position : 0;
      currentPath.current = window.location.pathname;
      const route = parseAdminRoute();
      if (
        !["image-registries", "storageClass", "files", "domains"].includes(
          route.page,
        )
      ) {
        writeCurrentTenant("");
        setResourceTenant("");
      }
      setAdminPage(route.page);
      setAdminSub(route.sub);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  useEffect(() => {
    const onUnauthorized = () => setLoggedIn(false);
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);
  if (!loggedIn) {
    return (
      <AdminLogin
        copy={c}
        lang={lang}
        onLangChange={setLang}
        theme={theme}
        onThemeChange={setTheme}
        onLogin={(name) => {
          setUserName(name);
          setLoggedIn(true);
        }}
      />
    );
  }

  return (
    <div
      className={
        "app-shell theme-" + theme + (collapsed ? " sidebar-collapsed" : "")
      }
    >
      <aside className="sidebar">
        <Logo lang={lang} />
        <nav>
          <span className="nav-label">{zh ? "管理后台" : "Admin"}</span>
          {adminNavItems.map((item) => {
            const Icon = item.icon;
            const itemLabel = zh ? item.zh : item.en;
            const isParent = item.children && item.children.length > 0;
            const isActive =
              adminPage === item.id ||
              (item.id === "storageClass" && adminPage === "files");
            const isChildActive = isParent
              ? item.children!.some((ch) => ch.id === adminPage)
              : false;
            const expanded = isParent && (isChildActive || isActive);
            return (
              <div key={item.id} className={isParent ? "nav-parent" : ""}>
                <button
                  aria-label={itemLabel}
                  title={itemLabel}
                  className={
                    (isParent
                      ? isChildActive
                        ? "nav-parent-expanded"
                        : isActive
                          ? "active"
                          : ""
                      : isActive
                        ? "active"
                        : "") + (isParent ? " nav-parent-btn" : "")
                  }
                  onClick={() =>
                    isParent
                      ? navigate(
                          item.id === "clusters"
                            ? "clusters-list"
                            : item.children![0].id,
                        )
                      : navigate(item.id)
                  }
                >
                  <Icon size={18} />
                  <span>{itemLabel}</span>
                </button>
                {isParent && expanded && (
                  <div className="nav-children">
                    {item.children!.map((ch) => {
                      const ChIcon = ch.icon;
                      const childLabel = zh ? ch.zh : ch.en;
                      return (
                        <button
                          key={ch.id}
                          aria-label={childLabel}
                          title={childLabel}
                          className={adminPage === ch.id ? "active" : ""}
                          onClick={() => navigate(ch.id)}
                        >
                          <ChIcon size={16} />
                          <span>{childLabel}</span>
                        </button>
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
                <strong>{zh ? "Mock 环境" : "Mock environment"}</strong>
                <b className="env-meta">ADMIN · Mock</b>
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
      <main className="main-area">
        <Header
          title={adminPageTitle}
          lang={lang}
          theme={theme}
          copy={c}
          onLangChange={setLang}
          onThemeChange={setTheme}
          showMockEnvironment={isMockMode}
          userName={userName}
          userRoleLabel={c.tenant.platformAdminRole}
          onCreate={() => navigate("create-cluster")}
          onLogout={() => {
            clearAuthSession();
            setLoggedIn(false);
          }}
          createLabel={zh ? "创建集群" : "Create Cluster"}
        />
        {resourcePage && (
          <div className="admin-resource-scope">
            <AdminTenantFilter
              tenants={tenants}
              value={resourceTenant}
              zh={zh}
              allTenants
              onChange={(id) => {
                writeCurrentTenant(id);
                setResourceTenant(id);
                navigate(adminPage === "files" ? "storageClass" : adminPage);
              }}
            />
            {tenantError && <span role="alert">{tenantError}</span>}
          </div>
        )}
        {adminPage === "dashboard" && (
          <AdminDashboard copy={c} onNavigate={navigate} />
        )}
        {adminPage === "clusters-nodes" && (
          <AdminPage
            copy={c}
            selectedNode={adminSub}
            onNavigate={(sub?: string) => navigate("clusters-nodes", sub)}
          />
        )}
        {adminPage === "clusters-list" && (
          <ClusterManagementPage
            copy={c}
            selectedClusterID={adminSub === "_create" ? undefined : adminSub}
            creating={adminSub === "_create"}
            onCancelCreate={() => navigate("clusters-list")}
            onSelectCluster={(id?: string) => navigate("clusters-list", id)}
            onSelectNode={(name: string, namespace?: string) =>
              navigate("clusters-nodes", `${namespace ?? ""}/${name}`)
            }
            adminMode
            onCreateCluster={() => navigate("clusters-list", "_create")}
          />
        )}
        {adminPage === "jobs" && (
          <JobsPage
            copy={c}
            isMockMode={isMockMode}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("jobs", name)}
            adminMode
          />
        )}
        {adminPage === "domains" && (
          <DomainsPage
            key={resourceTenant}
            copy={c}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("domains", name)}
          />
        )}
        {adminPage === "api" && <ApiPage copy={c} />}
        {adminPage === "addons" && <AddonsPage lang={lang} />}
        {adminPage === "upgrades" && (
          <UpgradeJobsPage
            lang={lang}
            copy={c}
            selectedJob={adminSub || undefined}
            onSelectJob={(name?: string) => navigate("upgrades", name)}
          />
        )}
        {adminPage === "config" && <SystemConfigPage copy={c} />}
        {adminPage === "storageClass" && adminSub === "create" && (
          <StorageClassCreatePage
            key={resourceTenant}
            copy={c}
            onCreated={() => setStorageRefreshKey((key) => key + 1)}
            onBack={() => navigate("storageClass")}
          />
        )}
        {adminPage === "storageClass" && adminSub !== "create" && (
          <StorageClassesPage
            key={resourceTenant}
            copy={c}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("storageClass", name)}
            onCreate={() => navigate("storageClass", "create")}
            onBrowseFiles={(storageClass) => navigate("files", storageClass)}
            refreshKey={storageRefreshKey}
          />
        )}
        {adminPage === "files" && (
          <StorageClassFilesPage
            key={resourceTenant}
            copy={c}
            sub={adminSub}
            onBack={() => navigate("storageClass")}
          />
        )}
        {adminPage === "image-registries" && (
          <ImageRegistriesPage
            canWrite={false}
            key={resourceTenant}
            tenants={tenants}
            copy={c}
            selectedID={adminSub || undefined}
            onSelect={(id?: string) => navigate("image-registries", id ?? "")}
          />
        )}
        {adminPage === "ssh-keys" && <SSHKeysPage copy={c} admin />}
        {adminPage === "tenants" && (
          <AdminTenantsPage
            copy={c}
            selectedID={adminSub}
            onSelect={(id) => navigate("tenants", id || "")}
          />
        )}
        <PlatformFooter />
      </main>
    </div>
  );
}
