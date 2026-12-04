import { ChevronsUpDown, Loader2, LogOut, Monitor, Moon, Sun, UserRound } from "lucide-react";
import { useEffect, useId, useRef, useState, type CSSProperties } from "react";
import { api, type AccountIdentity, type AuthSession } from "../api";
import { useI18n, type Language, type ThemeMode } from "../i18n";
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

const THEME_CHOICES = [
  { id: "system", labelKey: "theme.system", icon: Monitor },
  { id: "light", labelKey: "theme.light", icon: Sun },
  { id: "dark", labelKey: "theme.dark", icon: Moon },
] as const;

const LANGUAGE_CHOICES = [
  { id: "zh", labelKey: "lang.zh" },
  { id: "en", labelKey: "lang.en" },
] as const;

// Preferences are the Console's own appearance and language. They live in the
// account menu so the foot of the sidebar is one row, not a row of loose icons.
export type ConsolePreferences = {
  themeMode: ThemeMode;
  setThemeMode: (mode: ThemeMode) => void;
  language: Language;
  setLanguage: (language: Language) => void;
};

// AccountMenu is the foot of the sidebar: who is signed in, and a menu to open
// their account, choose appearance and language, or sign out.
export function AccountMenu({ session, account, onOpenAccount, preferences }: {
  session: AuthSession;
  account: AccountIdentity;
  onOpenAccount: () => void;
  preferences?: ConsolePreferences;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  const { busy, error, signOut } = useSignOut(session, account);
  const role = t(account.role === "admin" ? "auth.roleAdmin" : "auth.roleMember");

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
        <AccountAvatar account={account} size={28} />
        {/* The role, not the login: a long login would crowd it out here, and
            the menu shows the login in full. */}
        <span className="account-menu-text">
          <strong>{accountLabel(account)}</strong>
          <small>{role}</small>
        </span>
        <ChevronsUpDown size={14} className="account-menu-chevron" aria-hidden="true" />
      </button>
      {open && (
        <div className="account-menu-popover" id={menuId} role="menu" aria-label={t("account.menu")}>
          <div className="account-menu-identity">
            <AccountAvatar account={account} size={34} />
            <span className="account-menu-identity-text">
              <strong>{accountLabel(account)}</strong>
              <small className="account-menu-login">{account.login}</small>
            </span>
          </div>
          <div className="account-menu-section">
            <button type="button" role="menuitem" className="account-menu-item" onClick={() => { setOpen(false); onOpenAccount(); }}>
              <UserRound size={15} aria-hidden="true" /> {t("nav.myAccount")}
            </button>
          </div>
          {preferences && <PreferenceRows {...preferences} />}
          <div className="account-menu-section">
            <button type="button" role="menuitem" className="account-menu-item account-menu-danger" disabled={busy} onClick={() => void signOut()}>
              {busy ? <Loader2 size={15} className="sign-in-spin" aria-hidden="true" /> : <LogOut size={15} aria-hidden="true" />}
              {t("auth.signOut")}
            </button>
            {error && <p className="account-menu-error" role="alert">{error}</p>}
          </div>
        </div>
      )}
    </div>
  );
}

// PreferenceRows are radio groups inside the menu: picking one applies at once
// and leaves the menu open, so the person sees the change take effect.
function PreferenceRows({ themeMode, setThemeMode, language, setLanguage }: ConsolePreferences) {
  const { t } = useI18n();
  return (
    <div className="account-menu-section account-menu-preferences">
      <div className="account-menu-preference" role="group" aria-label={t("settings.appearance")}>
        <span className="account-menu-preference-label" aria-hidden="true">{t("settings.appearance")}</span>
        <span className="account-menu-choices">
          {THEME_CHOICES.map(({ id, labelKey, icon: Icon }) => (
            <button key={id} type="button" role="menuitemradio" aria-checked={themeMode === id}
              className="account-menu-choice account-menu-choice-icon" title={t(labelKey)} aria-label={t(labelKey)}
              onClick={() => setThemeMode(id)}>
              <Icon size={14} aria-hidden="true" />
            </button>
          ))}
        </span>
      </div>
      <div className="account-menu-preference" role="group" aria-label={t("settings.language")}>
        <span className="account-menu-preference-label" aria-hidden="true">{t("settings.language")}</span>
        <span className="account-menu-choices">
          {LANGUAGE_CHOICES.map(({ id, labelKey }) => (
            <button key={id} type="button" role="menuitemradio" aria-checked={language === id}
              className="account-menu-choice" onClick={() => setLanguage(id)}>
              {t(labelKey)}
            </button>
          ))}
        </span>
      </div>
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
