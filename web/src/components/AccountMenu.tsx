import { ChevronsUpDown, Loader2, LogOut, UserRound } from "lucide-react";
import { useEffect, useId, useRef, useState, type CSSProperties } from "react";
import { api, type AccountIdentity, type AuthSession } from "../api";
import { useI18n } from "../i18n";
import { accountHue, accountInitials, accountLabel, notifyAuthChanged } from "../signIn";
import { confirmAction } from "./ConfirmDialog";

// signedInAccount is the account the Console is signed in as, if any. A
// machine without accounts (or an older daemon) has none, and the Console
// shows no account there.
export function signedInAccount(session: AuthSession | null): AccountIdentity | null {
  return session?.authenticated && session.account ? session.account : null;
}

function AccountAvatar({ account, size }: { account: AccountIdentity; size: number }) {
  return (
    <span className="sign-in-avatar account-menu-avatar" aria-hidden="true"
      style={{ width: size, height: size, fontSize: Math.round(size * 0.4), "--avatar-hue": accountHue(account.login) } as CSSProperties}>
      {accountInitials(account)}
    </span>
  );
}

// useSignOut ends this Console's session. In the desktop app, whose account
// is its machine's, signing out signs the machine out, so it asks first.
function useSignOut(session: AuthSession, account: AccountIdentity) {
  const { t } = useI18n();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const device = Boolean(session.device?.signed_in && session.device.account?.id === account.id);
  async function signOut() {
    if (busy) return;
    if (device && !(await confirmAction(t("auth.deviceSignOutConfirm", { name: accountLabel(account) }), { danger: true }))) return;
    setBusy(true);
    setError("");
    try {
      await (device ? api.deviceSignOut() : api.signOut());
      notifyAuthChanged();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : String(failure));
      setBusy(false);
    }
  }
  return { busy, error, signOut };
}

function AccountLines({ account }: { account: AccountIdentity }) {
  const { t } = useI18n();
  const role = t(account.role === "admin" ? "auth.roleAdmin" : "auth.roleMember");
  return (
    <span className="account-menu-text">
      <strong>{accountLabel(account)}</strong>
      <small>{account.display_name ? `${account.login} · ${role}` : role}</small>
    </span>
  );
}

// AccountMenu sits at the foot of the sidebar: who is signed in, and a menu
// to open their account or sign out.
export function AccountMenu({ session, account, onOpenAccount }: {
  session: AuthSession;
  account: AccountIdentity;
  onOpenAccount: () => void;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  const { busy, error, signOut } = useSignOut(session, account);

  useEffect(() => {
    if (!open) return;
    const onPointer = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  return (
    <div className="account-menu" ref={rootRef}>
      <button type="button" className="account-menu-trigger" aria-haspopup="menu" aria-expanded={open} aria-controls={menuId}
        title={t("account.signedInAs", { name: accountLabel(account) })} onClick={() => setOpen((value) => !value)}>
        <AccountAvatar account={account} size={26} />
        <AccountLines account={account} />
        <ChevronsUpDown size={13} className="account-menu-chevron" aria-hidden="true" />
      </button>
      {open && (
        <div className="account-menu-popover" id={menuId} role="menu" aria-label={t("account.menu")}>
          <div className="account-menu-identity">
            <span className="account-menu-caption">{t("account.signedInAsLabel")}</span>
            <strong>{accountLabel(account)}</strong>
            <small>{account.login}</small>
          </div>
          <button type="button" role="menuitem" className="account-menu-item" onClick={() => { setOpen(false); onOpenAccount(); }}>
            <UserRound size={14} aria-hidden="true" /> {t("nav.myAccount")}
          </button>
          <button type="button" role="menuitem" className="account-menu-item account-menu-danger" disabled={busy} onClick={() => void signOut()}>
            {busy ? <Loader2 size={14} className="sign-in-spin" aria-hidden="true" /> : <LogOut size={14} aria-hidden="true" />}
            {t("auth.signOut")}
          </button>
          {error && <p className="account-menu-error" role="alert">{error}</p>}
        </div>
      )}
    </div>
  );
}

// AccountRow is the same account at the top of the phone's menu, where the
// sidebar and its foot are hidden.
export function AccountRow({ session, account, onOpenAccount }: {
  session: AuthSession;
  account: AccountIdentity;
  onOpenAccount: () => void;
}) {
  const { t } = useI18n();
  const { busy, error, signOut } = useSignOut(session, account);
  return (
    <section className="account-row" aria-label={t("account.signedInAs", { name: accountLabel(account) })}>
      <button type="button" className="account-row-identity" onClick={onOpenAccount}>
        <AccountAvatar account={account} size={34} />
        <AccountLines account={account} />
      </button>
      <button type="button" className="ghost-action account-row-sign-out" disabled={busy} onClick={() => void signOut()}>
        {busy ? <Loader2 size={14} className="sign-in-spin" aria-hidden="true" /> : <LogOut size={14} aria-hidden="true" />}
        {t("auth.signOut")}
      </button>
      {error && <p className="account-menu-error" role="alert">{error}</p>}
    </section>
  );
}
