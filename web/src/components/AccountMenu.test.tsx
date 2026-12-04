// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { api, type AuthSession } from "../api";
import { I18nProvider } from "../i18n";
import { AUTH_CHANGED_EVENT } from "../signIn";
import { AccountMenu, AccountRow, signedInAccount } from "./AccountMenu";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const session: AuthSession = {
  accounts_enabled: true,
  setup_available: false,
  sign_in_required: false,
  authenticated: true,
  admin: true,
  sign_in_methods: ["password"],
  account: { id: "acct_1", login: "ning.wang", display_name: "Ning Wang", role: "admin" },
};

async function render(node: React.ReactNode) {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(<I18nProvider language="en">{node}</I18nProvider>);
  });
  return { container, root };
}

function click(element: Element) {
  element.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
}

it("names only a signed-in account", () => {
  expect(signedInAccount(session)?.login).toBe("ning.wang");
  expect(signedInAccount({ ...session, authenticated: false })).toBeNull();
  expect(signedInAccount({ ...session, account: undefined })).toBeNull();
  expect(signedInAccount(null)).toBeNull();
});

it("shows who is signed in and signs out from its menu", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const signOut = vi.spyOn(api, "signOut").mockResolvedValue({ ok: true });
  const changed = vi.fn();
  window.addEventListener(AUTH_CHANGED_EVENT, changed);
  const openAccount = vi.fn();
  const { container, root } = await render(<AccountMenu session={session} account={session.account!} onOpenAccount={openAccount} />);
  try {
    const trigger = container.querySelector(".account-menu-trigger")!;
    expect(trigger.textContent).toContain("Ning Wang");
    expect(trigger.textContent).toContain("Administrator");
    expect(trigger.textContent).not.toContain("ning.wang");
    expect(container.querySelector("[role='menu']")).toBeNull();

    await act(async () => { click(trigger); });
    expect(container.querySelector(".account-menu-identity")?.textContent).toContain("ning.wang");
    const items = Array.from(container.querySelectorAll<HTMLButtonElement>("[role='menuitem']"));
    expect(items.map((item) => item.textContent?.trim())).toEqual(["My account", "Sign out"]);

    await act(async () => { click(items[0]); });
    expect(openAccount).toHaveBeenCalledOnce();
    expect(container.querySelector("[role='menu']")).toBeNull();

    await act(async () => { click(trigger); });
    await act(async () => { click(container.querySelectorAll("[role='menuitem']")[1]); });
    expect(signOut).toHaveBeenCalledOnce();
    expect(changed).toHaveBeenCalled();
  } finally {
    window.removeEventListener(AUTH_CHANGED_EVENT, changed);
    await act(async () => { root.unmount(); });
  }
});

it("shows the account and a sign-out button at the top of the phone menu", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const signOut = vi.spyOn(api, "signOut").mockResolvedValue({ ok: true });
  const member = { ...session, admin: false, account: { id: "acct_2", login: "bob", role: "member" as const } };
  const { container, root } = await render(<AccountRow session={member} account={member.account} onOpenAccount={() => {}} />);
  try {
    expect(container.textContent).toContain("bob");
    expect(container.textContent).toContain("Member");
    await act(async () => { click(container.querySelector(".account-row-sign-out")!); });
    expect(signOut).toHaveBeenCalledOnce();
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("chooses appearance and language from the account menu without closing it", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const setThemeMode = vi.fn();
  const setLanguage = vi.fn();
  const preferences = { themeMode: "system" as const, setThemeMode, language: "en" as const, setLanguage };
  const { container, root } = await render(
    <AccountMenu session={session} account={session.account!} onOpenAccount={() => {}} preferences={preferences} />,
  );
  try {
    await act(async () => { click(container.querySelector(".account-menu-trigger")!); });
    const appearance = container.querySelector("[role='group'][aria-label='Appearance']")!;
    const themes = Array.from(appearance.querySelectorAll<HTMLButtonElement>("[role='menuitemradio']"));
    expect(themes.map((item) => item.getAttribute("aria-label"))).toEqual(["System", "Light", "Dark"]);
    expect(themes.map((item) => item.getAttribute("aria-checked"))).toEqual(["true", "false", "false"]);

    await act(async () => { click(themes[2]); });
    expect(setThemeMode).toHaveBeenCalledWith("dark");
    expect(container.querySelector("[role='menu']")).not.toBeNull();

    const language = container.querySelector("[role='group'][aria-label='Language']")!;
    const languages = Array.from(language.querySelectorAll<HTMLButtonElement>("[role='menuitemradio']"));
    expect(languages.find((item) => item.getAttribute("aria-checked") === "true")?.textContent).toBe("EN");
    await act(async () => { click(languages[0]); });
    expect(setLanguage).toHaveBeenCalledWith("zh");
  } finally {
    await act(async () => { root.unmount(); });
  }
});
