import type { Copy } from "../i18n";
import type { TenantSession } from "../useTenantSession";
import { AccountPage } from "./Account";
import { TenantMembersPage } from "./Tenant";

export function UsersPage({
  copy: c,
  tenant,
  section,
}: {
  copy: Copy;
  tenant: TenantSession;
  section: string;
}) {
  if (!tenant.enabled) {
    return (
      <section className="page-content" role="status">
        {c.tenant.notConfigured}
      </section>
    );
  }
  const props = {
    copy: c,
    tenantID: tenant.tenantID,
    epoch: tenant.epoch,
    tenants: tenant.tenants,
    capabilities: tenant.capabilities,
    suspended: tenant.suspended,
    me: tenant.me,
  };

  return (
    <section className="page-content resource-page">
      {section === "account" ? (
        <AccountPage {...props} onChanged={tenant.reload} />
      ) : section === "access" && tenant.allow("member.read") ? (
        <TenantMembersPage {...props} onRetry={tenant.reload} />
      ) : (
        <p role="status">{c.tenant.unavailableSection}</p>
      )}
    </section>
  );
}
