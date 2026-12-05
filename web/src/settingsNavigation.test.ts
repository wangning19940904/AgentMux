import { describe, expect, it } from "vitest";
import { ServerCog, SlidersHorizontal, UsersRound, Zap } from "lucide-react";
import { SETTINGS_SECTIONS, isSettingsSection, settingsSidebarItems } from "./settingsNavigation";

describe("settingsSidebarItems", () => {
  const pages = [
    { id: "accounts", labelKey: "nav.accounts", icon: UsersRound },
    { id: "settings", labelKey: "settings.general", icon: SlidersHorizontal },
    { id: "machines", labelKey: "nav.machines", icon: ServerCog },
    { id: "events", labelKey: "nav.events", icon: Zap },
  ];

  it("lists the account first, the Settings sections in place of the page, and About last", () => {
    expect(settingsSidebarItems(pages, SETTINGS_SECTIONS).map((item) => item.id))
      .toEqual(["accounts", "general", "notifications", "machines", "events", "about"]);
  });

  it("shows members their account and General only", () => {
    const member = settingsSidebarItems(pages.slice(0, 2), SETTINGS_SECTIONS.slice(0, 1));
    expect(member.map((item) => item.id)).toEqual(["accounts", "general"]);
    expect(member[1].icon).toBe(SlidersHorizontal);
  });

  it("tells sections from pages", () => {
    expect(isSettingsSection("notifications")).toBe(true);
    expect(isSettingsSection("machines")).toBe(false);
  });
});
