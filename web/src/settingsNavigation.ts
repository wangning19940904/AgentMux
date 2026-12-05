import { Bell, Info, SlidersHorizontal } from "lucide-react";
import type { LucideIcon } from "lucide-react";

export const SETTINGS_SECTIONS = [
  { id: "general", labelKey: "settings.general", icon: SlidersHorizontal },
  { id: "notifications", labelKey: "push.title", icon: Bell },
  { id: "about", labelKey: "settings.about", icon: Info },
] as const;

export type SettingsSection = typeof SETTINGS_SECTIONS[number]["id"];

/** The navigation group that holds the account, configuration pages and the Settings page. */
export const SETTINGS_GROUP_ID = "settings";

export function isSettingsSection(id: string): id is SettingsSection {
  return SETTINGS_SECTIONS.some((item) => item.id === id);
}

export function settingsSectionFromHash(hash: string): SettingsSection {
  const [route, section] = hash.replace(/^#\/?/, "").split(/[/?]/);
  return SETTINGS_SECTIONS.find((item) => route === "settings" && item.id === section)?.id ?? "general";
}

type SidebarItem<T extends string> = { id: T; labelKey: string; icon: LucideIcon };

/**
 * The desktop sidebar's entries under Settings: the group's pages, with the
 * Settings page replaced by its sections. The account comes first and About
 * last, so the version and updates close the list.
 */
export function settingsSidebarItems<T extends string>(
  pages: ReadonlyArray<SidebarItem<T>>,
  sections: ReadonlyArray<SidebarItem<SettingsSection>>,
): SidebarItem<T | SettingsSection>[] {
  const about = sections.filter((item) => item.id === "about");
  const items: SidebarItem<T | SettingsSection>[] = [];
  for (const page of pages) {
    if (page.id === "settings") items.push(...sections.filter((item) => item.id !== "about"));
    else items.push(page);
  }
  return [...items, ...about];
}
