// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "./api";
import { Info, Settings, SlidersHorizontal } from "lucide-react";
import { SidebarGroup } from "./components/SidebarGroup";
import {
  checkAppUpdate,
  resetAppUpdateStateForTest,
  startAutoAppUpdateChecks,
  useAppUpdateAvailable,
} from "./desktopUpdate";
import { I18nProvider } from "./i18n";
import { AboutSettings } from "./panels/AboutSettings";

// SettingsNav mirrors how App passes the update dot to the Settings group.
function SettingsNav({ expanded }: { expanded: boolean }) {
  const updateAvailable = useAppUpdateAvailable();
  return (
    <SidebarGroup
      id="settings"
      label="Settings"
      icon={Settings}
      items={[
        { id: "general", label: "General", icon: SlidersHorizontal },
        { id: "about", label: "About", icon: Info },
      ]}
      current=""
      expanded={expanded}
      disabled={false}
      onToggle={() => {}}
      onSelect={() => {}}
      badges={updateAvailable ? { about: "Update available" } : undefined}
    />
  );
}

afterEach(() => {
  vi.useRealTimers();
  localStorage.clear();
  delete (window as { go?: unknown }).go;
  resetAppUpdateStateForTest();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("startup auto update checks", () => {
  it("checks automatically after startup delay and offers the update only in AboutSettings", async () => {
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
            <SettingsNav expanded />
            <AboutSettings />
          </I18nProvider>,
        );
      });
      expect(container.querySelector(".nav-badge-dot")).toBeNull();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(120);
      });
      expect(nativeCheck).toHaveBeenCalledTimes(1);
      expect(container.querySelector(".connection-banner")).toBeNull();
      const about = container.querySelector<HTMLButtonElement>('button[title^="About"]');
      expect(about?.querySelector(".nav-badge-dot")).not.toBeNull();
      expect(about?.getAttribute("aria-label")).toBe("About · Update available");
      expect(container.textContent).toContain("AgentMux v0.2.0 is available");

      const updateButton = container.querySelector<HTMLButtonElement>("button.software-update-action");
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

  it("suppresses errors during silent startup checks and marks the collapsed Settings group", async () => {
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
            <SettingsNav expanded={false} />
          </I18nProvider>,
        );
      });
      expect(container.querySelector(".nav-badge-dot")).toBeNull();

      await act(async () => {
        await checkAppUpdate("0.1.14", { force: true });
      });
      const group = container.querySelector<HTMLButtonElement>(".sidebar-group-button");
      expect(group?.querySelector(".nav-badge-dot")).not.toBeNull();
      expect(group?.getAttribute("aria-label")).toBe("Settings · Update available");
      expect(container.querySelector(".connection-banner")).toBeNull();
    } finally {
      act(() => root.unmount());
    }
  });
});
