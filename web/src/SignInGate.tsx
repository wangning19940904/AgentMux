import {
  AlertCircle, AlertTriangle, ArrowLeft, ArrowRight, CheckCircle2, ChevronRight, Clock, ExternalLink, Eye, EyeOff, HardDrive, Info, KeyRound, Laptop,
  Loader2, LogIn, Mail, Network, RefreshCw, ShieldCheck, Unlink, UserPlus, UserRound, UsersRound, X,
} from "lucide-react";
import { Fragment, useCallback, useEffect, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { api, hostedServerName, isHostedDesktop, isLocalDesktop, openExternalURL, type AccountIdentity, type AuthSession, type DeviceAccount, type HubAccount, type SavedAccount } from "./api";
import { HostingModeSwitch } from "./DesktopHosting";
import { useI18n, type Language } from "./i18n";
import { HostedAuthFrame, HostedSplash } from "./hosted/HostedAuthFrame";
import { HostedHome } from "./hosted/HostedHome";
import { rememberHostedConsole } from "./hosted/bootSplash";
import { isHostedPage, leaveHostedPath, useHostedRoute, type HostedRoute } from "./hosted/hostedRoute";
import { relativeTime } from "./panels/messagesModel";
import {
  accountErrorCode,
  accountFormError,
  accountHue,
  accountInitials,
  accountLabel,
  AUTH_CHANGED_EVENT,
  clearAuthLinks,
  emailError,
  forgetBrowserAccount,
  identifierError,
  identifyUnsupported,
  isTransientFailure,
  loadBrowserSavedAccounts,
  loadSessionWithRetry,
  MIN_PASSWORD_LENGTH,
  newPKCE,
  nextSignInStep,
  notifyAuthChanged,
  readAuthLinks,
  rememberBrowserAccount,
  resolveSignInGate,
  signInErrorKey,
  type SignInStep,
} from "./signIn";

// SignInGate shows the sign-in screen instead of the Console when accounts
// exist and this browser has no credential of its own. With no accounts it
// renders the Console straight away, exactly as before accounts existed.
// The desktop app is its machine's own app: it shows sign-in, or the first
// administrator's setup, until the machine is signed in to an account. In
// hosted mode it signs in to the central server like a browser
// (DesktopHosting.tsx).
// A hub's public Console (hosted) greets people who are not signed in with
// its homepage at / and a sign-in page at /sign-in and /sign-up.
export function SignInGate({ children, language = "en", onLanguageChange }: {
  children: ReactNode;
  language?: Language;
  onLanguageChange?: (language: Language) => void;
}) {
  const nativeDesktopAdmin = isLocalDesktop();
  const hostedDesktop = isHostedDesktop();
  const [hosted] = useState(() => window.location.protocol !== "wails:" && isHostedPage());
  const [route, navigate] = useHostedRoute();
  const [session, setSession] = useState<AuthSession | null>(null);
  const [failed, setFailed] = useState(false);
  // A new identity remounts the Console so nothing cached for the previous
  // person survives.
  const [generation, setGeneration] = useState(0);

  const lastAccountID = useRef<string | null>(null);
  // What an emailed link or Google's return put in the address, read once.
  const [links] = useState(() => readAuthLinks(window.location.search));
  const [resetToken, setResetToken] = useState(links.resetToken ?? "");
  const [flash, setFlash] = useState<{ ok: boolean; key: string; message?: string } | null>(() =>
    links.google === "linked" ? { ok: true, key: "auth.googleLinked" } : null);

  useEffect(() => {
    clearAuthLinks();
    if (!links.verifyToken) return;
    api.verifyEmail(links.verifyToken)
      .then(() => setFlash({ ok: true, key: "auth.emailVerified" }))
      .catch((failure) => setFlash({ ok: false, key: signInErrorKey(failure) }));
  }, [links]);

  const check = useCallback(async () => {
    try {
      // The desktop app renders before its in-process API is up (and on first
      // launch, before PostgreSQL is installed): wait for it rather than
      // opening the Console unchecked.
      const next = nativeDesktopAdmin
        ? await loadSessionWithRetry(() => api.authSession(), { attempts: 1200 })
        : hostedDesktop
          ? await loadSessionWithRetry(() => api.authSession(), { attempts: 5 })
          : await api.authSession();
      const accountID = next.account?.id ?? "";
      if (lastAccountID.current !== null && lastAccountID.current !== accountID) {
        setGeneration((value) => value + 1);
      }
      lastAccountID.current = accountID;
      setSession(next);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, [nativeDesktopAdmin, hostedDesktop]);

  useEffect(() => {
    void check();
    // Look again when the tab returns, so a session that ended elsewhere
    // (signed out, disabled, password reset) shows the sign-in screen.
    const onVisible = () => {
      if (document.visibilityState === "visible") void check();
    };
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener(AUTH_CHANGED_EVENT, check);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener(AUTH_CHANGED_EVENT, check);
    };
  }, [check]);

  const state = resolveSignInGate(session, { nativeDesktopAdmin, failed });
  useEffect(() => {
    if (!hosted || state === "checking") return;
    if (state === "open") leaveHostedPath();
    rememberHostedConsole(state === "open");
  }, [hosted, state]);
  // The hosted server cannot be reached: say so rather than opening a
  // Console whose every call fails.
  if (hostedDesktop && failed) return <HostedUnreachable onRetry={() => { setFailed(false); setSession(null); void check(); }} />;
  const hostedFrame = hosted ? { onHome: () => navigate("home") } : undefined;
  if (state === "checking") return hosted ? <HostedSplash /> : <SignInChecking />;
  if (resetToken && !nativeDesktopAdmin) {
    return (
      <SignInScreen resetToken={resetToken} onResetDone={() => setResetToken("")} passwordReset={session?.password_reset}
        hosted={hostedFrame} />
    );
  }
  const initial = links.google === "pending" ? { step: "pending" as SignInStep }
    : links.googleError ? { error: links.googleError } : undefined;
  if (state === "signed-out") {
    const setupAvailable = !session!.accounts_enabled && session!.setup_available;
    // An emailed link or Google's return lands on /: it continues on the
    // sign-in page rather than the homepage.
    const page: HostedRoute = route === "home" && (initial || flash || setupAvailable) ? "sign-in" : route;
    if (hosted && page === "home") {
      return <HostedHome onNavigate={navigate} language={language} onLanguageChange={onLanguageChange} />;
    }
    return (
      <SignInScreen key={hosted ? page : undefined} setupAvailable={setupAvailable}
        googleStartURL={session!.google_start_url} passwordReset={session!.password_reset}
        initial={hosted && page === "sign-up" && !initial ? { step: "create" } : initial} flash={flash}
        hosted={hostedFrame} />
    );
  }
  if (state === "device-sign-in") {
    return (
      <SignInScreen device={session!.device} googleStartURL={session!.device?.google_start_url}
        passwordReset={session!.device?.password_reset} flash={flash} />
    );
  }
  return (
    <>
      {flash && <AuthFlash flash={flash} onClose={() => setFlash(null)} />}
      {links.google === "app" && <BackToAppNotice />}
      <Fragment key={generation}>{children}</Fragment>
    </>
  );
}

// The Mac app answers this link by coming to the front (desktop/main.go).
export const DESKTOP_APP_LINK = "agentmux://auth/google?status=ok";
// Following an app link leaves the page where it is; tests stand in for it.
export const appLink = { open: (link: string) => window.location.assign(link) };

// BackToAppNotice greets a browser that a Google sign-in started in the
// desktop app has just signed in: the app is signed in as well. It tries once
// to switch to the app; browsers may only follow an app link after a click,
// so the button stays for that.
function BackToAppNotice() {
  const { t } = useI18n();
  const [open, setOpen] = useState(true);
  useEffect(() => {
    const timer = window.setTimeout(() => appLink.open(DESKTOP_APP_LINK), 700);
    return () => window.clearTimeout(timer);
  }, []);
  if (!open) return null;
  return (
    <div className="auth-flash auth-app-return" role="status">
      <CheckCircle2 size={15} aria-hidden="true" />
      <span>{t("auth.appSignedInToo")}</span>
      <a className="auth-app-return-open" href={DESKTOP_APP_LINK}>
        <ExternalLink size={13} aria-hidden="true" /> {t("auth.openDesktopApp")}
      </a>
      <button type="button" className="sign-in-forget" aria-label={t("auth.dismiss")} title={t("auth.dismiss")} onClick={() => setOpen(false)}>
        <X size={13} />
      </button>
    </div>
  );
}

// AuthFlash says how an emailed link or a Google link went, over the Console.
function AuthFlash({ flash, onClose }: { flash: { ok: boolean; key: string; message?: string }; onClose: () => void }) {
  const { t } = useI18n();
  return (
    <div className={`auth-flash${flash.ok ? "" : " auth-flash-error"}`} role={flash.ok ? "status" : "alert"}>
      {flash.ok ? <CheckCircle2 size={15} aria-hidden="true" /> : <AlertCircle size={15} aria-hidden="true" />}
      <span>{flash.message ?? t(flash.key)}</span>
      <button type="button" className="sign-in-forget" aria-label={t("auth.dismiss")} title={t("auth.dismiss")} onClick={onClose}>
        <X size={13} />
      </button>
    </div>
  );
}

// SignInFrame is the page around a sign-in card. In the desktop app it also
// switches between Local and Online mode (hostingSwitch). On a hub's
// public Console it is that hub's sign-in page (hosted).
export function SignInFrame({ children, busy, hostingSwitch = false, hosted }: {
  children: ReactNode;
  busy?: boolean;
  hostingSwitch?: boolean;
  hosted?: HostedFrame;
}) {
  if (hosted) return <HostedAuthFrame busy={busy} onHome={hosted.onHome}>{children}</HostedAuthFrame>;
  const desktop = window.location.protocol === "wails:";
  return (
    <div className={`sign-in-screen${desktop ? " sign-in-desktop" : ""}`}>
      <div className="sign-in-column">
        <div className="sign-in-brand">
          <img src="/agentmux-logo.png" alt="" aria-hidden="true" />
          <span>AgentMux</span>
        </div>
        {hostingSwitch && <HostingModeSwitch />}
        <section className="sign-in-card" aria-busy={busy || undefined}>
          {children}
        </section>
      </div>
    </div>
  );
}

// HostedUnreachable is the desktop app in hosted mode when the server does
// not answer.
function HostedUnreachable({ onRetry }: { onRetry: () => void }) {
  const { t } = useI18n();
  return (
    <SignInFrame hostingSwitch>
      <div role="group" aria-labelledby="sign-in-title">
        <header className="sign-in-header">
          <span className="sign-in-icon" aria-hidden="true"><AlertTriangle size={18} /></span>
          <h1 id="sign-in-title">{t("hosting.unreachableTitle")}</h1>
          <p>{t("hosting.unreachableSubtitle", { server: hostedServerName() })}</p>
        </header>
        <div className="sign-in-body">
          <button type="button" className="action sign-in-submit" onClick={onRetry}>
            <RefreshCw size={15} /> {t("hosting.retry")}
          </button>
        </div>
      </div>
    </SignInFrame>
  );
}

// HostedFrame: the screen is a hub's public sign-in page (HostedAuthFrame),
// with a way back to its homepage.
type HostedFrame = { onHome: () => void };

function SignInChecking() {
  return (
    <SignInFrame busy>
      <div className="sign-in-checking"><Loader2 size={18} className="sign-in-spin" aria-hidden="true" /></div>
    </SignInFrame>
  );
}

// The calls a sign-in screen makes: a browser's own, or the machine's when
// the desktop app signs its machine in.
type AccountForm = { login: string; display_name?: string; password: string; email?: string; email_code?: string };
const browserCalls = {
  identify: (login: string) => api.identify(login),
  register: (payload: AccountForm) => api.register(payload),
  signIn: (login: string, password: string) => api.signIn(login, password),
  setup: (payload: AccountForm) => api.setupFirstAdmin(payload),
  forgot: (login: string) => api.forgotPassword(login),
  signupCode: (email: string) => api.requestSignupCode(email),
};
const deviceCalls = {
  identify: (login: string) => api.deviceIdentify(login),
  register: (payload: AccountForm) => api.deviceRegister(payload),
  signIn: (login: string, password: string) => api.deviceSignIn(login, password),
  setup: (payload: AccountForm) => api.deviceSetup(payload),
  forgot: (login: string) => api.deviceForgotPassword(login),
  signupCode: (email: string) => api.deviceRequestSignupCode(email),
};

// failureText says why a sign-in step failed. In Online mode a request that
// got no answer is about the network to the hosted server, not about
// AgentMux running on this machine.
function failureText(failure: unknown, t: (key: string, values?: Record<string, string>) => string, online: boolean): string {
  const key = signInErrorKey(failure);
  if (!online) return t(key);
  if (isTransientFailure(failure)) return t("hosting.requestFailed", { server: hostedServerName() });
  return t(key === "auth.failed" ? "hosting.signInFailed" : key);
}

// How long the desktop app waits for a Google sign-in in the browser, and
// how often it asks whether the browser is done.
const GOOGLE_WAIT_MS = 10 * 60 * 1000;
const GOOGLE_POLL_MS = 2000;

function GoogleMark() {
  return (
    <svg width="15" height="15" viewBox="0 0 48 48" aria-hidden="true">
      <path fill="#FFC107" d="M43.6 20.5H42V20H24v8h11.3C33.7 32.7 29.2 36 24 36c-6.6 0-12-5.4-12-12s5.4-12 12-12c3.1 0 5.9 1.2 8 3.1l5.7-5.7C34 6.1 29.3 4 24 4 12.9 4 4 12.9 4 24s8.9 20 20 20 20-8.9 20-20c0-1.3-.1-2.4-.4-3.5z" />
      <path fill="#FF3D00" d="M6.3 14.7l6.6 4.8C14.7 15.1 19 12 24 12c3.1 0 5.9 1.2 8 3.1l5.7-5.7C34 6.1 29.3 4 24 4 16.3 4 9.7 8.3 6.3 14.7z" />
      <path fill="#4CAF50" d="M24 44c5.2 0 9.9-2 13.4-5.2l-6.2-5.2C29.2 35.1 26.7 36 24 36c-5.2 0-9.6-3.3-11.3-7.9l-6.5 5C9.5 39.6 16.2 44 24 44z" />
      <path fill="#1976D2" d="M43.6 20.5H42V20H24v8h11.3c-.8 2.2-2.2 4.2-4.1 5.6l6.2 5.2C37 39.2 44 34 44 24c0-1.3-.1-2.4-.4-3.5z" />
    </svg>
  );
}

function AccountAvatar({ account, size = 34 }: { account: SavedAccount; size?: number }) {
  return (
    <span
      className="sign-in-avatar"
      aria-hidden="true"
      style={{ width: size, height: size, fontSize: Math.round(size * 0.4), "--avatar-hue": accountHue(account.login) } as CSSProperties}
    >
      {accountInitials(account)}
    </span>
  );
}

function PasswordField({ label, autoComplete, value, onChange, autoFocus }: {
  label: string;
  autoComplete: string;
  value: string;
  onChange: (value: string) => void;
  autoFocus?: boolean;
}) {
  const { t } = useI18n();
  const [shown, setShown] = useState(false);
  return (
    <label className="sign-in-field">
      <span>{label}</span>
      <span className="sign-in-password">
        <input autoFocus={autoFocus} type={shown ? "text" : "password"} autoComplete={autoComplete}
          value={value} onChange={(event) => onChange(event.target.value)} />
        <button type="button" className="sign-in-reveal" aria-pressed={shown}
          aria-label={t(shown ? "auth.hidePassword" : "auth.showPassword")}
          title={t(shown ? "auth.hidePassword" : "auth.showPassword")}
          onClick={() => setShown((value) => !value)}>
          {shown ? <EyeOff size={14} /> : <Eye size={14} />}
        </button>
      </span>
    </label>
  );
}

// SignInScreen offers the accounts saved on this machine (or, in a browser,
// in this browser) first: picking one asks only for its password. Otherwise
// it asks for the login name and checks whether it is registered: a
// registered name goes on to its password, an unknown one to registration,
// which an administrator approves. "Create account" starts there directly.
// With device set it signs this machine in, and where no account exists yet
// and the machine may, it creates the first administrator instead.
export function SignInScreen({
  device, setupAvailable = false, googleStartURL, passwordReset = false, resetToken, onResetDone, initial, flash, hosted,
}: {
  device?: DeviceAccount;
  setupAvailable?: boolean;
  // googleStartURL: where to sign in with Google, when it is offered.
  googleStartURL?: string;
  // passwordReset: a forgotten password can be reset by email.
  passwordReset?: boolean;
  // resetToken: the screen chooses a new password from a reset link.
  resetToken?: string;
  onResetDone?: () => void;
  // initial: where Google's return left off (a pending registration or an
  // error); flash: how an emailed link went.
  initial?: { step?: SignInStep; error?: string };
  flash?: { ok: boolean; key: string; message?: string } | null;
  // hosted: show the screen as a hub's public sign-in page.
  hosted?: HostedFrame;
} = {}) {
  const { t, language } = useI18n();
  const calls = device ? deviceCalls : browserCalls;
  // appGoogle: the desktop app signs in with Google in the system browser and
  // collects the result, for this machine or for the hosted server.
  const hostedDesktop = !device && isHostedDesktop();
  const appGoogle = Boolean(device) || hostedDesktop;
  // node: a machine linked to a hub, which signs in with the hub's account
  // or leaves the hub.
  const node = device?.authority === "hub";
  const hubAccounts: HubAccount[] = device?.hub_accounts ?? [];
  const setupAllowed = device ? device.setup_allowed : setupAvailable;
  const [saved, setSaved] = useState<SavedAccount[]>(() => (node ? [] : device ? device.saved_accounts ?? [] : loadBrowserSavedAccounts()));
  const entry: SignInStep = node ? "hub" : setupAvailable ? "create" : saved.length ? "choose" : "identify";
  const [step, setStep] = useState<SignInStep>(resetToken ? "reset" : initial?.step ?? entry);
  const [login, setLogin] = useState("");
  const [email, setEmail] = useState("");
  // emailCode: the sign-up code mailed to email; codeSentTo is the address
  // it went to, so a changed address asks for a new one.
  const [emailCode, setEmailCode] = useState("");
  const [codeSentTo, setCodeSentTo] = useState("");
  // chosen: the saved account being signed in to, for its name and avatar.
  const [chosen, setChosen] = useState<SavedAccount | null>(null);
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(initial?.error ? t("auth.googleFailed", { message: initial.error }) : "");
  const [notice, setNotice] = useState(flash?.ok ? t(flash.key) : "");
  // googleVerifier: the desktop app waits for this Google sign-in.
  const [googleVerifier, setGoogleVerifier] = useState("");
  const [approvalID, setApprovalID] = useState("");
  const [leaveConfirmed, setLeaveConfirmed] = useState(false);

  // While a hub decides, ask every two seconds whether it has.
  useEffect(() => {
    if (step !== "approval" || !approvalID) return;
    let stopped = false;
    const timer = window.setInterval(async () => {
      try {
        const result = await api.deviceApprovalStatus(approvalID);
        if (!stopped && result.account) {
          window.clearInterval(timer);
          notifyAuthChanged();
        }
      } catch (failure) {
        if (stopped || isTransientFailure(failure)) return;
        window.clearInterval(timer);
        setApprovalID("");
        setStep("hub");
        setError(t(signInErrorKey(failure)));
      }
    }, 2000);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [step, approvalID, t]);

  // While the browser finishes a Google sign-in, ask every two seconds
  // whether the machine may collect it, one question at a time. A dropped
  // request or a busy server is asked again: on some networks a share of
  // requests to the hosted server never arrive, and one of those must not
  // end a sign-in the browser is still finishing.
  useEffect(() => {
    if (step !== "google" || !googleVerifier) return;
    let stopped = false;
    let timer = 0;
    const started = Date.now();
    const poll = async () => {
      if (stopped) return;
      if (Date.now() - started > GOOGLE_WAIT_MS) {
        setGoogleVerifier("");
        setStep(entry);
        setError(t("auth.googleTimedOut"));
        return;
      }
      try {
        const result = device ? await api.deviceGoogleExchange(googleVerifier) : await api.googleExchange(googleVerifier);
        if (stopped) return;
        if (result?.account) {
          notifyAuthChanged();
          return;
        }
      } catch (failure) {
        if (stopped) return;
        if (!isTransientFailure(failure)) {
          setGoogleVerifier("");
          if (accountErrorCode(failure) === "pending") {
            setStep("pending");
            return;
          }
          setStep(entry);
          setError(failureText(failure, t, hostedDesktop));
          return;
        }
      }
      timer = window.setTimeout(() => void poll(), GOOGLE_POLL_MS);
    };
    timer = window.setTimeout(() => void poll(), GOOGLE_POLL_MS);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [step, googleVerifier, entry, t, device, hostedDesktop]);

  // signInWithGoogle goes to Google. A browser goes there itself and comes
  // back signed in; the desktop app opens the system browser and collects
  // the sign-in with a verifier only it holds.
  function signInWithGoogle() {
    if (!googleStartURL) return;
    if (!appGoogle) {
      window.location.assign(googleStartURL);
      return;
    }
    void run(async () => {
      const { verifier, challenge } = await newPKCE();
      const url = new URL(googleStartURL);
      url.searchParams.set("app_challenge", challenge);
      // The browser that finishes it signs in too and offers the way back.
      url.searchParams.set("app_return", "desktop");
      await openExternalURL(url.toString());
      setGoogleVerifier(verifier);
      goTo("google");
    });
  }

  function sendSignupCode() {
    const address = email.trim().toLowerCase();
    if (emailError(address)) {
      setError(t("auth.emailInvalid"));
      return;
    }
    void run(async () => {
      await calls.signupCode(address);
      setCodeSentTo(address);
      setEmailCode("");
      setNotice(t("auth.codeSent", { email: address }));
    });
  }

  function forgot(event: FormEvent) {
    event.preventDefault();
    const name = login.trim().toLowerCase();
    const problem = identifierError(name);
    if (problem) {
      setError(t(problem));
      return;
    }
    void run(async () => {
      await calls.forgot(name);
      setNotice(t("auth.forgotSent"));
    });
  }

  function resetPassword(event: FormEvent) {
    event.preventDefault();
    const problem = accountFormError({ login: "reset", password, confirm }, { passwordRequired: true });
    if (problem) {
      setError(t(problem, { min: String(MIN_PASSWORD_LENGTH) }));
      return;
    }
    void run(async () => {
      const result = await api.resetPassword(resetToken ?? "", password);
      onResetDone?.();
      signedIn(result?.account);
    });
  }

  function goTo(next: SignInStep) {
    setStep(next);
    setPassword("");
    setConfirm("");
    setError("");
  }

  function startOver(next: SignInStep = entry) {
    setNotice("");
    setChosen(null);
    if (next === "identify" || next === "create") setLogin("");
    goTo(next);
  }

  async function run(action: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (failure) {
      const code = accountErrorCode(failure);
      if (code === "registered" && step === "leave") {
        setError(t("auth.leaveNameTaken"));
      } else if (code === "pending") {
        goTo("pending");
      } else if (code === "registered") {
        goTo("password");
        setNotice(t("auth.loginTaken"));
      } else {
        setError(failureText(failure, t, hostedDesktop));
      }
    } finally {
      setBusy(false);
    }
  }

  // signedIn finishes a sign-in: a browser remembers the account (the
  // machine's own list is kept by its AgentMux), and the gate looks again.
  function signedIn(account?: AccountIdentity) {
    if (!device && account) rememberBrowserAccount(account);
    setPassword("");
    setConfirm("");
    notifyAuthChanged();
  }

  // useHubAccount signs in with the hub's account: by password, or by
  // asking a hub signed in as it to approve.
  function signInWithHubAccount(entry: HubAccount, how: "password" | "approval") {
    const account: SavedAccount = { login: entry.account.login, display_name: entry.account.display_name };
    setChosen(account);
    setLogin(account.login);
    setNotice("");
    if (how === "password") {
      goTo("password");
      return;
    }
    void run(async () => {
      const result = await api.deviceRequestApproval(account.login);
      setApprovalID(result.approval.id);
      setStep("approval");
    });
  }

  function leaveHub(event: FormEvent) {
    event.preventDefault();
    const name = login.trim().toLowerCase();
    const problem = accountFormError({ login: name, password, confirm }, { passwordRequired: true });
    if (problem) {
      setError(t(problem, { min: String(MIN_PASSWORD_LENGTH) }));
      return;
    }
    if (!leaveConfirmed) return;
    void run(async () => {
      await api.deviceLeaveHub({ login: name, display_name: displayName.trim() || undefined, password });
      signedIn();
    });
  }

  function choose(account: SavedAccount) {
    setChosen(account);
    setLogin(account.login);
    setNotice("");
    goTo("password");
  }

  async function forget(account: SavedAccount) {
    const rest = saved.filter((entry) => entry.login !== account.login);
    setSaved(rest);
    if (!rest.length) goTo("identify");
    if (device) {
      try {
        await api.deviceForget(account.login);
      } catch {
        // An older daemon cannot forget: the account shows again next time.
      }
    } else {
      forgetBrowserAccount(account.login);
    }
  }

  function identify(event: FormEvent) {
    event.preventDefault();
    const name = login.trim().toLowerCase();
    const problem = identifierError(name);
    if (problem) {
      setError(t(problem));
      return;
    }
    setNotice("");
    void run(async () => {
      try {
        const result = await calls.identify(name);
        setLogin(result.login || name);
        if (result.email) setEmail(result.email);
        setChosen(saved.find((entry) => entry.login === (result.login || name)) ?? null);
        goTo(nextSignInStep(result, { setupAllowed }));
      } catch (failure) {
        if (!identifyUnsupported(failure)) throw failure;
        setLogin(name);
        goTo("password");
      }
    });
  }

  function signIn(event: FormEvent) {
    event.preventDefault();
    if (!password) return;
    void run(async () => {
      const result = await calls.signIn(login, password);
      signedIn(result?.account);
    });
  }

  // register asks for an account, or in the setup step creates the first
  // administrator and signs in with it. In the create step the login name
  // is new too: identify decides which of the two it is.
  function register(event: FormEvent) {
    event.preventDefault();
    const name = login.trim().toLowerCase();
    const problem = accountFormError({ login: name, password, confirm }, { passwordRequired: true });
    if (problem) {
      setError(t(problem, { min: String(MIN_PASSWORD_LENGTH) }));
      return;
    }
    const address = email.trim().toLowerCase();
    if (address && emailError(address)) {
      setError(t("auth.emailInvalid"));
      return;
    }
    // Where this AgentMux sends email, signing up proves the address with
    // the code mailed to it. The first administrator is made before any of
    // that exists.
    const needsCode = passwordReset && step !== "setup" && !(step === "create" && setupAvailable);
    if (needsCode && (!address || codeSentTo !== address || !/^\d{6}$/.test(emailCode.trim()))) {
      setError(t(!address ? "auth.emailRequired" : codeSentTo !== address ? "auth.codeFirst" : "auth.codeWrong"));
      return;
    }
    const payload = {
      login: name, display_name: displayName.trim() || undefined, password, email: address || undefined,
      email_code: needsCode ? emailCode.trim() : undefined,
    };
    void run(async () => {
      let kind: SignInStep = step;
      if (step === "create") {
        setLogin(name);
        try {
          const result = await calls.identify(name);
          kind = nextSignInStep(result, { setupAllowed });
        } catch (failure) {
          if (!identifyUnsupported(failure)) throw failure;
          kind = "register";
        }
        if (kind === "password") {
          goTo("password");
          setNotice(t("auth.loginTaken"));
          return;
        }
        if (kind === "pending" || kind === "closed") {
          goTo(kind);
          return;
        }
      }
      if (kind === "setup") {
        const result = await calls.setup(payload);
        signedIn(result?.account);
        return;
      }
      await calls.register(payload);
      goTo("pending");
    });
  }

  const shownAccount: SavedAccount = chosen ?? { login };
  const who = (
    <div className="sign-in-who">
      <AccountAvatar account={shownAccount} size={32} />
      <span className="sign-in-who-text">
        <strong>{accountLabel(shownAccount)}</strong>
        {shownAccount.display_name && <small>{shownAccount.login}</small>}
      </span>
      <button className="sign-in-link" type="button" disabled={busy} onClick={() => startOver()}>
        {t(node || saved.length ? "auth.switchAccount" : "auth.otherLogin")}
      </button>
    </div>
  );
  const alert = error ? <p className="sign-in-message sign-in-error" role="alert"><AlertCircle size={14} aria-hidden="true" />{error}</p> : null;
  const status = notice ? <p className="sign-in-message" role="status"><Info size={14} aria-hidden="true" />{notice}</p> : null;
  const where = t(device ? "auth.savedOnMachine" : hostedDesktop ? "hosting.savedInApp" : "auth.savedInBrowser");
  const hubMachine = hubAccounts.find((entry) => entry.account.login === login)?.machine || "hub";

  function lastUsed(account: SavedAccount): string {
    const relative = relativeTime(account.last_signed_in_at);
    if (!relative) return "";
    const time = "date" in relative
      ? relative.date.toLocaleDateString(language === "zh" ? "zh-CN" : "en", { month: "short", day: "numeric" })
      : t(relative.key, { count: String(relative.count ?? "") });
    return t("auth.savedLastUsed", { time });
  }

  const googleButton = googleStartURL ? (
    <button type="button" className="ghost-action sign-in-secondary sign-in-google" disabled={busy} onClick={signInWithGoogle}>
      <GoogleMark /> {t("auth.continueWithGoogle")}
    </button>
  ) : null;
  const forgotLink = passwordReset ? (
    <button className="sign-in-link" type="button" disabled={busy} onClick={() => { setNotice(""); goTo("forgot"); }}>
      {t("auth.forgotPassword")}
    </button>
  ) : null;

  let title = t(device ? "auth.deviceTitle" : hostedDesktop ? "hosting.signInTitle" : "auth.title");
  let subtitle = device ? t("auth.deviceSubtitle")
    : hostedDesktop ? t("hosting.signInSubtitle", { server: hostedServerName() }) : t("auth.identifySubtitle");
  let icon: ReactNode = <LogIn size={18} />;
  let body: ReactNode;
  let footer: ReactNode = null;
  let onSubmit: ((event: FormEvent) => void) | undefined;
  switch (step) {
    case "hub":
      title = t("auth.nodeTitle");
      subtitle = t("auth.nodeSubtitle");
      icon = <Network size={18} />;
      body = (
        <>
          {alert}
          {device?.hub_unreachable ? (
            <p className="sign-in-message sign-in-error" role="alert"><AlertCircle size={14} aria-hidden="true" />{t("auth.hubUnreachable")}</p>
          ) : hubAccounts.length === 0 ? (
            <p className="sign-in-message" role="status"><Info size={14} aria-hidden="true" />{t("auth.hubNotSignedIn")}</p>
          ) : null}
          {hubAccounts.length > 0 && (
            <ul className="sign-in-accounts sign-in-hub-accounts" aria-label={t("auth.hubAccountsTitle")}>
              {hubAccounts.map((entry) => {
                const account: SavedAccount = { login: entry.account.login, display_name: entry.account.display_name };
                return (
                  <li key={entry.account.id}>
                    <div className="sign-in-hub-account">
                      <AccountAvatar account={account} />
                      <span className="sign-in-account-text">
                        <strong>{accountLabel(account)}</strong>
                        <small>{t("auth.hubAccountOn", { login: account.login, machine: entry.machine || "hub" })}</small>
                      </span>
                    </div>
                    <div className="sign-in-hub-actions">
                      <button type="button" className="action" disabled={busy} onClick={() => signInWithHubAccount(entry, "password")}>
                        <KeyRound size={14} /> {t("auth.usePassword")}
                      </button>
                      <button type="button" className="ghost-action" disabled={busy} onClick={() => signInWithHubAccount(entry, "approval")}>
                        {busy ? <Loader2 size={14} className="sign-in-spin" /> : <ShieldCheck size={14} />} {t("auth.askHub")}
                      </button>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
          <div className="sign-in-divider"><span>{t("auth.or")}</span></div>
          <button type="button" className="ghost-action sign-in-secondary" disabled={busy}
            onClick={() => { startOver("leave"); setLeaveConfirmed(false); }}>
            <Unlink size={14} /> {t("auth.useOther")}
          </button>
          <p className="sign-in-hint"><Info size={14} aria-hidden="true" /><span>{t("auth.otherAccountLeavesHub")}</span></p>
        </>
      );
      break;
    case "approval":
      title = t("auth.approvalTitle");
      subtitle = t("auth.approvalSubtitle", { machine: hubMachine, name: accountLabel(shownAccount) });
      icon = <ShieldCheck size={18} />;
      body = (
        <>
          {who}
          <div className="sign-in-waiting" role="status">
            <Loader2 size={18} className="sign-in-spin" aria-hidden="true" />
            <span>{t("auth.approvalWaiting")}</span>
          </div>
          <button type="button" className="ghost-action sign-in-secondary" onClick={() => { setApprovalID(""); startOver(); }}>
            <ArrowLeft size={14} /> {t("auth.cancel")}
          </button>
        </>
      );
      break;
    case "leave":
      title = t("auth.leaveTitle");
      subtitle = t("auth.leaveSubtitle");
      icon = <Unlink size={18} />;
      onSubmit = leaveHub;
      body = (
        <>
          <div className="sign-in-warning" role="note">
            <AlertTriangle size={15} aria-hidden="true" />
            <span>
              <strong>{t("auth.leaveWarningTitle")}</strong>
              <small>{t("auth.leaveWarning")}</small>
            </span>
          </div>
          {alert}
          <label className="sign-in-field">
            <span>{t("auth.login")}</span>
            <input autoFocus autoCapitalize="none" autoComplete="username" spellCheck={false}
              placeholder={t("auth.loginPlaceholder")}
              value={login} onChange={(event) => setLogin(event.target.value)} />
            <small>{t("auth.leaveLoginRules")}</small>
          </label>
          <label className="sign-in-field">
            <span>{t("accounts.displayName")} <em>{t("auth.optional")}</em></span>
            <input autoComplete="name" value={displayName} onChange={(event) => setDisplayName(event.target.value)} />
          </label>
          <PasswordField label={t("auth.password")} autoComplete="new-password" value={password} onChange={setPassword} />
          <PasswordField label={t("auth.confirmPassword")} autoComplete="new-password" value={confirm} onChange={setConfirm} />
          <label className="sign-in-check">
            <input type="checkbox" checked={leaveConfirmed} onChange={(event) => setLeaveConfirmed(event.target.checked)} />
            <span>{t("auth.leaveConfirm")}</span>
          </label>
          <button className="action sign-in-submit sign-in-danger" type="submit"
            disabled={busy || !leaveConfirmed || !login.trim() || !password || !confirm}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <Unlink size={15} />}
            {t(busy ? "auth.leaving" : "auth.leaveSubmit")}
          </button>
        </>
      );
      footer = (
        <button className="sign-in-link sign-in-back" type="button" onClick={() => startOver()}>
          <ArrowLeft size={13} /> {t("auth.backToHub")}
        </button>
      );
      break;
    case "choose":
      title = t("auth.savedTitle");
      subtitle = t(device ? "auth.savedSubtitleMachine" : "auth.savedSubtitleBrowser");
      icon = <UsersRound size={18} />;
      body = (
        <>
          <div className="sign-in-local" role="note">
            {device ? <Laptop size={15} aria-hidden="true" /> : <HardDrive size={15} aria-hidden="true" />}
            <span>
              <strong>{where}</strong>
              <small>{t(device ? "auth.savedLocalHintMachine" : "auth.savedLocalHintBrowser")}</small>
            </span>
          </div>
          <ul className="sign-in-accounts" aria-label={where}>
            {saved.map((account, index) => (
              <li key={account.login}>
                <button type="button" className="sign-in-account" autoFocus={index === 0} onClick={() => choose(account)}>
                  <AccountAvatar account={account} />
                  <span className="sign-in-account-text">
                    <strong>{accountLabel(account)}</strong>
                    <small>
                      {account.display_name ? account.login : ""}
                      {account.display_name && lastUsed(account) ? " · " : ""}
                      {lastUsed(account)}
                    </small>
                  </span>
                  <ChevronRight size={15} className="sign-in-account-go" aria-hidden="true" />
                </button>
                <button type="button" className="sign-in-forget"
                  aria-label={t("auth.savedForget", { name: accountLabel(account) })}
                  title={t("auth.savedForget", { name: accountLabel(account) })}
                  onClick={() => void forget(account)}>
                  <X size={13} />
                </button>
              </li>
            ))}
          </ul>
          <div className="sign-in-divider"><span>{t("auth.or")}</span></div>
          <div className="sign-in-choices">
            <button type="button" className="ghost-action" onClick={() => startOver("identify")}>
              <UserRound size={14} /> {t("auth.useOther")}
            </button>
            <button type="button" className="ghost-action" onClick={() => startOver("create")}>
              <UserPlus size={14} /> {t("auth.createAccount")}
            </button>
          </div>
          {googleButton}
        </>
      );
      break;
    case "identify":
      onSubmit = identify;
      body = (
        <>
          {alert}
          {status}
          <label className="sign-in-field">
            <span>{t("auth.identifier")}</span>
            <input autoFocus autoCapitalize="none" autoComplete="username" spellCheck={false} inputMode="email"
              placeholder={t("auth.identifierPlaceholder")}
              value={login} onChange={(event) => setLogin(event.target.value)} />
          </label>
          <button className="action sign-in-submit" type="submit" disabled={busy || !login.trim()}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : null}
            {t(busy ? "auth.checking" : "auth.continue")}
            {busy ? null : <ArrowRight size={15} />}
          </button>
          {googleButton && <div className="sign-in-divider"><span>{t("auth.or")}</span></div>}
          {googleButton}
          <div className="sign-in-divider"><span>{t("auth.noAccountPrompt")}</span></div>
          <button className="ghost-action sign-in-secondary" type="button" onClick={() => startOver("create")}>
            <UserPlus size={14} /> {t("auth.createAccount")}
          </button>
        </>
      );
      footer = saved.length > 0 ? (
        <button className="sign-in-link sign-in-back" type="button" onClick={() => startOver("choose")}>
          <ArrowLeft size={13} /> {t("auth.backToSaved")}
        </button>
      ) : null;
      break;
    case "password":
      title = t("auth.passwordTitle");
      subtitle = t("auth.passwordSubtitle");
      icon = <KeyRound size={18} />;
      onSubmit = signIn;
      body = (
        <>
          {who}
          {alert}
          {status}
          {/* The login name rides along so password managers file the
              password under it. */}
          <input type="text" autoComplete="username" value={login} readOnly hidden />
          <PasswordField autoFocus label={t("auth.password")} autoComplete="current-password" value={password} onChange={setPassword} />
          <button className="action sign-in-submit" type="submit" disabled={busy || !password}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <LogIn size={15} />}
            {t(busy ? "auth.signingIn" : "auth.signIn")}
          </button>
          {forgotLink && <p className="sign-in-footer">{forgotLink}</p>}
        </>
      );
      break;
    case "forgot":
      title = t("auth.forgotTitle");
      subtitle = t("auth.forgotSubtitle");
      icon = <Mail size={18} />;
      onSubmit = forgot;
      body = (
        <>
          {alert}
          {status}
          <label className="sign-in-field">
            <span>{t("auth.identifier")}</span>
            <input autoFocus autoCapitalize="none" autoComplete="username" spellCheck={false} inputMode="email"
              placeholder={t("auth.identifierPlaceholder")}
              value={login} onChange={(event) => setLogin(event.target.value)} />
          </label>
          <button className="action sign-in-submit" type="submit" disabled={busy || !login.trim()}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <Mail size={15} />}
            {t(busy ? "auth.forgotSending" : "auth.forgotSubmit")}
          </button>
        </>
      );
      footer = (
        <button className="sign-in-link sign-in-back" type="button" onClick={() => startOver()}>
          <ArrowLeft size={13} /> {t("auth.backToSignIn")}
        </button>
      );
      break;
    case "reset":
      title = t("auth.resetTitle");
      subtitle = t("auth.resetSubtitle");
      icon = <KeyRound size={18} />;
      onSubmit = resetPassword;
      body = (
        <>
          {alert}
          <PasswordField autoFocus label={t("auth.newPassword")} autoComplete="new-password" value={password} onChange={setPassword} />
          <PasswordField label={t("auth.confirmPassword")} autoComplete="new-password" value={confirm} onChange={setConfirm} />
          <button className="action sign-in-submit" type="submit" disabled={busy || !password || !confirm}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <KeyRound size={15} />}
            {t(busy ? "auth.signingIn" : "auth.resetSubmit")}
          </button>
        </>
      );
      footer = (
        <button className="sign-in-link sign-in-back" type="button" onClick={() => { onResetDone?.(); startOver(); }}>
          <ArrowLeft size={13} /> {t("auth.backToSignIn")}
        </button>
      );
      break;
    case "google":
      title = t("auth.googleWaitingTitle");
      subtitle = t("auth.googleWaiting");
      icon = <GoogleMark />;
      body = (
        <>
          {alert}
          <div className="sign-in-waiting" role="status">
            <Loader2 size={18} className="sign-in-spin" aria-hidden="true" />
            <span>{t("auth.googleWaitingHint")}</span>
          </div>
          <button type="button" className="ghost-action sign-in-secondary" onClick={() => { setGoogleVerifier(""); startOver(); }}>
            <ArrowLeft size={14} /> {t("auth.cancel")}
          </button>
        </>
      );
      break;
    case "create":
    case "register":
    case "setup": {
      const creating = step === "create";
      const first = creating && setupAvailable;
      title = t(step === "setup" || first ? "accounts.setupTitle" : "auth.registerTitle");
      subtitle = first
        ? t("auth.firstAccountSubtitle")
        : creating
        ? device ? t("auth.createSubtitleMachine") : hostedDesktop ? t("hosting.createSubtitle", { server: hostedServerName() }) : t("auth.createSubtitle")
        : t(step === "setup" ? "auth.setupSubtitle" : "auth.registerSubtitle", { login });
      icon = <UserPlus size={18} />;
      onSubmit = register;
      body = (
        <>
          {creating ? null : who}
          {alert}
          {creating ? (
            <label className="sign-in-field">
              <span>{t("auth.login")}</span>
              <input autoFocus autoCapitalize="none" autoComplete="username" spellCheck={false}
                placeholder={t("auth.loginPlaceholder")}
                value={login} onChange={(event) => setLogin(event.target.value)} />
              <small>{t("auth.loginRules")}</small>
            </label>
          ) : (
            <input type="text" autoComplete="username" value={login} readOnly hidden />
          )}
          <label className="sign-in-field">
            <span>{t("accounts.displayName")} <em>{t("auth.optional")}</em></span>
            <input autoFocus={!creating} autoComplete="name" value={displayName} onChange={(event) => setDisplayName(event.target.value)} />
          </label>
          {step !== "setup" && !first && (
            <label className="sign-in-field">
              <span>{t("auth.email")} {passwordReset ? null : <em>{t("auth.optional")}</em>}</span>
              <span className="sign-in-code-row">
                <input type="email" autoCapitalize="none" autoComplete="email" spellCheck={false}
                  value={email} onChange={(event) => setEmail(event.target.value)} />
                {passwordReset && (
                  <button type="button" className="ghost-action" disabled={busy || !email.trim()} onClick={sendSignupCode}>
                    {t(codeSentTo && codeSentTo === email.trim().toLowerCase() ? "auth.codeResend" : "auth.codeSend")}
                  </button>
                )}
              </span>
              <small>{t(passwordReset ? "auth.codeHint" : "auth.emailHint")}</small>
            </label>
          )}
          {step !== "setup" && !first && passwordReset && codeSentTo && codeSentTo === email.trim().toLowerCase() && (
            <label className="sign-in-field">
              <span>{t("auth.code")}</span>
              <input autoComplete="one-time-code" inputMode="numeric" maxLength={6} spellCheck={false}
                value={emailCode} onChange={(event) => setEmailCode(event.target.value.replace(/\D/g, ""))} />
            </label>
          )}
          {status}
          <PasswordField label={t("auth.password")} autoComplete="new-password" value={password} onChange={setPassword} />
          <PasswordField label={t("auth.confirmPassword")} autoComplete="new-password" value={confirm} onChange={setConfirm} />
          <button className="action sign-in-submit" type="submit" disabled={busy || !password || !confirm || (creating && !login.trim())}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <UserPlus size={15} />}
            {t(busy ? "auth.registering" : step === "setup" ? "accounts.setupConfirm" : creating ? "auth.createAccount" : "auth.register")}
          </button>
          <p className="sign-in-hint">
            <ShieldCheck size={14} aria-hidden="true" />
            <span>{t(first ? "auth.setupHint" : creating && !hostedDesktop ? "auth.createHint" : step === "setup" ? "auth.setupHint" : "auth.registerHint")}</span>
          </p>
        </>
      );
      if (creating && !first && googleButton) {
        body = (
          <>
            {body}
            <div className="sign-in-divider"><span>{t("auth.or")}</span></div>
            {googleButton}
          </>
        );
      }
      footer = creating && !first ? (
        <p className="sign-in-footer">
          {t("auth.haveAccountPrompt")}{" "}
          <button className="sign-in-link" type="button" onClick={() => startOver()}>{t("auth.signIn")}</button>
        </p>
      ) : null;
      break;
    }
    case "pending":
      title = t("auth.pendingTitle");
      subtitle = t("auth.pendingSubtitle", { login });
      icon = <Clock size={18} />;
      body = (
        <>
          <p className="sign-in-message" role="status"><Info size={14} aria-hidden="true" />{t("auth.pendingHint")}</p>
          <button className="action sign-in-submit" type="button" onClick={() => goTo("password")}>
            <LogIn size={15} /> {t("auth.pendingRetry")}
          </button>
          <button className="ghost-action sign-in-secondary" type="button" onClick={() => startOver()}>
            <ArrowLeft size={14} /> {t(node || saved.length ? "auth.switchAccount" : "auth.otherLogin")}
          </button>
        </>
      );
      break;
    case "closed":
      title = t("auth.closedTitle");
      subtitle = t(device?.authority === "hub" ? "auth.closedHubSubtitle" : "auth.closedSubtitle");
      icon = <Info size={18} />;
      body = (
        <button className="ghost-action sign-in-secondary" type="button" onClick={() => startOver()}>
          <ArrowLeft size={14} /> {t("auth.otherLogin")}
        </button>
      );
      break;
  }

  const content = (
    <>
      <header className="sign-in-header">
        <span className="sign-in-icon" aria-hidden="true">{icon}</span>
        <h1 id="sign-in-title">{title}</h1>
        <p>{subtitle}</p>
      </header>
      <div className="sign-in-body">{body}</div>
      {footer && <div className="sign-in-card-footer">{footer}</div>}
    </>
  );
  return (
    <SignInFrame busy={busy} hostingSwitch hosted={hosted}>
      {onSubmit ? (
        <form key={step} onSubmit={onSubmit} aria-labelledby="sign-in-title" noValidate>{content}</form>
      ) : (
        <div key={step} role="group" aria-labelledby="sign-in-title">{content}</div>
      )}
    </SignInFrame>
  );
}
