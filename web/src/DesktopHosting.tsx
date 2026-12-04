import { ArrowRight, Cloud, Laptop, Loader2, AlertCircle } from "lucide-react";
import { useState, type ReactNode } from "react";
import {
  desktopHostingStatus,
  hostedServerName,
  isDesktopApp,
  isHostedDesktop,
  setDesktopHosting,
  type DesktopHostingMode,
  type DesktopHostingStatus,
} from "./api";
import { confirmAction } from "./components/ConfirmDialog";
import { useI18n } from "./i18n";
import { SignInFrame } from "./SignInGate";

// Where the desktop app's AgentMux runs: Local mode, on this Mac with its own
// database and local accounts, or Online mode, on the central server with an
// account registered there. The app asks at first start; Settings and the
// sign-in screen switch at any time.

type Mode = Exclude<DesktopHostingMode, "">;

// HostingGate asks where AgentMux runs before the desktop app shows anything
// else, the first time it starts. Browsers and apps that already chose pass
// straight through.
export function HostingGate({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<DesktopHostingStatus | null>(() => desktopHostingStatus());
  if (!isDesktopApp() || !status || status.mode !== "") return <>{children}</>;
  return <HostingChooser status={status} onChosen={setStatus} />;
}

function HostingChooser({ status, onChosen }: { status: DesktopHostingStatus; onChosen: (status: DesktopHostingStatus) => void }) {
  const { t } = useI18n();
  const hostedAvailable = Boolean(status.hosted_url) && !status.error;
  const [mode, setMode] = useState<Mode>("local");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const server = hostedServerName(status);

  async function choose() {
    setBusy(true);
    setError("");
    try {
      onChosen(await setDesktopHosting(mode));
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : String(failure));
      setBusy(false);
    }
  }

  const options: { id: Mode; icon: ReactNode; title: string; detail: string; disabled?: boolean }[] = [
    { id: "local", icon: <Laptop size={18} />, title: t("hosting.localTitle"), detail: t("hosting.localDetail") },
    {
      id: "hosted", icon: <Cloud size={18} />, title: t("hosting.hostedTitle"),
      detail: hostedAvailable ? t("hosting.hostedDetail", { server }) : t("hosting.hostedUnavailable", { message: status.error ?? "" }),
      disabled: !hostedAvailable,
    },
  ];

  return (
    <SignInFrame busy={busy}>
      <div role="group" aria-labelledby="hosting-title">
        <header className="sign-in-header">
          <h1 id="hosting-title">{t("hosting.chooseTitle")}</h1>
          <p>{t("hosting.chooseSubtitle")}</p>
        </header>
        <div className="sign-in-body">
          <div className="hosting-options" role="radiogroup" aria-labelledby="hosting-title">
            {options.map((option) => (
              <button key={option.id} type="button" role="radio" aria-checked={mode === option.id}
                className={`hosting-option${mode === option.id ? " selected" : ""}`}
                disabled={busy || option.disabled} onClick={() => setMode(option.id)}>
                <span className="hosting-option-icon" aria-hidden="true">{option.icon}</span>
                <span className="hosting-option-text">
                  <strong>{option.title}</strong>
                  <small>{option.detail}</small>
                </span>
              </button>
            ))}
          </div>
          {error && <p className="sign-in-message sign-in-error" role="alert"><AlertCircle size={14} aria-hidden="true" />{error}</p>}
          <button type="button" className="action sign-in-submit" disabled={busy} onClick={() => void choose()}>
            {busy ? <Loader2 size={15} className="sign-in-spin" /> : <ArrowRight size={15} />} {t("hosting.continue")}
          </button>
          <p className="sign-in-footer hosting-later">{t("hosting.switchLater")}</p>
        </div>
      </div>
    </SignInFrame>
  );
}

// switchDesktopHosting asks before switching, switches, and reloads the
// Console for the new place. It returns an error message, or "" when the
// person changed their mind.
export async function switchDesktopHosting(
  mode: Mode,
  t: (key: string, values?: Record<string, string>) => string,
): Promise<string> {
  const server = hostedServerName();
  const message = mode === "hosted" ? t("hosting.toHostedConfirm", { server }) : t("hosting.toLocalConfirm", { server });
  const accepted = await confirmAction(message, {
    title: t(mode === "hosted" ? "hosting.toHostedTitle" : "hosting.toLocalTitle"),
    confirmLabel: t(mode === "hosted" ? "hosting.useHosted" : "hosting.useLocal"),
  });
  if (!accepted) return "";
  try {
    await setDesktopHosting(mode);
  } catch (failure) {
    return failure instanceof Error ? failure.message : String(failure);
  }
  window.location.reload();
  return "";
}

// HostingModeSwitch sits above the desktop app's sign-in card: Local mode
// (accounts and passwords kept on this Mac) or Online mode (an account
// registered on the hosted server), with a way to switch.
export function HostingModeSwitch() {
  const { t } = useI18n();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const status = desktopHostingStatus();
  if (!isDesktopApp() || !status || status.mode === "") return null;
  const current: Mode = isHostedDesktop() ? "hosted" : "local";
  const server = hostedServerName(status);
  const onlineAvailable = current === "hosted" || (Boolean(status.hosted_url) && !status.error);

  async function switchTo(mode: Mode) {
    if (mode === current || busy) return;
    setBusy(true);
    setError(await switchDesktopHosting(mode, t));
    setBusy(false);
  }

  const modes: { id: Mode; icon: ReactNode; label: string; disabled: boolean; title?: string }[] = [
    { id: "local", icon: <Laptop size={14} aria-hidden="true" />, label: t("hosting.localTitle"), disabled: false },
    {
      id: "hosted", icon: <Cloud size={14} aria-hidden="true" />, label: t("hosting.hostedTitle"), disabled: !onlineAvailable,
      title: onlineAvailable ? undefined : t("hosting.hostedUnavailable", { message: status.error ?? "" }),
    },
  ];
  const caption = current === "hosted"
    ? t("hosting.modeHostedCaption", { server })
    : onlineAvailable ? t("hosting.modeLocalCaption") : t("hosting.hostedUnavailable", { message: status.error ?? "" });

  return (
    <div className="hosting-mode">
      <div className="hosting-mode-switch" role="radiogroup" aria-label={t("hosting.modeLabel")} aria-busy={busy || undefined}>
        {modes.map((mode) => (
          <button key={mode.id} type="button" role="radio" aria-checked={current === mode.id}
            className={current === mode.id ? "active" : undefined} title={mode.title}
            disabled={mode.disabled || (busy && current !== mode.id)} onClick={() => void switchTo(mode.id)}>
            {busy && current !== mode.id ? <Loader2 size={14} className="sign-in-spin" aria-hidden="true" /> : mode.icon}
            <span>{mode.label}</span>
          </button>
        ))}
      </div>
      <p className="hosting-mode-caption">{caption}</p>
      {error && <p className="sign-in-message sign-in-error" role="alert"><AlertCircle size={14} aria-hidden="true" />{error}</p>}
    </div>
  );
}

// HostingSettings shows and switches where AgentMux runs, in Settings.
export function HostingSettings() {
  const { t } = useI18n();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const status = desktopHostingStatus();
  if (!isDesktopApp() || !status || status.mode === "") return null;
  const hosted = status.mode === "hosted";
  const server = hostedServerName(status);
  const canSwitch = hosted || (Boolean(status.hosted_url) && !status.error);

  async function switchMode() {
    setBusy(true);
    setError(await switchDesktopHosting(hosted ? "local" : "hosted", t));
    setBusy(false);
  }

  return (
    <section className="settings-group" aria-labelledby="settings-hosting">
      <header className="settings-heading"><h2 id="settings-hosting">{t("hosting.settingsTitle")}</h2></header>
      <div className="settings-row">
        <span className="settings-row-copy">
          <strong>{hosted ? t("hosting.hostedTitle") : t("hosting.localTitle")}</strong>
          <small>{hosted ? t("hosting.hostedCurrent", { server }) : t("hosting.localCurrent")}</small>
        </span>
        {canSwitch && (
          <button type="button" className="ghost-action" disabled={busy} onClick={() => void switchMode()}>
            {busy ? <Loader2 size={14} className="sign-in-spin" /> : hosted ? <Laptop size={14} /> : <Cloud size={14} />}
            {t(hosted ? "hosting.useLocal" : "hosting.useHosted")}
          </button>
        )}
      </div>
      {!hosted && status.error && <p className="preference-error" role="alert">{t("hosting.hostedUnavailable", { message: status.error })}</p>}
      {error && <p className="preference-error" role="alert">{error}</p>}
    </section>
  );
}
