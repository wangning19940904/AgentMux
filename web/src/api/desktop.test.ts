// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  checkDesktopUpdate,
  desktopHostingStatus,
  hostedServerName,
  isHostedDesktop,
  isLocalDesktop,
  loadDesktopHosting,
  setDesktopHosting,
} from "./desktop";

afterEach(() => {
  localStorage.clear();
  delete (window as { go?: unknown }).go;
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("checkDesktopUpdate", () => {
  it("uses the native Wails updater when available", async () => {
    const nativeCheck = vi.fn().mockResolvedValue({
      supported: true,
      current_version: "0.1.14",
      latest_version: "0.2.0",
      update_available: true,
      release_url: "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
    });
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    window.go = { main: { App: { CheckDesktopUpdate: nativeCheck } } };

    const result = await checkDesktopUpdate("0.1.14");
    expect(nativeCheck).toHaveBeenCalledTimes(1);
    expect(fetchMock).not.toHaveBeenCalled();
    expect(result.supported).toBe(true);
    expect(result.latest_version).toBe("0.2.0");
  });

  it("caches browser release checks and uses ETag conditional requests on forced rechecks", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({
        tag_name: "v0.2.0",
        html_url: "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
        published_at: "2026-11-29T00:00:00Z",
      }), {
        status: 200,
        headers: { ETag: 'W/"release-v0.2.0"', "Content-Type": "application/json" },
      }))
      .mockResolvedValueOnce(new Response(null, { status: 304 }));
    vi.stubGlobal("fetch", fetchMock);

    const first = await checkDesktopUpdate("0.1.14");
    expect(first.update_available).toBe(true);
    expect(first.latest_version).toBe("0.2.0");
    expect(fetchMock).toHaveBeenCalledTimes(1);

    const cached = await checkDesktopUpdate("0.1.14");
    expect(cached.latest_version).toBe("0.2.0");
    expect(fetchMock).toHaveBeenCalledTimes(1);

    const forced = await checkDesktopUpdate("0.1.14", { force: true });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const secondHeaders = (fetchMock.mock.calls[1]?.[1] as RequestInit | undefined)?.headers as Record<string, string>;
    expect(secondHeaders["If-None-Match"]).toBe('W/"release-v0.2.0"');
    expect(forced.latest_version).toBe("0.2.0");
    expect(forced.update_available).toBe(true);
  });

  it("surfaces a clear rate-limit error on forced browser checks without crashing cached background checks", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, {
      status: 403,
      headers: { "X-RateLimit-Remaining": "0" },
    }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(checkDesktopUpdate("0.1.14", { force: true })).rejects.toThrow(/rate limit/i);

    localStorage.setItem("agentmux:release-check:v1", JSON.stringify({
      checkedAt: Date.now() - 60 * 60 * 1000,
      etag: '"v0.2.0"',
      latestVersion: "0.2.0",
      releaseUrl: "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
    }));
    const fallback = await checkDesktopUpdate("0.1.14");
    expect(fallback.latest_version).toBe("0.2.0");
    expect(fallback.update_available).toBe(true);
  });
});

describe("desktop hosting", () => {
  afterEach(async () => {
    delete (window as { go?: unknown }).go;
    await loadDesktopHosting();
  });

  it("is nothing in a browser", async () => {
    expect(await loadDesktopHosting()).toBeNull();
    expect(isHostedDesktop()).toBe(false);
    expect(desktopHostingStatus()).toBeNull();
  });

  it("reads the app's choice once and answers synchronously after", async () => {
    const GetHosting = vi.fn().mockResolvedValue({ mode: "hosted", hosted_url: "https://hub.example", local_running: false });
    const SetHosting = vi.fn().mockResolvedValue({ mode: "local", hosted_url: "https://hub.example", local_running: true });
    window.go = { main: { App: { GetHosting, SetHosting } } };

    await loadDesktopHosting();
    expect(isHostedDesktop()).toBe(true);
    expect(isLocalDesktop()).toBe(false);
    expect(hostedServerName()).toBe("hub.example");

    await setDesktopHosting("local");
    expect(SetHosting).toHaveBeenCalledWith("local");
    expect(isHostedDesktop()).toBe(false);
    expect(GetHosting).toHaveBeenCalledTimes(1);
  });

  it("treats an app from before hosting modes as local", async () => {
    window.go = { main: { App: { GetHosting: vi.fn().mockRejectedValue(new Error("no such method")) } } };
    const status = await loadDesktopHosting();
    expect(status?.mode).toBe("local");
    expect(isHostedDesktop()).toBe(false);
  });
});
