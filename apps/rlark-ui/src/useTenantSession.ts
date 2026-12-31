// Tenant session wiring for the user console. It owns the single
// `GET /api/v1/users/me` call, the selected tenant, and the epoch that lets
// views discard responses belonging to a superseded selection.
//
// Tenancy is optional: when the Gateway answers `NOT_CONFIGURED` the console
// must behave exactly like a single-tenant deployment, so `enabled` stays
// false and every capability gate opens.
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError,
  LOGIN_TENANT_HINT_KEY,
  currentTenantEpoch,
  errorMessage,
  readCurrentTenant,
  TENANT_CHANGED_EVENT,
  writeCurrentTenant,
} from "./api";
import { currentUserApi } from "./backend";
import {
  can,
  capabilitiesOf,
  classifyTenantError,
  pickCurrentTenant,
  shouldRenderTenantSwitcher,
  type ClassifiedError,
  type CurrentUser,
  type TenantCapability,
  type UserTenant,
} from "./utils/tenant";

export interface TenantSession {
  /** False when the deployment does not expose tenancy at all. */
  enabled: boolean;
  loading: boolean;
  me: CurrentUser | null;
  tenants: UserTenant[];
  tenantID: string;
  epoch: number;
  capabilities: string[];
  /** True when the selected tenant is suspended, i.e. read-only. */
  suspended: boolean;
  /** True when tenancy is active but the caller has no tenant to work in. */
  needsTenant: boolean;
  error: ClassifiedError | null;
  errorText: string;
  showSwitcher: boolean;
  allow(capability: TenantCapability): boolean;
  selectTenant(tenantID: string): void;
  reload(): void;
}

export function useTenantSession(loggedIn = true): TenantSession {
  const [sessionLoaded, setSessionLoaded] = useState(false);
  const [me, setMe] = useState<CurrentUser | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [loading, setLoading] = useState(loggedIn);
  const [error, setError] = useState<ClassifiedError | null>(null);
  const [errorText, setErrorText] = useState("");
  const [tenantID, setTenantID] = useState(() => readCurrentTenant());
  const [epoch, setEpoch] = useState(() => currentTenantEpoch());
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    if (!loggedIn) {
      // Signed-out consoles must not probe /users/me or keep a tenant
      // selection; the tenant layer stays dormant until sign-in.
      setMe(null);
      setEnabled(false);
      setSessionLoaded(false);
      setLoading(false);
      setError(null);
      setErrorText("");
      setTenantID("");
      return;
    }
    const controller = new AbortController();
    let active = true;
    setLoading(true);
    currentUserApi
      .me(controller.signal)
      .then((user) => {
        if (!active) return;
        setMe(user);
        setEnabled(true);
        setError(null);
        setErrorText("");
        // Keep a still-accessible selection, otherwise let the server decide.
        const next = pickCurrentTenant(
          user,
          readCurrentTenant(),
          sessionStorage.getItem(LOGIN_TENANT_HINT_KEY) || "",
        );
        sessionStorage.removeItem(LOGIN_TENANT_HINT_KEY);
        if (next !== readCurrentTenant()) setEpoch(writeCurrentTenant(next));
        setTenantID(next);
      })
      .catch((err: unknown) => {
        if (!active || controller.signal.aborted) return;
        const classified =
          err instanceof ApiError
            ? classifyTenantError(err.status, err.body)
            : classifyTenantError(503, null);
        if (classified.kind === "not-configured") {
          // Single-tenant deployment: no tenant UI, no capability gating.
          setEnabled(false);
          setMe(null);
          setError(null);
          setErrorText("");
          return;
        }
        setEnabled(true);
        setMe(null);
        setError(classified);
        setErrorText(
          err instanceof ApiError ? errorMessage(err.body) || err.message : "",
        );
      })
      .finally(() => {
        if (active) {
          setLoading(false);
          setSessionLoaded(true);
        }
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [reloadKey, loggedIn]);

  useEffect(() => {
    const onTenantChanged = () => {
      setTenantID(readCurrentTenant());
      setEpoch(currentTenantEpoch());
    };
    window.addEventListener(TENANT_CHANGED_EVENT, onTenantChanged);
    return () =>
      window.removeEventListener(TENANT_CHANGED_EVENT, onTenantChanged);
  }, []);

  const tenants = useMemo(() => me?.tenants ?? [], [me]);
  const capabilities = useMemo(
    () => capabilitiesOf(me, tenantID),
    [me, tenantID],
  );
  const selectTenant = useCallback((next: string) => {
    setEpoch(writeCurrentTenant(next));
    setTenantID(next);
  }, []);

  const reload = useCallback(() => setReloadKey((key) => key + 1), []);

  const ready = loggedIn && sessionLoaded && !loading && !error;
  const allow = useCallback(
    (capability: TenantCapability) =>
      ready && (!enabled || can(capabilities, capability)),
    [ready, enabled, capabilities],
  );

  return {
    enabled,
    loading: loggedIn && (loading || !sessionLoaded),
    me,
    tenants,
    tenantID,
    epoch,
    capabilities,
    suspended: error?.kind === "tenant-suspended",
    needsTenant: ready && enabled && tenants.length === 0,
    error,
    errorText,
    showSwitcher: enabled && shouldRenderTenantSwitcher(tenants),
    allow,
    selectTenant,
    reload,
  };
}

/** Display label for a tenant entry, falling back to its stable ID. */
export function tenantLabel(tenant: UserTenant | undefined, id: string) {
  return tenant?.displayName || tenant?.id || id;
}
