// Tenant switcher. Rendered only when the signed-in user can actually reach
// more than one tenant, so single-tenant deployments see no new control.
export function TenantSwitcher({
  copy: c,
  tenants,
  tenantID,
  onSelect,
}: {
  copy: Copy;
  tenants: UserTenant[];
  tenantID: string;
  onSelect: (tenantID: string) => void;
}) {
  if (!shouldRenderTenantSwitcher(tenants)) return null;
  const selected = tenants.find((entry) => entry.id === tenantID);
  const selection = selected?.displayName || tenantID;
  return (
    <label
      className="tenant-switcher"
      title={
        selection
          ? `${c.tenant.switcherLabel} · ${selection}`
          : c.tenant.switcherHint
      }
    >
      <Building2 size={17} aria-hidden="true" />
      <span className="tenant-switcher-label">{c.tenant.switcherLabel}</span>
      <select
        aria-label={c.tenant.switcherLabel}
        value={tenantID}
        onChange={(event) => onSelect(event.target.value)}
      >
        {!tenantID && <option value="">—</option>}
        {tenants.map((tenant) => (
          <option key={tenant.id} value={tenant.id}>
            {tenant.displayName || tenant.id}
          </option>
        ))}
      </select>
    </label>
  );
}

// A suspended tenant stays readable, so the banner explains why every write
// control is disabled instead of letting requests fail one by one.
export function TenantNotice({
  copy: c,
  kind,
  message,
  onRetry,
}: {
  copy: Copy;
  kind: TenantErrorKind | "suspended";
  message?: string;
  onRetry?: () => void;
}) {
  const text =
    kind === "suspended" || kind === "tenant-suspended"
      ? c.tenant.readOnlyBanner
      : kind === "tenant-unavailable"
        ? c.tenant.unavailableBanner
        : kind === "tenant-required"
          ? c.tenant.requiredBanner
          : kind === "not-configured"
            ? c.tenant.notConfigured
            : kind === "service-unavailable"
              ? c.tenant.serviceUnavailable
              : kind === "conflict"
                ? c.tenant.conflict
                : kind === "not-found"
                  ? c.tenant.notFound
                  : message || "";
  if (!text) return null;
  return (
    <div className="tenant-notice" role="status">
      <AlertTriangle size={16} />
      <span>{text}</span>
      {onRetry && (
        <button className="secondary-button" type="button" onClick={onRetry}>
          <RefreshCw size={15} aria-hidden="true" />
          {c.common.refresh}
        </button>
      )}
    </div>
  );
}

import { AlertTriangle, Building2, RefreshCw } from "lucide-react";
import type { Copy } from "../i18n";
import {
  shouldRenderTenantSwitcher,
  type TenantErrorKind,
  type UserTenant,
} from "../utils/tenant";
