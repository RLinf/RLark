import { useEffect, useState, type FormEvent } from "react";
import { ToolbarSearch } from "../components/ToolbarSearch";
import { Building2, Check, Copy as CopyIcon, Plus } from "lucide-react";
import { ApiError, errorMessage, errorReason } from "../api";
import { tenantsApi } from "../backend";
import { ModalDialog } from "../components/ModalDialog";
import { SortButton } from "../components/shared";
import type { Copy } from "../i18n";
import { AdminTenantDetail, TenantStatusBadge } from "./TenantDetail";
import { copyText } from "../utils/clipboard";
import { formatChinaDateTime } from "../utils/time";
import {
  validatePassword,
  validateUsername,
  type TenantSummary,
} from "../utils/tenant";

function message(err: unknown) {
  return err instanceof ApiError
    ? errorMessage(err.body) || err.message
    : String(err);
}

export function AdminTenantsPage({
  copy: c,
  selectedID,
  onSelect,
}: {
  copy: Copy;
  selectedID: string;
  onSelect: (id?: string) => void;
}) {
  const zh = c.nav.overview === "总览";
  const [descending, setDescending] = useState(true);
  const [items, setItems] = useState<TenantSummary[]>([]);
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [revision, setRevision] = useState(0);
  const [copiedID, setCopiedID] = useState("");
  const [dialog, setDialog] = useState(false);
  const [description, setDescription] = useState("");
  const [nameError, setNameError] = useState<{
    field: "displayName" | "owner";
    message: "tenantNameRule" | "usernameRule" | "nameTaken" | "ownerNameTaken";
  } | null>(null);
  const [dialogError, setDialogError] = useState("");
  const [pending, setPending] = useState(false);

  useEffect(() => {
    if (selectedID) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    const timer = window.setTimeout(async () => {
      try {
        const response = await tenantsApi.list(
          query || undefined,
          controller.signal,
        );
        if (!controller.signal.aborted) setItems(response.items ?? []);
      } catch (err) {
        if (!controller.signal.aborted) setError(message(err));
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    }, 250);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [query, revision, selectedID]);

  useEffect(() => {
    if (!copiedID) return;
    const timer = window.setTimeout(() => setCopiedID(""), 2000);
    return () => window.clearTimeout(timer);
  }, [copiedID]);

  function open() {
    setDescription("");
    setNameError(null);
    setDialogError("");
    setDialog(true);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!dialog || pending) return;
    setDialogError("");
    setNameError(null);
    const form = new FormData(event.currentTarget);
    const value = (name: string) => String(form.get(name) ?? "");
    setPending(true);
    try {
      const displayName = value("displayName").trim();
      const owner = value("owner").trim();
      const password = value("password");
      if (!validateUsername(displayName)) {
        setNameError({ field: "displayName", message: "tenantNameRule" });
        return;
      }
      if (!validateUsername(owner)) {
        setNameError({ field: "owner", message: "usernameRule" });
        return;
      }
      if (!validatePassword(password)) {
        setDialogError(c.tenant.passwordRule);
        return;
      }
      await tenantsApi.create(
        displayName,
        owner,
        value("description").trim() || undefined,
        password,
      );
      setDialog(false);
      setRevision((n) => n + 1);
    } catch (err) {
      const reason =
        err instanceof ApiError && err.status === 409
          ? errorReason(err.body)
          : "";
      if (reason === "tenant_name_taken") {
        setNameError({ field: "displayName", message: "nameTaken" });
      } else if (reason === "username_taken") {
        setNameError({ field: "owner", message: "ownerNameTaken" });
      } else {
        setDialogError(message(err));
      }
    } finally {
      setPending(false);
    }
  }

  if (selectedID)
    return (
      <AdminTenantDetail
        key={selectedID}
        copy={c}
        tenantID={selectedID}
        onBack={() => onSelect()}
      />
    );

  const sorted = [...items].sort((a, b) => {
    const diff =
      (Date.parse(b.createdAt || "") || 0) -
      (Date.parse(a.createdAt || "") || 0);
    return (descending ? diff : -diff) || a.id.localeCompare(b.id);
  });
  const initialPassword = zh
    ? "新账号初始密码"
    : "Initial password for a new account";
  return (
    <section className="page-content resource-page admin-tenants-page">
      <div className="section-heading">
        <h2>{c.tenant.tenantsTitle}</h2>
        <button type="button" className="primary-button" onClick={open}>
          <Plus size={16} aria-hidden="true" />
          {c.tenant.createTenant}
        </button>
      </div>
      <div className="page-toolbar">
        <ToolbarSearch
          placeholder={c.tenant.searchTenant}
          value={query}
          onChange={setQuery}
        />
        {!loading && !error && (
          <small aria-live="polite">
            {items.length} {c.common.results}
          </small>
        )}
      </div>
      {error && (
        <p className="cert-error" role="alert">
          {error}
        </p>
      )}
      <div className="table-panel admin-tenant-list" aria-busy={loading}>
        <table aria-label={c.tenant.tenantsTitle}>
          <thead>
            <tr>
              <th scope="col">{c.tenant.tenantId}</th>
              <th scope="col">{c.tenant.tenantName}</th>
              <th scope="col">{c.tenant.ownerUsername}</th>
              <th
                scope="col"
                aria-sort={descending ? "descending" : "ascending"}
              >
                <SortButton
                  label={c.tenant.createdAt}
                  active
                  direction={descending ? "desc" : "asc"}
                  onClick={() => setDescending(!descending)}
                />
              </th>
              <th scope="col">{c.tenant.status}</th>
              <th scope="col" className="table-actions-col">
                {c.common.actions}
              </th>
            </tr>
          </thead>
          <tbody>
            {!loading &&
              !error &&
              sorted.map((tenant) => (
                <tr key={tenant.id}>
                  <td>
                    <div className="admin-tenant-id">
                      <button
                        type="button"
                        className="plain-button"
                        onClick={() => onSelect(tenant.id)}
                      >
                        <code>{tenant.id}</code>
                      </button>
                      <button
                        type="button"
                        className="icon-button"
                        title={c.tenant.copyId}
                        aria-label={`${c.tenant.copyId} ${tenant.id}`}
                        onClick={async () => {
                          if (await copyText(tenant.id)) setCopiedID(tenant.id);
                        }}
                      >
                        {copiedID === tenant.id ? (
                          <Check size={13} />
                        ) : (
                          <CopyIcon size={13} />
                        )}
                      </button>
                    </div>
                  </td>
                  <td>
                    <strong className="admin-tenant-name">
                      {tenant.displayName || "—"}
                    </strong>
                  </td>
                  <td>{tenant.ownerUsername || "—"}</td>
                  <td>{formatChinaDateTime(tenant.createdAt)}</td>
                  <td>
                    <TenantStatusBadge status={tenant.status} zh={zh} />
                  </td>
                  <td className="table-actions-col">
                    <div className="row-actions">
                      <button
                        type="button"
                        className="table-action-button"
                        onClick={() => onSelect(tenant.id)}
                      >
                        {c.common.details}
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
          </tbody>
        </table>
        {loading && (
          <p className="admin-tenant-empty" role="status">
            {zh ? "加载中…" : "Loading…"}
          </p>
        )}
        {!loading && !error && !items.length && (
          <div className="table-empty-state" role="status">
            <span>
              <Building2 size={21} />
            </span>
            <strong>
              {query
                ? zh
                  ? "没有匹配的租户"
                  : "No matching tenants"
                : c.tenant.noTenants}
            </strong>
          </div>
        )}
      </div>
      <span className="sr-only" role="status">
        {copiedID && c.tenant.copied}
      </span>
      {dialog && (
        <ModalDialog
          title={c.tenant.createTenant}
          pending={pending}
          closeLabel={c.tenant.cancel}
          onClose={() => setDialog(false)}
          className="admin-tenant-modal"
          actions={
            <>
              <button
                type="button"
                className="secondary-button"
                disabled={pending}
                onClick={() => setDialog(false)}
              >
                {c.tenant.cancel}
              </button>
              <button
                type="submit"
                form="admin-tenant-form"
                className="primary-button"
                disabled={pending}
              >
                {c.tenant.createTenant}
              </button>
            </>
          }
        >
          <form
            id="admin-tenant-form"
            className="cert-form admin-tenant-form"
            aria-busy={pending}
            onSubmit={submit}
          >
            <label>
              {c.tenant.tenantName}
              <input
                name="displayName"
                placeholder={c.tenant.tenantNamePlaceholder}
                aria-describedby={
                  nameError?.field === "displayName"
                    ? "tenant-name-error tenant-name-hint"
                    : "tenant-name-hint"
                }
                aria-invalid={nameError?.field === "displayName" || undefined}
                onChange={() => {
                  if (nameError?.field === "displayName") setNameError(null);
                }}
                required
                autoComplete="off"
                maxLength={31}
                data-modal-initial-focus
              />
              <small id="tenant-name-hint">{c.tenant.nameFormat}</small>
              {nameError?.field === "displayName" && (
                <small
                  id="tenant-name-error"
                  role="alert"
                  className="cert-error"
                >
                  {c.tenant[nameError.message]}
                </small>
              )}
            </label>
            <label>
              {c.tenant.ownerUsername}
              <input
                name="owner"
                required
                autoComplete="off"
                maxLength={31}
                placeholder={c.tenant.ownerPlaceholder}
                aria-describedby={
                  nameError?.field === "owner"
                    ? "tenant-owner-error tenant-owner-hint"
                    : "tenant-owner-hint"
                }
                aria-invalid={nameError?.field === "owner" || undefined}
                onChange={() => {
                  if (nameError?.field === "owner") setNameError(null);
                }}
              />
              <small id="tenant-owner-hint">
                {c.tenant.nameFormat} {c.tenant.firstAdministratorHint}
              </small>
              {nameError?.field === "owner" && (
                <small
                  id="tenant-owner-error"
                  role="alert"
                  className="cert-error"
                >
                  {c.tenant[nameError.message]}
                </small>
              )}
            </label>
            <label>
              {initialPassword}
              <input
                type="password"
                required
                name="password"
                autoComplete="new-password"
                placeholder={c.tenant.initialPasswordPlaceholder}
                aria-describedby="tenant-password-hint"
              />
              <small id="tenant-password-hint">{c.tenant.passwordRule}</small>
            </label>
            <label>
              {c.tenant.description}
              <textarea
                name="description"
                rows={2}
                maxLength={200}
                placeholder={c.tenant.descriptionPlaceholder}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                aria-describedby="tenant-description-count"
              />
              <small id="tenant-description-count">
                {description.length} / 200
              </small>
            </label>
            {dialogError && (
              <p role="alert" className="cert-error">
                {dialogError}
              </p>
            )}
          </form>
        </ModalDialog>
      )}
    </section>
  );
}
