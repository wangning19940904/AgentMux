// Wails desktop bridge: native directory picker, login-item management and
// external URL opening with browser fallbacks.
import type {
  DesktopHostingMode,
  DesktopHostingStatus,
  DesktopUpdateStatus,
  DiscoveredRemoteHost,
  LaunchAtLoginStatus,
  LocalSSHSetupRequest,
  LocalSSHSetupResult,
} from "./types";

const LATEST_RELEASE_API = "https://api.github.com/repos/wangning19940904/AgentMux/releases/latest";
const BROWSER_RELEASE_CACHE_KEY = "agentmux:release-check:v1";
const BROWSER_RELEASE_CACHE_TTL_MS = 15 * 60 * 1000;

interface CachedBrowserRelease {
  checkedAt: number;
  etag?: string;
  latestVersion: string;
  releaseUrl?: string;
  publishedAt?: string;
}

export interface CheckDesktopUpdateOptions {
  force?: boolean;
}

export async function selectSystemDirectory(defaultDirectory = ""): Promise<{ path: string }> {
  const picker = window.go?.main?.App?.SelectDirectory;
  if (!picker) {
    throw new Error("desktop directory picker unavailable");
  }
  const path = await picker(defaultDirectory);
  return { path };
}

export function isDesktopApp(): boolean {
  return (
    window.location.hostname.toLowerCase() === "wails.localhost" ||
    Boolean(window.go?.main?.App)
  );
}

// Where the desktop app's AgentMux runs: on this machine ("local") or on the
// central server ("hosted"); "" until the first choice. Read once before the
// Console renders (loadDesktopHosting), so the checks below are synchronous.
let desktopHosting: DesktopHostingStatus | null = null;

export async function loadDesktopHosting(): Promise<DesktopHostingStatus | null> {
  const get = window.go?.main?.App?.GetHosting;
  if (!get) {
    desktopHosting = null;
    return null;
  }
  try {
    desktopHosting = await get();
  } catch {
    // An app from before hosting modes runs AgentMux on this machine.
    desktopHosting = { mode: "local", hosted_url: "", local_running: true };
  }
  return desktopHosting;
}

export function desktopHostingStatus(): DesktopHostingStatus | null {
  return desktopHosting;
}

// isHostedDesktop: the desktop app uses AgentMux on the central server, so
// the Console signs in like a browser and nothing is this machine's own.
export function isHostedDesktop(): boolean {
  return isDesktopApp() && desktopHosting?.mode === "hosted";
}

// isLocalDesktop: the desktop app runs AgentMux on this machine and acts as
// its own administrator (the machine's device account).
export function isLocalDesktop(): boolean {
  return window.location.protocol === "wails:" && !isHostedDesktop();
}

// setDesktopHosting saves the choice and switches to it: hosted stops
// AgentMux on this machine, local starts it. Callers reload the Console.
export async function setDesktopHosting(mode: Exclude<DesktopHostingMode, "">): Promise<DesktopHostingStatus> {
  const set = window.go?.main?.App?.SetHosting;
  if (!set) throw new Error("hosting modes need the AgentMux desktop app");
  desktopHosting = await set(mode);
  return desktopHosting;
}

// hostedServerName is the hosted server's host name, for display.
export function hostedServerName(status: DesktopHostingStatus | null = desktopHosting): string {
  if (!status?.hosted_url) return "";
  try {
    return new URL(status.hosted_url).host;
  } catch {
    return status.hosted_url;
  }
}

// canSetUpFromThisComputer: the hub runs on a server, and this desktop app
// can reach hosts in this computer's ~/.ssh/config to set them up for it.
export function canSetUpFromThisComputer(): boolean {
  return isHostedDesktop() && Boolean(window.go?.main?.App?.SetUpSSHHostFromThisComputer);
}

// listLocalSSHHosts lists the hosts in this computer's ~/.ssh/config.
export async function listLocalSSHHosts(): Promise<DiscoveredRemoteHost[]> {
  const list = window.go?.main?.App?.ListLocalSSHHosts;
  if (!list) throw new Error("setting up from this computer needs the AgentMux desktop app");
  return (await list()) ?? [];
}

// setUpSSHHostFromThisComputer reaches the host with this computer's SSH
// keys, installs or checks AgentMux there and pairs it with the hub using
// the pairing code in the request. The host then connects to the hub by
// itself; this computer is not needed again.
export async function setUpSSHHostFromThisComputer(request: LocalSSHSetupRequest): Promise<LocalSSHSetupResult> {
  const setUp = window.go?.main?.App?.SetUpSSHHostFromThisComputer;
  if (!setUp) throw new Error("setting up from this computer needs the AgentMux desktop app");
  return setUp(request);
}

export async function getLaunchAtLogin(): Promise<LaunchAtLoginStatus> {
  const getStatus = window.go?.main?.App?.GetLaunchAtLogin;
  if (!getStatus) {
    return { supported: false, enabled: false };
  }
  return getStatus();
}

export async function setLaunchAtLogin(enabled: boolean): Promise<LaunchAtLoginStatus> {
  const update = window.go?.main?.App?.SetLaunchAtLogin;
  if (!update) {
    throw new Error("launch at login is unavailable");
  }
  return update(enabled);
}

export async function openLocalWebUI(): Promise<void> {
  const open = window.go?.main?.App?.OpenLocalWebUI;
  if (!open) {
    throw new Error("local Web UI is unavailable");
  }
  await open();
}

export async function openExternalURL(url: string): Promise<void> {
  const open = window.go?.main?.App?.OpenExternalURL;
  if (open) {
    await open(url);
    return;
  }
  window.open(url, "_blank", "noopener,noreferrer");
}

export async function checkDesktopUpdate(
  currentVersion: string,
  options?: CheckDesktopUpdateOptions,
): Promise<DesktopUpdateStatus> {
  const check = window.go?.main?.App?.CheckDesktopUpdate;
  if (check) return check();

  const force = Boolean(options?.force);
  const cached = readCachedBrowserRelease();
  if (!force && cached && Date.now() - cached.checkedAt < BROWSER_RELEASE_CACHE_TTL_MS) {
    return toBrowserUpdateStatus(currentVersion, cached);
  }

  const headers: Record<string, string> = { Accept: "application/vnd.github+json" };
  if (cached?.etag) {
    headers["If-None-Match"] = cached.etag;
  }

  const response = await fetch(LATEST_RELEASE_API, {
    cache: "no-store",
    headers,
  });
  if (response.status === 304 && cached) {
    const refreshed = { ...cached, checkedAt: Date.now() };
    writeCachedBrowserRelease(refreshed);
    return toBrowserUpdateStatus(currentVersion, refreshed);
  }
  if (
    response.status === 429 ||
    (response.status === 403 && response.headers.get("x-ratelimit-remaining") === "0")
  ) {
    if (!force && cached) {
      return toBrowserUpdateStatus(currentVersion, cached);
    }
    throw new Error("GitHub API rate limit exceeded; try again later");
  }
  if (!response.ok) throw new Error(`update service: ${response.status}`);
  const release = await response.json() as {
    tag_name?: string;
    html_url?: string;
    published_at?: string;
  };
  const latest = (release.tag_name ?? "").replace(/^v/, "");
  if (!latest) throw new Error("update service returned no version");
  const entry: CachedBrowserRelease = {
    checkedAt: Date.now(),
    etag: response.headers.get("etag") ?? cached?.etag,
    latestVersion: latest,
    releaseUrl: release.html_url,
    publishedAt: release.published_at,
  };
  writeCachedBrowserRelease(entry);
  return toBrowserUpdateStatus(currentVersion, entry);
}

function toBrowserUpdateStatus(currentVersion: string, release: CachedBrowserRelease): DesktopUpdateStatus {
  return {
    supported: false,
    current_version: currentVersion.replace(/^v/, ""),
    latest_version: release.latestVersion,
    update_available: versionLess(currentVersion, release.latestVersion),
    release_url: release.releaseUrl,
    published_at: release.publishedAt,
  };
}

function readCachedBrowserRelease(): CachedBrowserRelease | null {
  try {
    const raw = localStorage.getItem(BROWSER_RELEASE_CACHE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<CachedBrowserRelease>;
    if (typeof parsed.checkedAt !== "number" || typeof parsed.latestVersion !== "string" || !parsed.latestVersion) {
      return null;
    }
    return {
      checkedAt: parsed.checkedAt,
      etag: typeof parsed.etag === "string" && parsed.etag ? parsed.etag : undefined,
      latestVersion: parsed.latestVersion,
      releaseUrl: typeof parsed.releaseUrl === "string" ? parsed.releaseUrl : undefined,
      publishedAt: typeof parsed.publishedAt === "string" ? parsed.publishedAt : undefined,
    };
  } catch {
    return null;
  }
}

function writeCachedBrowserRelease(entry: CachedBrowserRelease): void {
  try {
    localStorage.setItem(BROWSER_RELEASE_CACHE_KEY, JSON.stringify(entry));
  } catch {
    // Ignore storage quota or private-mode restrictions.
  }
}

export async function installDesktopUpdate(): Promise<DesktopUpdateStatus> {
  const install = window.go?.main?.App?.InstallDesktopUpdate;
  if (!install) throw new Error("automatic updates are available in the packaged desktop app");
  return install();
}

function versionLess(current: string, latest: string) {
  const parse = (value: string) => value.replace(/^v/, "").split("-", 1)[0].split(".").map(Number);
  const left = parse(current);
  const right = parse(latest);
  if (right.length !== 3 || right.some((value) => !Number.isInteger(value))) return false;
  if (left.length !== 3 || left.some((value) => !Number.isInteger(value))) return true;
  for (let index = 0; index < 3; index += 1) {
    if (left[index] !== right[index]) return left[index] < right[index];
  }
  return false;
}
