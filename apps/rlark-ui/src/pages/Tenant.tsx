import { useCallback, useEffect, useState, type FormEvent } from "react";
import { ToolbarSearch } from "../components/ToolbarSearch";
import {
  Building2,
  KeyRound,
  ListFilter,
  RefreshCw,
  ShieldMinus,
  ShieldPlus,
  UserPlus,
  Users,
} from "lucide-react";
import { ApiError, errorMessage } from "../api";
import { currentUserApi, tenantsApi } from "../backend";
import { copy, type Copy } from "../i18n";
import { ModalDialog } from "../components/ModalDialog";
import { useConfirm } from "../components/ConfirmDialog";
import { formatChinaDateTime } from "../utils/time";
import { tenantRoleLabels } from "../utils/tenantRoleLabels";
import "../styles/tenant-user.css";
import { TenantNotice } from "../components/TenantSwitcher";
import {
  activeMember,
  can,
  classifyTenantError,
  isTenantAdmin,
  isStaleEpoch,
  memberCreationBlock,
  memberUsernameTaken,
  isReservedMemberName,
  rolesAfterAdminChange,
  validatePassword,
  validateUsername,
  type ClassifiedError,
  type CurrentUser,
  type TenantMember,
} from "../utils/tenant";

type TenantPageProps = {
  copy: Copy;
  tenantID: string;
  epoch: number;
  capabilities: string[];
  suspended: boolean;
  me?: CurrentUser | null;
  onRetry?: () => void;
};

const TENANT_MEMBER_ROLE = "Member";
const MAX_TENANT_ADMINS = 5;

// Shared loader: every tenant view captures the tenant epoch before the
// request and drops the answer when the user switched tenants meanwhile, so
// a slow response can never paint data from the previous tenant.
function useTenantResource<T>(
  load: (signal: AbortSignal) => Promise<T>,
  epoch: number,
  deps: unknown[],
) {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ClassifiedError | null>(null);
  const [errorText, setErrorText] = useState("");
  const [reloadKey, setReloadKey] = useState(0);
  const reload = useCallback(() => setReloadKey((key) => key + 1), []);

  useEffect(() => {
    const controller = new AbortController();
    const captured = epoch;
    let active = true;
    setLoading(true);
    load(controller.signal)
      .then((value) => {
        if (!active || isStaleEpoch(captured, epoch)) return;
        setData(value);
        setError(null);
        setErrorText("");
      })
      .catch((err: unknown) => {
        if (!active || controller.signal.aborted) return;
        if (isStaleEpoch(captured, epoch)) return;
        setError(
          err instanceof ApiError
            ? classifyTenantError(err.status, err.body)
            : classifyTenantError(503, null),
        );
        setErrorText(
          err instanceof ApiError ? errorMessage(err.body) || err.message : "",
        );
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
      controller.abort();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [epoch, reloadKey, ...deps]);

  return { data, loading, error, errorText, reload };
}

type MemberForm = "create" | "password";

function MemberDialog({
  mode,
  copy: c,
  tenantID,
  confirmPasswordChange,
  onClose,
  onRetry,
  onSaved,
}: {
  mode: MemberForm;
  copy: Copy;
  tenantID: string;
  confirmPasswordChange: () => Promise<boolean>;
  onClose: () => void;
  onRetry?: () => void;
  onSaved: () => void;
}) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [oldPassword, setOldPassword] = useState("");
  const [error, setError] = useState<string | ApiError>("");
  const [pending, setPending] = useState(false);
  const changing = mode === "password";
  const title = changing ? c.tenant.changePasswordTitle : c.tenant.createUser;
  const reserved = !changing && isReservedMemberName(username);
  const nameTaken =
    !changing &&
    error instanceof ApiError &&
    memberUsernameTaken(error.status, error.body);
  const blocked =
    !changing && error instanceof ApiError
      ? memberCreationBlock(error.status, error.body)
      : null;

  if (blocked) {
    // Reloading the session unmounts the directory, so wait for dismissal.
    const refreshAccess = () => {
      onClose();
      onRetry?.();
    };
    return (
      <ModalDialog
        key="blocked"
        title={title}
        closeLabel={c.tenant.cancel}
        className="member-dialog"
        onClose={refreshAccess}
        actions={
          <button
            type="button"
            className="primary-button"
            data-modal-initial-focus
            onClick={refreshAccess}
          >
            {c.common.refresh}
          </button>
        }
      >
        <p className="account-feedback" role="alert">
          {c.tenant[blocked]}
        </p>
      </ModalDialog>
    );
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (pending) return;
    const name = username.trim();
    if (reserved) return;
    if (mode === "create" && !validateUsername(name)) {
      setError(c.tenant.invalidUsername);
      return;
    }
    if (!validatePassword(password)) {
      setError(c.tenant.invalidPassword);
      return;
    }
    if (password !== confirmPassword) {
      setError(c.tenant.passwordMismatch);
      return;
    }
    if (changing && !(await confirmPasswordChange())) return;
    setError("");
    setPending(true);
    try {
      if (changing) await currentUserApi.changePassword(oldPassword, password);
      else
        await tenantsApi.addMember(
          tenantID,
          name,
          [TENANT_MEMBER_ROLE],
          password,
        );
      onSaved();
    } catch (err) {
      setError(err instanceof ApiError ? err : c.tenant.serviceUnavailable);
    } finally {
      setPending(false);
    }
  }
  return (
    <ModalDialog
      title={title}
      pending={pending}
      closeLabel={c.tenant.cancel}
      className="member-dialog"
      onClose={onClose}
      actions={
        <>
          <button
            className="secondary-button"
            type="button"
            onClick={onClose}
            disabled={pending}
          >
            {c.tenant.cancel}
          </button>
          <button
            className="primary-button"
            type="submit"
            form="tenant-member-form"
            disabled={pending || reserved}
          >
            {changing ? c.tenant.changePassword : c.tenant.createUser}
          </button>
        </>
      }
    >
      <form
        id="tenant-member-form"
        className="member-dialog-fields"
        onSubmit={submit}
      >
        {!changing && (
          <label className="account-field">
            {c.tenant.userName}
            <input
              data-modal-initial-focus
              required
              autoComplete="off"
              value={username}
              onChange={(e) => {
                setUsername(e.target.value);
                if (nameTaken) setError("");
              }}
              aria-invalid={reserved || nameTaken}
              aria-describedby={
                reserved || nameTaken
                  ? "new-member-name-error"
                  : "new-member-name-rule"
              }
            />
            {(reserved || nameTaken) && (
              <span
                id="new-member-name-error"
                className="account-feedback"
                role="alert"
              >
                {reserved
                  ? c.tenant.reservedAdminName
                  : c.tenant.memberUsernameTaken}
              </span>
            )}
            <small className="account-hint" id="new-member-name-rule">
              {c.tenant.usernameRule}
            </small>
          </label>
        )}
        {changing && (
          <label className="account-field">
            {c.tenant.oldPassword}
            <input
              data-modal-initial-focus
              required
              type="password"
              autoComplete="current-password"
              value={oldPassword}
              onChange={(e) => setOldPassword(e.target.value)}
            />
          </label>
        )}
        <label className="account-field">
          {changing ? c.tenant.newPassword : c.tenant.password}
          <input
            required
            type="password"
            autoComplete="new-password"
            aria-describedby="member-password-rule"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          <small id="member-password-rule" className="account-hint">
            {c.tenant.passwordRule}
          </small>
        </label>
        <label className="account-field">
          {c.tenant.confirmPassword}
          <input
            required
            type="password"
            autoComplete="new-password"
            value={confirmPassword}
            onChange={(e) => setConfirmPassword(e.target.value)}
          />
        </label>
        {error && !nameTaken && (
          <p className="account-feedback" role="alert">
            {error instanceof ApiError
              ? errorMessage(error.body) || error.message
              : error}
          </p>
        )}
      </form>
    </ModalDialog>
  );
}

export function TenantMembersPage(props: TenantPageProps) {
  if (!can(props.capabilities, "member.read")) return null;
  return (
    <TenantMemberDirectory
      key={props.tenantID + ":" + props.epoch}
      {...props}
    />
  );
}

function TenantMemberDirectory({
  copy: c,
  tenantID,
  epoch,
  capabilities,
  suspended,
  me,
  onRetry,
}: TenantPageProps) {
  const members = useTenantResource<{ items?: TenantMember[] }>(
    (signal) => tenantsApi.members(tenantID, signal),
    epoch,
    [tenantID],
  );
  const [search, setSearch] = useState("");
  const [form, setForm] = useState<MemberForm | null>(null);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const { confirm, confirmDialog } = useConfirm(c === copy.zh);
  const canWrite = can(capabilities, "member.write") && !suspended;
  const canManageAdmins = can(capabilities, "member.write_admin") && !suspended;
  const peerManagement = me?.peerAdminManagement === true;
  const items = members.data?.items ?? [];
  const query = search.trim().toLowerCase();
  const filtered = items.filter(
    (member) => !query || member.username?.toLowerCase().includes(query),
  );
  const adminCount = items.filter(
    (member) => activeMember(member) && isTenantAdmin(member),
  ).length;
  const mayAddAdmin = canManageAdmins && adminCount < MAX_TENANT_ADMINS;
  async function changeMember(
    member: TenantMember,
    label: string,
    message: string,
    op: () => Promise<unknown>,
    danger = false,
  ) {
    const name = member.username || member.subjectId;
    if (
      pending ||
      !(await confirm({
        title: label,
        message: name + " · " + message,
        confirmLabel: label,
        danger,
      }))
    )
      return;
    setPending(true);
    setError("");
    try {
      await op();
      members.reload();
      if (peerManagement || member.subjectId === me?.id) onRetry?.();
    } catch (err) {
      if (
        err instanceof ApiError &&
        (err.status === 403 || err.status === 409)
      ) {
        members.reload();
        onRetry?.();
      }
      setError(
        err instanceof ApiError
          ? errorMessage(err.body) || err.message
          : c.tenant.serviceUnavailable,
      );
    } finally {
      setPending(false);
    }
  }

  function toggleAdmin(member: TenantMember, makeAdmin: boolean) {
    void changeMember(
      member,
      makeAdmin ? c.tenant.addAdmin : c.tenant.removeAdmin,
      makeAdmin ? c.tenant.confirmAddAdmin : c.tenant.confirmRemoveAdmin,
      () =>
        tenantsApi.updateMember(
          tenantID,
          member.id,
          rolesAfterAdminChange(member, makeAdmin, peerManagement),
          member.revision,
        ),
      !makeAdmin,
    );
  }
  return (
    <section
      className="tenant-user-view"
      aria-labelledby="tenant-member-list-title"
    >
      {suspended && <TenantNotice copy={c} kind="suspended" />}
      <div className="panel account-panel tenant-directory">
        <div className="tenant-directory-head">
          <h3 id="tenant-member-list-title">
            <Users />
            {c.tenant.membersTitle}
          </h3>
          <div className="tenant-member-buttons">
            {canWrite && (
              <button
                className="primary-button"
                type="button"
                onClick={() => setForm("create")}
              >
                <UserPlus size={15} />
                {c.tenant.createUser}
              </button>
            )}
          </div>
        </div>
        <div className="tenant-directory-tools">
          <ToolbarSearch
            placeholder={c.tenant.searchMembers}
            value={search}
            onChange={setSearch}
          />
          <button
            type="button"
            className="icon-button"
            onClick={members.reload}
            disabled={members.loading}
            aria-label={c.common.refresh}
            title={c.common.refresh}
          >
            <RefreshCw size={16} />
          </button>
        </div>
        {error && (
          <p className="account-feedback" role="alert">
            {error}
          </p>
        )}
        {members.error ? (
          <div className="account-panel-body">
            <TenantNotice
              copy={c}
              kind={members.error.kind}
              message={members.errorText}
              onRetry={members.reload}
            />
          </div>
        ) : filtered.length > 0 ? (
          <div
            className="table-panel tenant-directory-table"
            aria-busy={members.loading}
          >
            <table>
              <thead>
                <tr>
                  <th scope="col">{c.tenant.userName}</th>
                  <th scope="col">{c.tenant.memberRoles}</th>
                  <th scope="col">{c.tenant.memberStatus}</th>
                  <th scope="col">{c.tenant.createdAt}</th>
                  <th scope="col" className="table-actions-col">
                    {c.tenant.memberActions}
                  </th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((member) => {
                  const self = !!me?.id && me.id === member.subjectId;
                  const admin = isTenantAdmin(member);
                  const mayChangeRole =
                    canManageAdmins &&
                    activeMember(member) &&
                    (!member.roles.includes("TenantOwner") || peerManagement);
                  const name = member.username || member.subjectId;
                  return (
                    <tr key={member.id}>
                      <td>
                        <strong className="tenant-user-name">
                          {member.username || "—"}
                        </strong>
                        <code aria-label={c.tenant.userId}>
                          {member.subjectId}
                        </code>
                      </td>
                      <td>{tenantRoleLabels(member.roles, c)}</td>
                      <td>
                        {member.status === "Active" ? (
                          <span className="status status-online">
                            <i />
                            {c.tenant.activeMember}
                          </span>
                        ) : (
                          member.status || "—"
                        )}
                      </td>
                      <td>
                        <time dateTime={member.createdAt ?? member.joinedAt}>
                          {formatChinaDateTime(
                            member.createdAt ?? member.joinedAt,
                          )}
                        </time>
                      </td>
                      <td className="table-actions-col">
                        <div className="row-actions">
                          <button
                            className="icon-button small"
                            type="button"
                            disabled={!self || pending}
                            title={
                              self ? c.tenant.changePassword : c.tenant.onlySelf
                            }
                            aria-label={name + " · " + c.tenant.changePassword}
                            onClick={() => setForm("password")}
                          >
                            <KeyRound size={15} />
                          </button>
                          {mayChangeRole && (
                            <button
                              className="icon-button small"
                              type="button"
                              disabled={
                                pending ||
                                (admin ? adminCount <= 1 : !mayAddAdmin)
                              }
                              title={
                                admin
                                  ? adminCount <= 1
                                    ? c.tenant.lastAdmin
                                    : c.tenant.removeAdmin
                                  : mayAddAdmin
                                    ? c.tenant.addAdmin
                                    : c.tenant.adminLimitReached
                              }
                              aria-label={
                                name +
                                " · " +
                                (admin
                                  ? c.tenant.removeAdmin
                                  : c.tenant.addAdmin)
                              }
                              onClick={() => toggleAdmin(member, !admin)}
                            >
                              {admin ? (
                                <ShieldMinus size={15} />
                              ) : (
                                <ShieldPlus size={15} />
                              )}
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="tenant-list-state" role="status">
            <ListFilter aria-hidden="true" />
            {members.loading
              ? c.tenant.loading
              : query
                ? c.tenant.noSearchResults
                : c.tenant.noMembers}
          </div>
        )}
      </div>
      {form && (form === "password" ? !!me?.id : canWrite) && (
        <MemberDialog
          mode={form}
          copy={c}
          tenantID={tenantID}
          confirmPasswordChange={() =>
            confirm({
              title: c.tenant.changePasswordTitle,
              message: c.tenant.confirmChangePassword,
              confirmLabel: c.tenant.changePassword,
            })
          }
          onClose={() => setForm(null)}
          onRetry={onRetry}
          onSaved={() => {
            setForm(null);
            setError("");
            members.reload();
          }}
        />
      )}
      {confirmDialog}
    </section>
  );
}

// Terminal state for a signed-in user with no Active membership: the console
// explains the situation instead of looping on tenant-scoped 403s.
export function NoTenantPage({ copy: c }: { copy: Copy }) {
  return (
    <section className="tenant-page tenant-empty-state">
      <Building2 size={28} />
      <h2>{c.tenant.noTenantTitle}</h2>
      <p>{c.tenant.noTenantHint}</p>
    </section>
  );
}
