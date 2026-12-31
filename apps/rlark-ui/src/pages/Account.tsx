import { useEffect, useState, type FormEvent } from "react";
import {
  Building2,
  Check,
  Copy,
  KeyRound,
  LogIn,
  UserRound,
} from "lucide-react";
import { ApiError, errorMessage } from "../api";
import { useConfirm } from "../components/ConfirmDialog";
import { ModalDialog } from "../components/ModalDialog";
import { currentUserApi } from "../backend";
import { copy, type Copy as CopyText } from "../i18n";
import { membershipRoleLabel } from "../utils/tenantRoleLabels";
import { copyText } from "../utils/clipboard";
import {
  canRenameAccount,
  tenantAccountName,
  validatePassword,
  validateUsername,
  type CurrentUser,
  type UserTenant,
} from "../utils/tenant";

type AccountPageProps = {
  copy: CopyText;
  me: CurrentUser | null;
  tenants: UserTenant[];
  tenantID: string;
  passwordOnly?: boolean;
  onChanged: () => void;
};

type Feedback = { error: string } | { success: string } | null;

function apiMessage(err: unknown) {
  if (err instanceof ApiError) return errorMessage(err.body) || err.message;
  return err instanceof Error ? err.message : String(err);
}

function FormFeedback({ feedback }: { feedback: Feedback }) {
  if (!feedback) return null;
  return "error" in feedback ? (
    <p className="account-feedback" role="alert">
      {feedback.error}
    </p>
  ) : (
    <p className="account-feedback" role="status">
      <Check size={14} />
      {feedback.success}
    </p>
  );
}

function CopyAccountValue({
  copy: c,
  label,
  value,
}: {
  copy: CopyText;
  label: string;
  value: string;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), 2000);
    return () => window.clearTimeout(timer);
  }, [copied]);
  return (
    <button
      type="button"
      className={`icon-button small${copied ? " copy-confirmed" : ""}`}
      title={`${c.account.copy} · ${label}`}
      aria-label={`${copied ? c.account.copied : c.account.copy} · ${label}`}
      disabled={!value}
      onClick={async () => setCopied(await copyText(value))}
    >
      {copied ? <Check size={14} /> : <Copy size={14} />}
    </button>
  );
}

function AccountProfile({
  copy: c,
  me,
  tenants,
  tenantID,
  onChanged,
}: AccountPageProps) {
  const [editing, setEditing] = useState(false);
  const [newUsername, setNewUsername] = useState("");
  const [pending, setPending] = useState(false);
  const [feedback, setFeedback] = useState<Feedback>(null);
  const membership = tenants.find((entry) => entry.id === tenantID);
  const tenantName = membership?.displayName || tenantID;
  const username = tenantAccountName(me, membership);
  const mayRename = canRenameAccount(me?.usernameChangedAt);
  async function rename(event: FormEvent) {
    event.preventDefault();
    const name = newUsername.trim();
    if (!validateUsername(name)) {
      setFeedback({ error: c.tenant.invalidUsername });
      return;
    }
    setPending(true);
    setFeedback(null);
    try {
      await currentUserApi.rename(name);
      sessionStorage.setItem("rlark-user-name", name);
      setNewUsername("");
      setEditing(false);
      setFeedback({ success: c.account.saved });
      onChanged();
    } catch (err) {
      setFeedback({ error: apiMessage(err) });
    } finally {
      setPending(false);
    }
  }

  return (
    <section
      className="panel account-panel"
      aria-labelledby="account-profile-title"
    >
      <h3 id="account-profile-title">
        <UserRound />
        {c.account.profile}
      </h3>
      <div className="account-panel-body">
        <div className="account-username">
          <span className="account-avatar" aria-hidden="true">
            {username.slice(0, 1).toUpperCase() || <UserRound size={16} />}
          </span>
          <div>
            <span className="account-label">{c.tenant.userName}</span>
            <strong>{username || "—"}</strong>
          </div>
          {!editing && (
            <button
              type="button"
              className="secondary-button"
              disabled={!mayRename || !username}
              aria-describedby="account-rename-hint"
              onClick={() => {
                setEditing(true);
                setFeedback(null);
              }}
            >
              {c.account.rename}
            </button>
          )}
        </div>
        {editing && (
          <form className="account-rename-form" onSubmit={rename}>
            <label className="account-field">
              {c.account.newUsername}
              <input
                autoFocus
                autoComplete="off"
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                aria-describedby="account-rename-hint"
                required
              />
            </label>
            <div className="account-actions">
              <button
                className="primary-button"
                disabled={pending || !newUsername.trim()}
              >
                {c.account.save}
              </button>
              <button
                type="button"
                className="secondary-button"
                disabled={pending}
                onClick={() => {
                  setEditing(false);
                  setNewUsername("");
                  setFeedback(null);
                }}
              >
                {c.account.cancel}
              </button>
            </div>
          </form>
        )}
        <p className="account-hint" id="account-rename-hint">
          {mayRename ? c.account.renameRule : c.account.renameCooldown}
        </p>
        <FormFeedback feedback={feedback} />
        <dl className="account-details">
          <div>
            <dt>{c.account.userId}</dt>
            <dd>
              <code>{me?.id || "—"}</code>
              <CopyAccountValue
                copy={c}
                label={c.account.userId}
                value={me?.id || ""}
              />
            </dd>
          </div>
          <div>
            <dt>{c.tenant.myRole}</dt>
            <dd>{membershipRoleLabel(membership, c)}</dd>
          </div>
        </dl>
      </div>
      <h3>
        <Building2 />
        {c.account.tenantInfo}
      </h3>
      <div className="account-panel-body">
        <dl className="account-details account-login-details">
          <div>
            <dt>{c.account.tenantName}</dt>
            <dd>
              <span>{tenantName || "—"}</span>
            </dd>
          </div>
          <div>
            <dt>{c.tenant.tenantId}</dt>
            <dd>
              <code>{tenantID || "—"}</code>
              <CopyAccountValue
                copy={c}
                label={c.tenant.tenantId}
                value={tenantID}
              />
            </dd>
          </div>
        </dl>
      </div>
    </section>
  );
}

function LoginPanel({
  copy: c,
  me,
  tenants,
  tenantID,
  onChanged,
}: AccountPageProps) {
  const [open, setOpen] = useState(false);
  const [saved, setSaved] = useState(false);
  const membership = tenants.find((entry) => entry.id === tenantID);
  const loginTenant =
    tenantID === "default" ? tenantID : membership?.displayName || tenantID;
  const username = tenantAccountName(me, membership);
  const login = username && loginTenant ? `${username}@${loginTenant}` : "";
  return (
    <section
      className="panel account-panel"
      aria-labelledby="account-login-title"
    >
      <h3 id="account-login-title">
        <LogIn />
        {c.account.loginInfo}
      </h3>
      <div className="account-panel-body">
        <dl className="account-details account-login-details">
          <div>
            <dt>{c.account.loginAccount}</dt>
            <dd>
              <code>{login || "—"}</code>
              <CopyAccountValue
                copy={c}
                label={c.account.loginAccount}
                value={login}
              />
            </dd>
          </div>
          <div>
            <dt>{c.tenant.password}</dt>
            <dd>
              <button
                type="button"
                className="secondary-button"
                aria-haspopup="dialog"
                disabled={!me?.id}
                onClick={() => {
                  setSaved(false);
                  setOpen(true);
                }}
              >
                {c.account.changePassword}
              </button>
            </dd>
          </div>
        </dl>
        <p className="account-hint account-signin-hint">
          {c.account.loginHint}
        </p>
        {saved && <FormFeedback feedback={{ success: c.account.saved }} />}
      </div>
      {open && (
        <PasswordPanel
          copy={c}
          login={login}
          onClose={() => setOpen(false)}
          onChanged={() => {
            setOpen(false);
            setSaved(true);
            onChanged();
          }}
        />
      )}
    </section>
  );
}

function PasswordPanel({
  copy: c,
  passwordOnly,
  onChanged,
  onClose,
  login,
}: Pick<AccountPageProps, "copy" | "passwordOnly" | "onChanged"> & {
  onClose?: () => void;
  login?: string;
}) {
  const [oldPassword, setOldPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [feedback, setFeedback] = useState<Feedback>(null);
  const [pending, setPending] = useState(false);

  const { confirm, confirmDialog } = useConfirm(c === copy.zh);

  async function changePassword(event: FormEvent) {
    event.preventDefault();
    if (!validatePassword(newPassword)) {
      setFeedback({ error: c.account.invalidPassword });
      return;
    }
    if (newPassword !== confirmPassword) {
      setFeedback({ error: c.account.passwordMismatch });
      return;
    }
    if (pending) return;
    if (
      passwordOnly &&
      !(await confirm({
        title: c.account.changePasswordTitle,
        message: c.account.confirmChange,
        confirmLabel: c.account.changePassword,
      }))
    )
      return;
    setPending(true);
    setFeedback(null);
    try {
      await currentUserApi.changePassword(oldPassword, newPassword);
      setOldPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setFeedback({ success: c.account.saved });
      onChanged();
    } catch (err) {
      setFeedback({ error: apiMessage(err) });
    } finally {
      setPending(false);
    }
  }

  const form = (
    <form
      id="account-password-form"
      className={
        passwordOnly
          ? "account-panel-body account-password-form"
          : "account-password-form"
      }
      onSubmit={changePassword}
    >
      {login && (
        <p className="account-hint">
          {c.account.loginAccount} · {login}
        </p>
      )}
      {passwordOnly && (
        <p className="account-hint">{c.account.firstPasswordHint}</p>
      )}
      <label className="account-field">
        {c.account.oldPassword}
        <input
          type="password"
          data-modal-initial-focus
          autoComplete="current-password"
          value={oldPassword}
          onChange={(event) => setOldPassword(event.target.value)}
          required
        />
      </label>
      <label className="account-field">
        {c.account.newPassword}
        <input
          type="password"
          autoComplete="new-password"
          value={newPassword}
          onChange={(event) => setNewPassword(event.target.value)}
          aria-describedby="account-password-rule"
          required
        />
      </label>
      <p className="account-hint" id="account-password-rule">
        {c.account.passwordRule}
      </p>
      <label className="account-field">
        {c.account.confirmPassword}
        <input
          type="password"
          autoComplete="new-password"
          value={confirmPassword}
          onChange={(event) => setConfirmPassword(event.target.value)}
          required
        />
      </label>
      <FormFeedback feedback={feedback} />
      {passwordOnly && (
        <button className="primary-button" type="submit" disabled={pending}>
          {c.account.changePassword}
        </button>
      )}
    </form>
  );
  if (onClose)
    return (
      <ModalDialog
        title={c.account.changePasswordTitle}
        closeLabel={c.account.cancel}
        onClose={onClose}
        pending={pending}
        className="member-dialog"
        actions={
          <>
            <button
              className="secondary-button"
              type="button"
              disabled={pending}
              onClick={onClose}
            >
              {c.account.cancel}
            </button>
            <button
              className="primary-button"
              type="submit"
              form="account-password-form"
              disabled={pending}
            >
              {c.account.save}
            </button>
          </>
        }
      >
        {form}
      </ModalDialog>
    );
  return (
    <section
      className="panel account-panel"
      aria-labelledby="account-password-title"
    >
      <h3 id="account-password-title">
        <KeyRound />
        {c.account.changePasswordTitle}
      </h3>
      {form}
      {confirmDialog}
    </section>
  );
}

export function AccountPage(props: AccountPageProps) {
  if (props.passwordOnly) return <PasswordPanel {...props} />;
  return (
    <section className="account-page">
      <div className="section-heading">
        <div>
          <h2>{props.copy.account.basicInfo}</h2>
          <p>{props.copy.account.basicInfoHint}</p>
        </div>
      </div>
      <div className="account-layout">
        <AccountProfile {...props} />
        <LoginPanel {...props} />
      </div>
    </section>
  );
}
