import { useSyncExternalStore } from "react";
import {
  checkDesktopUpdate,
  installDesktopUpdate,
  isDesktopApp,
  openExternalURL,
  type DesktopUpdateStatus,
} from "./api";

export const STARTUP_UPDATE_CHECK_DELAY_MS = 3_000;
export const AUTO_UPDATE_CHECK_INTERVAL_MS = 6 * 60 * 60 * 1000;
const DISMISSED_UPDATE_VERSION_KEY = "agentmux:dismissed-update-version";

export type AppUpdatePhase = "idle" | "checking" | "installing" | "error";

export interface AppUpdateState {
  status: DesktopUpdateStatus | null;
  phase: AppUpdatePhase;
  error: string;
  dismissedVersion: string;
}

function readDismissedVersion(): string {
  try {
    return (localStorage.getItem(DISMISSED_UPDATE_VERSION_KEY) ?? "").replace(/^v/, "").trim();
  } catch {
    return "";
  }
}

function writeDismissedVersion(version: string): void {
  try {
    if (version) {
      localStorage.setItem(DISMISSED_UPDATE_VERSION_KEY, version);
    } else {
      localStorage.removeItem(DISMISSED_UPDATE_VERSION_KEY);
    }
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

const listeners = new Set<() => void>();
let state: AppUpdateState = {
  status: null,
  phase: "idle",
  error: "",
  dismissedVersion: readDismissedVersion(),
};
let lastCheckedAt = 0;
let inFlightCheck: Promise<DesktopUpdateStatus | null> | null = null;

function setState(next: AppUpdateState): void {
  state = next;
  listeners.forEach((listener) => listener());
}

export function getAppUpdateState(): AppUpdateState {
  return state;
}

export function subscribeAppUpdate(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useAppUpdate(): AppUpdateState {
  return useSyncExternalStore(subscribeAppUpdate, getAppUpdateState, getAppUpdateState);
}

export function dismissAppUpdate(version: string): void {
  const normalized = version.replace(/^v/, "").trim();
  writeDismissedVersion(normalized);
  setState({ ...state, dismissedVersion: normalized });
}

export async function checkAppUpdate(
  currentVersion: string,
  options?: { force?: boolean; silent?: boolean; intervalMs?: number },
): Promise<DesktopUpdateStatus | null> {
  const force = Boolean(options?.force);
  const silent = Boolean(options?.silent);
  const intervalMs = options?.intervalMs ?? AUTO_UPDATE_CHECK_INTERVAL_MS;

  if (state.phase === "installing") {
    return state.status;
  }
  if (inFlightCheck) {
    return inFlightCheck;
  }
  if (!force && lastCheckedAt > 0 && Date.now() - lastCheckedAt < intervalMs) {
    return state.status;
  }

  if (!silent) {
    setState({ ...state, phase: "checking", error: "" });
  }

  const task = (async () => {
    try {
      const nextStatus = await checkDesktopUpdate(currentVersion, { force });
      lastCheckedAt = Date.now();
      setState({
        ...state,
        status: nextStatus,
        phase: state.phase === "installing" ? "installing" : "idle",
        error: silent ? state.error : "",
      });
      return nextStatus;
    } catch (checkError) {
      if (!silent) {
        setState({
          ...state,
          phase: "error",
          error: checkError instanceof Error ? checkError.message : String(checkError),
        });
      }
      return null;
    } finally {
      inFlightCheck = null;
    }
  })();

  inFlightCheck = task;
  return task;
}

export async function applyAppUpdate(): Promise<DesktopUpdateStatus | null> {
  const current = state.status;
  if (!current || state.phase === "installing") {
    return current;
  }
  if (!current.supported) {
    if (current.release_url) {
      await openExternalURL(current.release_url);
    }
    return current;
  }

  setState({ ...state, phase: "installing", error: "" });
  try {
    const installed = await installDesktopUpdate();
    setState({
      ...state,
      status: installed,
      phase: installed.restarting ? "installing" : "idle",
      error: "",
    });
    return installed;
  } catch (installError) {
    setState({
      ...state,
      phase: "error",
      error: installError instanceof Error ? installError.message : String(installError),
    });
    return null;
  }
}

export function startAutoAppUpdateChecks({
  enabled,
  resolveCurrentVersion,
  initialDelayMs = STARTUP_UPDATE_CHECK_DELAY_MS,
  intervalMs = AUTO_UPDATE_CHECK_INTERVAL_MS,
}: {
  enabled: boolean;
  resolveCurrentVersion: () => Promise<string>;
  initialDelayMs?: number;
  intervalMs?: number;
}): () => void {
  if (!enabled) {
    return () => {};
  }
  let active = true;
  const runCheck = async () => {
    if (!active) return;
    if (navigator.onLine === false || document.visibilityState === "hidden") return;
    try {
      const currentVersion = await resolveCurrentVersion();
      if (!active) return;
      if (!isDesktopApp() && !currentVersion.trim()) return;
      await checkAppUpdate(currentVersion, { force: false, silent: true, intervalMs });
    } catch {
      // Background startup checks never surface transient network or startup errors.
    }
  };
  const maybeCheckOnResume = () => {
    if (!active || document.visibilityState === "hidden") return;
    if (lastCheckedAt === 0 || Date.now() - lastCheckedAt >= intervalMs) {
      void runCheck();
    }
  };

  const startupTimer = window.setTimeout(() => void runCheck(), initialDelayMs);
  const periodicTimer = window.setInterval(() => void runCheck(), intervalMs);
  document.addEventListener("visibilitychange", maybeCheckOnResume);
  window.addEventListener("online", maybeCheckOnResume);

  return () => {
    active = false;
    window.clearTimeout(startupTimer);
    window.clearInterval(periodicTimer);
    document.removeEventListener("visibilitychange", maybeCheckOnResume);
    window.removeEventListener("online", maybeCheckOnResume);
  };
}

export function resetAppUpdateStateForTest(): void {
  lastCheckedAt = 0;
  inFlightCheck = null;
  state = {
    status: null,
    phase: "idle",
    error: "",
    dismissedVersion: readDismissedVersion(),
  };
  listeners.forEach((listener) => listener());
}
