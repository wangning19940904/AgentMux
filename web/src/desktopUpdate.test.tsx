// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "./api";
import { DesktopUpdateBanner } from "./components/DesktopUpdateBanner";
import {
  checkAppUpdate,
  resetAppUpdateStateForTest,
  startAutoAppUpdateChecks,
} from "./desktopUpdate";
import { I18nProvider } from "./i18n";
import { AboutSettings } from "./panels/AboutSettings";

afterEach(() => {
  vi.useRealTimers();
  localStorage.clear();
  delete (window as { go?: unknown }).go;
  resetAppUpdateStateForTest();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("startup auto update checks and banner", () => {
  it("checks automatically after startup delay and shows the update banner alongside AboutSettings", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const nativeCheck = vi.fn().mockResolvedValue({
      supported: true,
      current_version: "0.1.14",
      latest_version: "0.2.0",
      update_available: true,
      release_url: "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
    });
    const nativeInstall = vi.fn().mockResolvedValue({
      supported: true,
      current_version: "0.1.14",
      latest_version: "0.2.0",
      update_available: true,
      restarting: true,
    });
    window.go = {
      main: {
        App: {
          CheckDesktopUpdate: nativeCheck,
          InstallDesktopUpdate: nativeInstall,
        },
      },
    };
    vi.spyOn(api, "localStatus").mockResolvedValue({
      ok: true,
      version: "0.1.14",
    } as Awaited<ReturnType<typeof api.localStatus>>);

    const stop = startAutoAppUpdateChecks({
      enabled: true,
      resolveCurrentVersion: async () => "",
      initialDelayMs: 100,
      intervalMs: 60_000,
    });

    const container = document.createElement("div");
    const root = createRoot(container);
    try {
      await act(async () => {
        root.render(
          <I18nProvider language="en">
            <DesktopUpdateBanner />
            <AboutSettings />
          </I18nProvider>,
        );
      });
      expect(container.querySelector(".connection-banner.update")).toBeNull();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(120);
      });
      expect(nativeCheck).toHaveBeenCalledTimes(1);
      const banner = container.querySelector(".connection-banner.update");
      expect(banner?.textContent).toContain("AgentMux v0.2.0 is available");
      expect(container.textContent).toContain("Update now");

      const updateButton = banner?.querySelector<HTMLButtonElement>("button.action");
      expect(updateButton).not.toBeNull();
      await act(async () => {
        updateButton!.click();
      });
      expect(nativeInstall).toHaveBeenCalledTimes(1);
    } finally {
      stop();
      act(() => root.unmount());
    }
  });

  it("suppresses errors during silent startup checks and remembers dismissed versions", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const nativeCheck = vi.fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({
        supported: true,
        current_version: "0.1.14",
        latest_version: "0.2.0",
        update_available: true,
        release_url: "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
      });
    window.go = { main: { App: { CheckDesktopUpdate: nativeCheck } } };

    await checkAppUpdate("0.1.14", { force: false, silent: true });
    const container = document.createElement("div");
    const root = createRoot(container);
    try {
      await act(async () => {
        root.render(
          <I18nProvider language="en">
            <DesktopUpdateBanner />
          </I18nProvider>,
        );
      });
      expect(container.querySelector(".connection-banner.update")).toBeNull();

      await act(async () => {
        await checkAppUpdate("0.1.14", { force: true });
      });
      const banner = container.querySelector(".connection-banner.update");
      expect(banner?.textContent).toContain("v0.2.0");

      const closeButton = Array.from(banner!.querySelectorAll("button")).find((button) => button.textContent === "Close");
      expect(closeButton).toBeDefined();
      await act(async () => {
        closeButton!.click();
      });
      expect(container.querySelector(".connection-banner.update")).toBeNull();
      expect(localStorage.getItem("agentmux:dismissed-update-version")).toBe("0.2.0");
    } finally {
      act(() => root.unmount());
    }
  });
});
