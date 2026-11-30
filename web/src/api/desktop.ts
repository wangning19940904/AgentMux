// Wails desktop bridge: native directory picker, login-item management and
// external URL opening with browser fallbacks.
import type { DesktopUpdateStatus, LaunchAtLoginStatus } from "./types";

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
