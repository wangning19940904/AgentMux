import { Check, Copy, KeyRound, Laptop, Link2, LogOut, Mail, Plus, RefreshCw, Trash2, Unlink, UserRound, UserPlus, X } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { api, type Account, type AccountRole, type AuthSession, type DevicePairingCode } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";
import { accountFormError, accountLabel, emailError, MIN_PASSWORD_LENGTH, notifyAuthChanged, signInErrorKey } from "../signIn";
import { confirmAction } from "../components/ConfirmDialog";
import { Drawer, HeaderActions } from "../components/ui";

// Accounts are the people who sign in to this AgentMux. Everyone signed in
// sees who they are, can change their password and sign out; administrators
// manage accounts; members see and pair their own devices here. An
// administrator sees every device, and decides who owns it, on the Devices
// page instead.

function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}

// onAccountsChanged runs after an account is created, enabled, disabled or
// deleted.
export function AccountsPanel({ onAccountsChanged }: { onAccountsChanged?: () => void } = {}) {
  const session = useAsync(() => api.authSession(), []);
  const state = session.data;
  if (!state) return null;
  return (
    <div className="page-stack accounts-page">
      {state.admin && state.accounts_authority === "primary" && <AuthorityNote />}
      {state.account && <SignedInCard session={state} />}
      {state.admin && (state.accounts_enabled || state.setup_available) && (
        <AccountsAdmin session={state} onChanged={() => {
          void session.reload();
          onAccountsChanged?.();
        }} />
      )}
      {!state.admin && state.account && <Devices />}
    </div>
  );
}

// AuthorityNote tells an administrator on a standby hub that accounts are
// the primary's: every change made here is made there.
function AuthorityNote() {
  const { t } = useI18n();
  return (
    <section className="surface">
      <div className="surface-body"><p className="muted" role="note">{t("accounts.authorityPrimary")}</p></div>
    </section>
  );
}

function SignedInCard({ session }: { session: AuthSession }) {
  const { t } = useI18n();
  const account = session.account!;
  const [changing, setChanging] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [form, setForm] = useState({ current: "", next: "", confirm: "" });
  // device: the desktop app shows its machine's account; signing out signs
  // the machine out, and the app goes back to sign-in.
  const device = session.device?.signed_in && session.device.account?.id === account.id;
  // own: the account's address, Google link and whether it has a password.
  // Older daemons answer 404 and the card shows what it always did.
  const own = useAsync(() => api.ownAccount().catch(() => null), [account.id]);
  const details = own.data?.account;
  const hasPassword = details ? details.has_password : true;

  async function signOut() {
    if (device && !(await confirmAction(t("auth.deviceSignOutConfirm", { name: accountLabel(account) }), { danger: true }))) return;
    setBusy(true);
    try {
      await (device ? api.deviceSignOut() : api.signOut());
      notifyAuthChanged();
    } catch (error) {
      setNotice(errorText(error));
      setBusy(false);
    }
  }

  async function changePassword(event: FormEvent) {
    event.preventDefault();
    const problem = accountFormError({ login: account.login, password: form.next, confirm: form.confirm }, { passwordRequired: true });
    if (problem) {
      setNotice(t(problem, { min: String(MIN_PASSWORD_LENGTH) }));
      return;
    }
    setBusy(true);
    setNotice("");
    try {
      await api.changeOwnPassword(form.current, form.next);
      setForm({ current: "", next: "", confirm: "" });
      setChanging(false);
      setNotice(t(hasPassword ? "auth.passwordChanged" : "auth.passwordSet"));
      void own.reload();
    } catch (error) {
      setNotice(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="surface" aria-label={t("auth.signedInAs", { name: accountLabel(account) })}>
      <div className="surface-header">
        <div className="agent-list-main">
          <span className="provider-icon"><UserRound size={15} /></span>
          <span>
            <strong>{t(device ? "auth.deviceSignedInAs" : "auth.signedInAs", { name: accountLabel(account) })}</strong>
            <small>
              {account.login} · {t(account.role === "admin" ? "auth.roleAdmin" : "auth.roleMember")}
              {device ? ` · ${t("auth.deviceSharedHint")}` : ""}
            </small>
          </span>
        </div>
        <div className="table-actions">
          <button className="ghost-action" disabled={busy} onClick={() => setChanging((value) => !value)}>
            <KeyRound size={14} /> {t(hasPassword ? "auth.changePassword" : "auth.setPassword")}
          </button>
          <button className="ghost-action" disabled={busy} onClick={() => void signOut()}>
            <LogOut size={14} /> {t("auth.signOut")}
          </button>
        </div>
      </div>
      {notice && <div className="surface-body"><p className="muted" role="status">{notice}</p></div>}
      {details && (
        <SignInMethods details={details} googleStartURL={own.data?.google_start_url} mailEnabled={Boolean(own.data?.mail_enabled)}
          onChanged={() => void own.reload()} />
      )}
      <Drawer open={changing} onClose={() => setChanging(false)} className="agent-drawer" title={t(hasPassword ? "auth.changePassword" : "auth.setPassword")}>
        <form className="drawer-form" onSubmit={(event) => void changePassword(event)}>
          {hasPassword ? (
            <label className="field">
              <span>{t("auth.currentPassword")}</span>
              <input type="password" autoComplete="current-password" value={form.current}
                onChange={(event) => setForm({ ...form, current: event.target.value })} />
            </label>
          ) : <p className="muted">{t("auth.noPasswordYet")}</p>}
          <label className="field">
            <span>{t("auth.newPassword")}</span>
            <input type="password" autoComplete="new-password" value={form.next}
              onChange={(event) => setForm({ ...form, next: event.target.value })} />
          </label>
          <label className="field">
            <span>{t("auth.confirmPassword")}</span>
            <input type="password" autoComplete="new-password" value={form.confirm}
              onChange={(event) => setForm({ ...form, confirm: event.target.value })} />
          </label>
          <div className="control-row">
            <button className="ghost-action" type="button" onClick={() => setChanging(false)}>
              {t("common.cancel")}
            </button>
            <button className="action" type="submit" disabled={busy || (hasPassword && !form.current) || !form.next}>
              {t("common.save")}
            </button>
          </div>
        </form>
      </Drawer>
    </section>
  );
}

// SignInMethods is the signed-in person's address and Google link: where a
// reset link goes, and whether Google signs in to the account.
function SignInMethods({ details, googleStartURL, mailEnabled, onChanged }: {
  details: Account;
  googleStartURL?: string;
  mailEnabled: boolean;
  onChanged: () => void;
}) {
  const { t } = useI18n();
  const [email, setEmail] = useState(details.email ?? "");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");

  async function act(action: () => Promise<string>) {
    setBusy(true);
    setNotice("");
    try {
      setNotice(await action());
      onChanged();
    } catch (error) {
      const key = signInErrorKey(error);
      setNotice(key === "auth.failed" ? errorText(error) : t(key));
    } finally {
      setBusy(false);
    }
  }

  function saveEmail(event: FormEvent) {
    event.preventDefault();
    const address = email.trim().toLowerCase();
    if (address && emailError(address)) {
      setNotice(t("auth.emailInvalid"));
      return;
    }
    void act(async () => {
      const result = await api.setOwnEmail(address);
      return result.verification_sent ? t("auth.emailCheckSent", { email: address }) : "";
    });
  }

  const changed = email.trim().toLowerCase() !== (details.email ?? "");
  return (
    <div className="surface-body account-sign-in-methods" aria-label={t("auth.emailSection")}>
      <form className="control-row" onSubmit={saveEmail}>
        <label className="field">
          <span>
            <Mail size={13} aria-hidden="true" /> {t("auth.email")}
            {details.email && !changed ? ` · ${t(details.email_verified ? "auth.emailConfirmed" : "auth.emailUnconfirmed")}` : ""}
          </span>
          <input type="email" autoCapitalize="none" autoComplete="email" spellCheck={false} value={email}
            placeholder="you@example.com" onChange={(event) => setEmail(event.target.value)} />
        </label>
        <button className="ghost-action" type="submit" disabled={busy || !changed}>{t("auth.emailSave")}</button>
        {details.email && !details.email_verified && !changed && mailEnabled && (
          <button className="ghost-action" type="button" disabled={busy}
            onClick={() => void act(async () => { await api.resendVerification(); return t("auth.emailCheckSent", { email: details.email ?? "" }); })}>
            {t("auth.emailResend")}
          </button>
        )}
      </form>
      {!details.email && <p className="muted">{t("auth.emailNone")}</p>}
      {((googleStartURL && window.location.protocol !== "wails:") || details.google_linked) && (
        <div className="control-row">
          <span className="muted">{t(details.google_linked ? "auth.googleLinkedStatus" : "auth.googleNotLinked")}</span>
          {details.google_linked ? (
            <button className="ghost-action" type="button" disabled={busy || !details.has_password}
              title={details.has_password ? undefined : t("auth.noPasswordYet")}
              onClick={() => void act(async () => { await api.unlinkGoogle(); return t("auth.googleUnlinked"); })}>
              <Unlink size={14} /> {t("auth.googleUnlink")}
            </button>
          ) : (
            <a className="ghost-action" href={`${googleStartURL}?mode=link`}>
              <Link2 size={14} /> {t("auth.googleLink")}
            </a>
          )}
        </div>
      )}
      {notice && <p className="muted" role="status">{notice}</p>}
    </div>
  );
}

function OneTimeSecret({ label, value, onClose }: { label: string; value: string; onClose: () => void }) {
  const { t } = useI18n();
  return (
    <div className="surface-body">
      <p className="muted">{label}</p>
      <div className="control-row">
        <code className="account-secret">{value}</code>
        <button className="ghost-action" onClick={() => void navigator.clipboard?.writeText(value)}>
          <Copy size={14} /> {t("accounts.copy")}
        </button>
        <button className="ghost-action" onClick={onClose}>{t("common.close")}</button>
      </div>
      <p className="muted">{t("accounts.shownOnce")}</p>
    </div>
  );
}

function AccountsAdmin({ session, onChanged }: { session: AuthSession; onChanged: () => void }) {
  const { t } = useI18n();
  const setup = !session.accounts_enabled;
  const accounts = useAsync(() => setup ? Promise.resolve([] as Account[]) : api.accounts(), [setup]);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [issued, setIssued] = useState<{ label: string; value: string } | null>(null);
  const [creating, setCreating] = useState(false);
  const [form, setForm] = useState({ login: "", display_name: "", role: "member" as AccountRole, password: "", confirm: "" });
  // registered: during first-run setup, the login name already has an
  // account elsewhere in the hub group, so setup signs in with it.
  const [registered, setRegistered] = useState("");
  // deleting: the account whose deletion dialog is open.
  const [deleting, setDeleting] = useState<Account | null>(null);

  // checkRegistered looks the setup login up, so a person who already has
  // an account on another hub signs in with it instead of making a second.
  async function checkRegistered() {
    const login = form.login.trim().toLowerCase();
    if (!setup || !login || accountFormError({ login, password: "" }, { passwordRequired: false })) {
      setRegistered("");
      return;
    }
    try {
      const result = await api.identify(login);
      setRegistered(result.state === "registered" ? result.login : "");
    } catch {
      setRegistered("");
    }
  }

  async function run(action: () => Promise<unknown>): Promise<boolean> {
    if (busy) return false;
    setBusy(true);
    setNotice("");
    try {
      await action();
      await accounts.reload();
      onChanged();
      return true;
    } catch (error) {
      const key = signInErrorKey(error);
      setNotice(key === "auth.failed" || key === "auth.wrongCredentials" ? errorText(error) : t(key));
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    const signingIn = setup && registered !== "" && registered === form.login.trim().toLowerCase();
    const problem = accountFormError(
      { login: form.login, password: form.password, confirm: setup && !signingIn ? form.confirm : undefined },
      { passwordRequired: setup },
    );
    if (problem) {
      setNotice(t(problem, { min: String(MIN_PASSWORD_LENGTH) }));
      return;
    }
    const login = form.login.trim().toLowerCase();
    const saved = await run(async () => {
      if (setup) {
        await api.setupFirstAdmin({ login, display_name: form.display_name.trim(), password: form.password });
        // The browser is now signed in as that administrator, or as the
        // account the person already had.
        notifyAuthChanged();
        return;
      }
      const result = await api.saveAccount({
        login, display_name: form.display_name.trim(), role: form.role, password: form.password || undefined,
      });
      if (result.password) setIssued({ label: t("accounts.generatedPassword", { login }), value: result.password });
      setCreating(false);
    });
    if (saved) setForm({ login: "", display_name: "", role: "member", password: "", confirm: "" });
  }

  const signingInExisting = setup && registered !== "" && registered === form.login.trim().toLowerCase();
  const form_ = (
    <form className={setup ? "inline-editor" : "drawer-form"} onSubmit={(event) => void submit(event)}>
      <label className="field">
        <span>{t("accounts.login")}</span>
        <input autoCapitalize="none" spellCheck={false} autoComplete={setup ? "username" : "off"} value={form.login}
          onBlur={() => void checkRegistered()}
          onChange={(event) => {
            setForm({ ...form, login: event.target.value });
            if (registered) setRegistered("");
          }} />
      </label>
      {signingInExisting && (
        <p className="muted" role="status">{t("accounts.setupCheckRegistered", { login: registered })}</p>
      )}
      {!signingInExisting && (
        <label className="field">
          <span>{t("accounts.displayName")}</span>
          <input value={form.display_name} onChange={(event) => setForm({ ...form, display_name: event.target.value })} />
        </label>
      )}
      {!setup && (
        <label className="field">
          <span>{t("accounts.role")}</span>
          <select value={form.role} onChange={(event) => setForm({ ...form, role: event.target.value as AccountRole })}>
            <option value="member">{t("auth.roleMember")}</option>
            <option value="admin">{t("auth.roleAdmin")}</option>
          </select>
        </label>
      )}
      <label className="field">
        <span>{t(setup ? "auth.password" : "accounts.passwordOptional")}</span>
        <input type="password" autoComplete={signingInExisting ? "current-password" : "new-password"} value={form.password}
          onChange={(event) => setForm({ ...form, password: event.target.value })} />
      </label>
      {setup && !signingInExisting && (
        <label className="field">
          <span>{t("auth.confirmPassword")}</span>
          <input type="password" autoComplete="new-password" value={form.confirm}
            onChange={(event) => setForm({ ...form, confirm: event.target.value })} />
        </label>
      )}
      <div className="control-row">
        {!setup && (
          <button className="ghost-action" type="button" onClick={() => setCreating(false)}>{t("common.cancel")}</button>
        )}
        <button className="primary-action" type="submit" disabled={busy || !form.login.trim()}>
          <UserPlus size={15} /> {t(signingInExisting ? "auth.signIn" : setup ? "accounts.setupConfirm" : "accounts.create")}
        </button>
      </div>
    </form>
  );

  if (setup) {
    return (
      <section className="surface">
        <div className="surface-header">
          <div>
            <h2>{t("accounts.setupTitle")}</h2>
            <p>{t("accounts.setupHint")}</p>
          </div>
        </div>
        {notice && <div className="surface-body error">{notice}</div>}
        {form_}
      </section>
    );
  }

  const all = accounts.data ?? [];
  const items = all.filter((account) => account.status !== "pending");
  const pending = all.filter((account) => account.status === "pending");
  const self = session.account?.id;
  return (
    <section className="surface">
      <div className="surface-header">
        <div>
          <h2>{t("accounts.title")}</h2>
          <p>{t("accounts.subtitle")}</p>
        </div>
        <HeaderActions className="table-actions">
          <button className="ghost-action" onClick={() => void accounts.reload()}>
            <RefreshCw size={15} /> {t("common.refresh")}
          </button>
          <button className="action" onClick={() => setCreating(true)}>
            <Plus size={15} /> {t("accounts.create")}
          </button>
        </HeaderActions>
      </div>
      {notice && <div className="surface-body error">{notice}</div>}
      {issued && <OneTimeSecret label={issued.label} value={issued.value} onClose={() => setIssued(null)} />}
      <Drawer open={creating} onClose={() => setCreating(false)} className="agent-drawer" title={t("accounts.create")} subtitle={t("accounts.subtitle")}>
        {form_}
      </Drawer>
      {deleting && (
        <DeleteAccountDrawer account={deleting} busy={busy} notice={notice} onClose={() => setDeleting(null)}
          onDelete={async (deleteData) => {
            if (await run(() => api.deleteAccount(deleting.id, deleteData))) setDeleting(null);
          }} />
      )}
      {pending.length > 0 && (
        <div className="accounts-pending-block" aria-label={t("accounts.pendingTitle")}>
          <div className="accounts-pending-head">
            <h3>{t("accounts.pendingTitle")}</h3>
            <p className="muted">{t("accounts.pendingSubtitle")}</p>
          </div>
          {pending.map((account) => (
            <article className="agent-registry-row" key={account.id}>
              <div className="agent-list-main">
                <span className="provider-icon"><UserPlus size={15} /></span>
                <span>
                  <strong>{accountLabel(account)}</strong>
                  <small>
                    {account.login} · {t("accounts.requested")} {new Date(account.created_at).toLocaleString()}
                  </small>
                  <AccountEmail account={account} />
                </span>
              </div>
              <div className="agent-list-meta">
                <span className="status-badge warning"><span className="status-dot" />{t("accounts.pending")}</span>
              </div>
              <div className="table-actions">
                <button className="action" disabled={busy} onClick={() => void run(() => api.saveAccount({
                  id: account.id, status: "active",
                }))}>
                  <Check size={14} /> {t("accounts.approve")}
                </button>
                <button className="ghost-action" disabled={busy} onClick={() => void (async () => {
                  const confirmed = await confirmAction(t("accounts.rejectConfirm", { login: account.login }), { danger: true });
                  if (confirmed) await run(() => api.rejectRegistration(account.id));
                })()}>
                  <X size={14} /> {t("accounts.reject")}
                </button>
              </div>
            </article>
          ))}
        </div>
      )}
      {accounts.loading && items.length === 0 ? (
        <div className="empty-state">{t("common.loading")}</div>
      ) : (
        <div className="surface-body">
          {items.map((account) => (
            <article className="agent-registry-row" key={account.id}>
              <div className="agent-list-main">
                <span className="provider-icon"><UserRound size={15} /></span>
                <span>
                  <strong>
                    {accountLabel(account)}
                    {account.id === self ? ` · ${t("accounts.you")}` : ""}
                  </strong>
                  <small>
                    {account.login} · {t("accounts.lastSignIn")}{" "}
                    {account.last_sign_in_at ? new Date(account.last_sign_in_at).toLocaleString() : t("accounts.never")}
                  </small>
                  <AccountEmail account={account} />
                </span>
              </div>
              <div className="agent-list-meta">
                <span className={`status-badge ${account.status === "active" ? "success" : "warning"}`}>
                  <span className="status-dot" />
                  {t(account.status === "active" ? "accounts.active" : "accounts.disabled")}
                </span>
                <span className="source-badge manual">
                  {t(account.role === "admin" ? "auth.roleAdmin" : "auth.roleMember")}
                </span>
              </div>
              <div className="table-actions">
                <button className="ghost-action" disabled={busy} onClick={() => void run(() => api.saveAccount({
                  id: account.id, role: account.role === "admin" ? "member" : "admin",
                }))}>
                  {t(account.role === "admin" ? "accounts.makeMember" : "accounts.makeAdmin")}
                </button>
                <button className="ghost-action" disabled={busy} onClick={() => void run(async () => {
                  const result = await api.resetAccountPassword(account.id);
                  if (result.password) {
                    setIssued({ label: t("accounts.generatedPassword", { login: account.login }), value: result.password });
                  }
                })}>
                  <KeyRound size={14} /> {t("accounts.resetPassword")}
                </button>
                <button className="ghost-action" disabled={busy || account.id === self} onClick={() => void run(() => api.saveAccount({
                  id: account.id, status: account.status === "active" ? "disabled" : "active",
                }))}>
                  {t(account.status === "active" ? "accounts.disable" : "accounts.enable")}
                </button>
                <button className="ghost-action danger-action" disabled={busy || account.id === self}
                  title={account.id === self ? t("accounts.deleteSelf") : undefined}
                  onClick={() => { setNotice(""); setDeleting(account); }}>
                  <Trash2 size={14} /> {t("accounts.delete")}
                </button>
              </div>
            </article>
          ))}
        </div>
      )}
    </section>
  );
}

// DeleteAccountDrawer asks whether what an account owns goes with it or
// passes to the administrators, showing how much there is.
function DeleteAccountDrawer({ account, busy, notice, onClose, onDelete }: {
  account: Account;
  busy: boolean;
  // notice: why the last attempt failed.
  notice: string;
  onClose: () => void;
  onDelete: (deleteData: boolean) => Promise<void>;
}) {
  const { t } = useI18n();
  const id = useId();
  const data = useAsync(() => api.accountData(account.id), [account.id]);
  const [deleteData, setDeleteData] = useState(false);
  const counts = data.data;
  const empty = counts && counts.devices + counts.pairing_codes + counts.network_cards + counts.messages === 0;
  return (
    <Drawer open onClose={onClose} className="agent-drawer"
      title={t("accounts.deleteTitle", { name: accountLabel(account) })} subtitle={t("accounts.deleteSubtitle")}>
      <form className="drawer-form" onSubmit={(event) => { event.preventDefault(); void onDelete(deleteData); }}>
        <div className="field">
          <span>{t("accounts.deleteOwns")}</span>
          {data.error ? (
            <p className="muted" role="status">{data.error}</p>
          ) : !counts ? (
            <p className="muted">{t("common.loading")}</p>
          ) : (
            <p className="muted" role="status">
              {empty ? t("accounts.deleteNothing") : t("accounts.deleteCounts", {
                devices: String(counts.devices), codes: String(counts.pairing_codes),
                cards: String(counts.network_cards), messages: String(counts.messages),
              })}
            </p>
          )}
        </div>
        <fieldset className="agent-conversation-modes" disabled={busy}>
          <label className={`agent-conversation-option${deleteData ? "" : " selected"}`}>
            <input type="radio" name={`${id}-data`} checked={!deleteData} onChange={() => setDeleteData(false)} />
            <span><strong>{t("accounts.deleteKeep")}</strong><small>{t("accounts.deleteKeepHelp")}</small></span>
          </label>
          <label className={`agent-conversation-option${deleteData ? " selected" : ""}`}>
            <input type="radio" name={`${id}-data`} checked={deleteData} onChange={() => setDeleteData(true)} />
            <span><strong>{t("accounts.deleteData")}</strong><small>{t("accounts.deleteDataHelp")}</small></span>
          </label>
        </fieldset>
        {notice && <p className="error" role="alert">{notice}</p>}
        <div className="control-row">
          <button className="ghost-action" type="button" onClick={onClose}>{t("common.cancel")}</button>
          <button className="ghost-action danger-action" type="submit" disabled={busy}>
            <Trash2 size={14} /> {t("accounts.deleteConfirm")}
          </button>
        </div>
      </form>
    </Drawer>
  );
}

// Devices lists the devices a member owns and lets them pair another, which
// becomes theirs. Administrators see every device on the Devices page.
function Devices() {
  const { t } = useI18n();
  const devices = useAsync(() => api.pairedDevices(), []);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [pairing, setPairing] = useState<DevicePairingCode | null>(null);

  async function run(action: () => Promise<unknown>) {
    setBusy(true);
    setNotice("");
    try {
      await action();
      await devices.reload();
    } catch (error) {
      setNotice(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  const items = devices.data ?? [];
  return (
    <section className="surface">
      <div className="surface-header">
        <div>
          <h3>{t("accounts.devicesTitle")}</h3>
          <p>{t("accounts.devicesSubtitle")}</p>
        </div>
        <div className="table-actions">
          <button className="ghost-action" onClick={() => void devices.reload()}>
            <RefreshCw size={15} /> {t("common.refresh")}
          </button>
          <button className="action" disabled={busy} onClick={() => void run(async () => {
            setPairing(await api.createDevicePairingCode(""));
          })}>
            <Plus size={15} /> {t("accounts.pairDevice")}
          </button>
        </div>
      </div>
      {notice && <div className="surface-body error">{notice}</div>}
      {pairing && (
        <OneTimeSecret label={t("accounts.pairHint")} value={pairing.command} onClose={() => setPairing(null)} />
      )}
      {devices.loading && items.length === 0 ? (
        <div className="empty-state">{t("common.loading")}</div>
      ) : items.length === 0 ? (
        <div className="empty-state">{t("accounts.devicesEmpty")}</div>
      ) : (
        <div className="surface-body">
          {items.map((device) => (
            <article className="agent-registry-row" key={device.id}>
              <div className="agent-list-main">
                <span className="provider-icon"><Laptop size={15} /></span>
                <span>
                  <strong>{device.name}</strong>
                  <small>{[device.hostname, device.os, device.version].filter(Boolean).join(" · ")}</small>
                </span>
              </div>
              <div className="agent-list-meta">
                <span className={`status-badge ${device.online ? "success" : "warning"}`}>
                  <span className="status-dot" /> {t(device.online ? "accounts.online" : "accounts.offline")}
                </span>
              </div>
              <div className="table-actions">
                <button className="ghost-action danger-action" disabled={busy}
                  onClick={async () => {
                    if (await confirmAction(t("accounts.removeDeviceConfirm", { name: device.name }), { danger: true })) {
                      void run(() => api.removePairedDevice(device.id));
                    }
                  }}>
                  <Trash2 size={14} /> {t("accounts.removeDevice")}
                </button>
              </div>
            </article>
          ))}
        </div>
      )}
    </section>
  );
}

// AccountEmail shows an account's address and how it signs in, so an
// administrator approving a registration sees whether the address was
// confirmed and whether it came from Google.
function AccountEmail({ account }: { account: Account }) {
  const { t } = useI18n();
  if (!account.email && !account.google_linked) return null;
  const parts = [
    account.email ? `${account.email} (${t(account.email_verified ? "auth.emailConfirmed" : "auth.emailUnconfirmed")})` : "",
    account.google_linked ? "Google" : "",
  ].filter(Boolean);
  return <small>{parts.join(" · ")}</small>;
}
