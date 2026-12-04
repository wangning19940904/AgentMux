// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, APIError, loadDesktopHosting, type AuthSession } from "./api";
import { HostingGate } from "./DesktopHosting";
import { I18nProvider } from "./i18n";
import { appLink, DESKTOP_APP_LINK, SignInGate } from "./SignInGate";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

const signedOut: AuthSession = {
  accounts_enabled: true,
  setup_available: false,
  sign_in_required: true,
  authenticated: false,
  admin: false,
  sign_in_methods: ["password"],
};

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  setter.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

async function render(node: React.ReactNode) {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(<I18nProvider language="en">{node}</I18nProvider>);
  });
  return { container, root };
}

it("asks for the first administrator before a machine without accounts can be used", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const noAccounts = { ...signedOut, accounts_enabled: false, setup_available: true, sign_in_required: false, authenticated: true, admin: true };
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(noAccounts);
  vi.spyOn(api, "identify").mockResolvedValue({ login: "ning", state: "unregistered", setup_required: true, registration_open: false });
  const setup = vi.spyOn(api, "setupFirstAdmin").mockResolvedValue({
    account: { id: "acct_1", login: "ning", role: "admin", status: "active", has_password: true, created_at: "", updated_at: "" },
  });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).not.toContain("console");
    expect(container.textContent).toContain("Create the first administrator");
    const [login, name, password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(login, "ning");
      setInput(name, "Ning");
      setInput(password, "ning-password-1");
      setInput(confirm, "ning-password-1");
    });
    authSession.mockResolvedValue({ ...noAccounts, accounts_enabled: true, account: { id: "acct_1", login: "ning", role: "admin" } });
    await act(async () => { submit(container); });
    expect(setup).toHaveBeenCalledWith({ login: "ning", display_name: "Ning", password: "ning-password-1" });
    expect(container.textContent).toContain("console");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

function submit(container: HTMLElement) {
  const form = container.querySelector("form")!;
  form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
}

function visibleInputs(container: HTMLElement) {
  return Array.from(container.querySelectorAll<HTMLInputElement>("input")).filter((input) => !input.hidden);
}

it("asks for the name first, then the password, explains a failure, and opens the Console after success", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  const identify = vi.spyOn(api, "identify").mockResolvedValue({
    login: "bob", state: "registered", setup_required: false, registration_open: true,
  });
  const signIn = vi.spyOn(api, "signIn")
    .mockRejectedValueOnce(new APIError("wrong login name or password", 401, {}))
    .mockResolvedValueOnce({ account: { id: "acct_1", login: "bob", role: "member" } });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).not.toContain("console");
    expect(visibleInputs(container)).toHaveLength(1);
    await act(async () => { setInput(visibleInputs(container)[0], " Bob "); });
    await act(async () => { submit(container); });
    expect(identify).toHaveBeenLastCalledWith("bob");
    expect(container.textContent).toContain("You have an account");

    const [password] = visibleInputs(container);
    expect(password.type).toBe("password");
    await act(async () => { setInput(password, "not-the-password"); });
    await act(async () => { submit(container); });
    expect(signIn).toHaveBeenLastCalledWith("bob", "not-the-password");
    expect(container.querySelector('[role="alert"]')?.textContent).toBe("Wrong login name or password.");

    authSession.mockResolvedValue({
      ...signedOut, sign_in_required: false, authenticated: true,
      account: { id: "acct_1", login: "bob", role: "member" },
    });
    await act(async () => { setInput(visibleInputs(container)[0], "bob-password-1"); });
    await act(async () => { submit(container); });
    expect(signIn).toHaveBeenLastCalledWith("bob", "bob-password-1");
    expect(container.textContent).toContain("console");
    // The browser remembers who signed in, by name only.
    const stored = window.localStorage.getItem("agentmux.signIn.savedAccounts") ?? "";
    expect(JSON.parse(stored)).toMatchObject([{ login: "bob" }]);
    expect(stored).not.toContain("password");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("guides an unknown name through registration to waiting for approval", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  vi.spyOn(api, "identify").mockResolvedValue({
    login: "carol", state: "unregistered", setup_required: false, registration_open: true,
  });
  const register = vi.spyOn(api, "register").mockResolvedValue({ account: { id: "acct_2", login: "carol", role: "member" }, status: "pending" });
  const signIn = vi.spyOn(api, "signIn").mockRejectedValue(new APIError("waiting", 403, { code: "pending" }));
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { setInput(visibleInputs(container)[0], "carol"); });
    await act(async () => { submit(container); });
    expect(container.textContent).toContain("Create your account");
    expect(container.textContent).toContain("There is no account named carol yet");

    const [name, , password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(name, "Carol");
      setInput(password, "carol-password-1");
      setInput(confirm, "carol-password-2");
    });
    await act(async () => { submit(container); });
    expect(register).not.toHaveBeenCalled();
    expect(container.querySelector('[role="alert"]')?.textContent).toBe("The two passwords differ.");

    await act(async () => { setInput(visibleInputs(container)[3], "carol-password-1"); });
    await act(async () => { submit(container); });
    expect(register).toHaveBeenCalledWith({ login: "carol", display_name: "Carol", password: "carol-password-1" });
    expect(container.textContent).toContain("Waiting for approval");

    // Trying to sign in before approval comes back to the same place.
    const retry = Array.from(container.querySelectorAll("button")).find((button) => button.textContent?.includes("Sign in"))!;
    await act(async () => { retry.click(); });
    await act(async () => { setInput(visibleInputs(container)[0], "carol-password-1"); });
    await act(async () => { submit(container); });
    expect(signIn).toHaveBeenCalledWith("carol", "carol-password-1");
    expect(container.textContent).toContain("Waiting for approval");
    expect(container.textContent).not.toContain("console");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("asks for the password straight away when the daemon cannot identify names", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  vi.spyOn(api, "identify").mockRejectedValue(new APIError("404 page not found", 404, {}));
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { setInput(visibleInputs(container)[0], "dave"); });
    await act(async () => { submit(container); });
    const [password] = visibleInputs(container);
    expect(password.type).toBe("password");
    expect(container.textContent).toContain("dave");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("keeps the desktop app on sign-in until its machine has an account, creating the first one when none exists", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("location", { ...window.location, protocol: "wails:" });
  const desktopSession: AuthSession = {
    ...signedOut, accounts_enabled: false, sign_in_required: false, authenticated: true, admin: true,
    device: { signed_in: false, authority: "primary", setup_allowed: true },
  };
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(desktopSession);
  const identify = vi.spyOn(api, "deviceIdentify").mockResolvedValue({
    login: "ning", state: "unregistered", setup_required: true, registration_open: false,
  });
  const browserIdentify = vi.spyOn(api, "identify");
  const setup = vi.spyOn(api, "deviceSetup").mockResolvedValue({ account: { id: "acct_1", login: "ning", role: "admin" } });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).not.toContain("console");
    expect(container.textContent).toContain("Sign in on this machine");
    await act(async () => { setInput(visibleInputs(container)[0], "ning"); });
    await act(async () => { submit(container); });
    expect(identify).toHaveBeenCalledWith("ning");
    expect(browserIdentify).not.toHaveBeenCalled();
    expect(container.textContent).toContain("Create the first administrator");

    const [name, password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(name, "Ning");
      setInput(password, "ning-password-1");
      setInput(confirm, "ning-password-1");
    });
    authSession.mockResolvedValue({
      ...desktopSession, accounts_enabled: true,
      account: { id: "acct_1", login: "ning", display_name: "Ning", role: "admin" },
      device: { signed_in: true, account: { id: "acct_1", login: "ning", role: "admin" }, authority: "primary", setup_allowed: true },
    });
    await act(async () => { submit(container); });
    expect(setup).toHaveBeenCalledWith({ login: "ning", display_name: "Ning", password: "ning-password-1" });
    expect(container.textContent).toContain("console");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

function button(container: HTMLElement, text: string) {
  return Array.from(container.querySelectorAll("button")).find((candidate) => candidate.textContent?.includes(text))!;
}

it("offers the accounts saved on this machine and signs in to one with just its password", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("location", { ...window.location, protocol: "wails:" });
  const desktopSession: AuthSession = {
    ...signedOut, accounts_enabled: true, sign_in_required: false, authenticated: true, admin: true,
    device: {
      signed_in: false, authority: "primary", setup_allowed: true,
      saved_accounts: [
        { login: "ning", display_name: "Ning Wang", last_signed_in_at: new Date(Date.now() - 3 * 3_600_000).toISOString() },
        { login: "bob" },
      ],
    },
  };
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(desktopSession);
  const identify = vi.spyOn(api, "deviceIdentify");
  const signIn = vi.spyOn(api, "deviceSignIn").mockResolvedValue({ account: { id: "acct_1", login: "ning", role: "admin" } });
  const forget = vi.spyOn(api, "deviceForget").mockResolvedValue({ ok: true });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).toContain("Choose an account");
    expect(container.querySelector('[role="note"]')?.textContent).toContain("Saved on this machine only");
    expect(container.textContent).toContain("Ning Wang");
    expect(container.textContent).toContain("last signed in 3 h ago");
    expect(visibleInputs(container)).toHaveLength(0);

    // Removing one keeps it off this machine's list.
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Remove bob from this list"]')!.click(); });
    expect(forget).toHaveBeenCalledWith("bob");
    expect(container.textContent).not.toContain("bob");

    await act(async () => { button(container, "Ning Wang").click(); });
    expect(identify).not.toHaveBeenCalled();
    expect(container.textContent).toContain("Welcome back");
    const [password] = visibleInputs(container);
    expect(password.type).toBe("password");
    authSession.mockResolvedValue({ ...desktopSession, device: { ...desktopSession.device!, signed_in: true } });
    await act(async () => { setInput(password, "ning-password-1"); });
    await act(async () => { submit(container); });
    expect(signIn).toHaveBeenCalledWith("ning", "ning-password-1");
    expect(container.textContent).toContain("console");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("creates an account from the first screen, asking for approval when accounts already exist", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  const identify = vi.spyOn(api, "identify").mockResolvedValue({
    login: "erin", state: "unregistered", setup_required: false, registration_open: true,
  });
  const register = vi.spyOn(api, "register").mockResolvedValue({ account: { id: "acct_5", login: "erin", role: "member" }, status: "pending" });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { button(container, "Create account").click(); });
    expect(container.textContent).toContain("Create your account");
    const [login, name, , password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(login, "Erin");
      setInput(name, "Erin");
      setInput(password, "erin-password-1");
      setInput(confirm, "erin-password-1");
    });
    await act(async () => { submit(container); });
    expect(identify).toHaveBeenCalledWith("erin");
    expect(register).toHaveBeenCalledWith({ login: "erin", display_name: "Erin", password: "erin-password-1" });
    expect(container.textContent).toContain("Waiting for approval");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("sends a new account that is already registered to its password instead", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  vi.spyOn(api, "identify").mockResolvedValue({
    login: "bob", state: "registered", setup_required: false, registration_open: true,
  });
  const register = vi.spyOn(api, "register");
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { button(container, "Create account").click(); });
    const [login, , , password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(login, "bob");
      setInput(password, "bob-password-1");
      setInput(confirm, "bob-password-1");
    });
    await act(async () => { submit(container); });
    expect(register).not.toHaveBeenCalled();
    expect(container.querySelector('[role="status"]')?.textContent).toContain("already registered");
    expect(visibleInputs(container)[0].type).toBe("password");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

const nodeSession: AuthSession = {
  ...signedOut, accounts_enabled: false, sign_in_required: false, authenticated: true, admin: true,
  device: {
    signed_in: false, authority: "hub", setup_allowed: false,
    hub_accounts: [{ account: { id: "acct_1", login: "admin", display_name: "Admin", role: "admin" }, machine: "J7FGQK0CR2" }],
  },
};

it("signs a node in with its hub's account once the hub approves", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(nodeSession);
  const request = vi.spyOn(api, "deviceRequestApproval").mockResolvedValue({
    approval: { id: "ap_1", login: "admin", machine: "ecs_cn", state: "pending", created_at: "", expires_at: "" },
  });
  const status = vi.spyOn(api, "deviceApprovalStatus")
    .mockResolvedValueOnce({ approval: { id: "ap_1", login: "admin", machine: "ecs_cn", state: "pending", created_at: "", expires_at: "" } })
    .mockResolvedValueOnce({ account: { id: "acct_1", login: "admin", role: "admin" } });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).toContain("This machine is connected to a hub");
    expect(container.textContent).toContain("admin · signed in on J7FGQK0CR2");
    await act(async () => { button(container, "Ask the hub to approve").click(); });
    expect(request).toHaveBeenCalledWith("admin");
    expect(container.textContent).toContain("Waiting for approval");
    await act(async () => { vi.advanceTimersByTime(2000); });
    expect(container.textContent).not.toContain("console");
    authSession.mockResolvedValue({ ...nodeSession, device: { ...nodeSession.device!, signed_in: true } });
    await act(async () => { vi.advanceTimersByTime(2000); });
    expect(status).toHaveBeenCalledTimes(2);
    expect(container.textContent).toContain("console");
  } finally {
    vi.useRealTimers();
    await act(async () => { root.unmount(); });
  }
});

it("leaves the hub only after the person confirms, and explains a taken name", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue(nodeSession);
  const leave = vi.spyOn(api, "deviceLeaveHub").mockRejectedValue(new APIError("taken", 409, { code: "registered" }));
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { button(container, "Use another account").click(); });
    expect(container.textContent).toContain("This machine will disconnect from the hub");
    const inputs = visibleInputs(container);
    const [login, , password, confirm] = inputs;
    await act(async () => {
      setInput(login, "admin");
      setInput(password, "solo-password-1");
      setInput(confirm, "solo-password-1");
    });
    const submitButton = button(container, "Disconnect and create account");
    expect(submitButton.disabled).toBe(true);
    await act(async () => { inputs.find((input) => input.type === "checkbox")!.click(); });
    expect(submitButton.disabled).toBe(false);
    await act(async () => { submit(container); });
    expect(leave).toHaveBeenCalledWith({ login: "admin", display_name: undefined, password: "solo-password-1" });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("already has an account with this login name");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("signs in by email, offers Google, and asks for a reset link", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue({
    ...signedOut, google_start_url: "https://hub.example.com/api/v1/auth/google/start", password_reset: true,
  });
  const identify = vi.spyOn(api, "identify").mockResolvedValue({
    login: "alice", email: "alice@example.com", state: "registered", setup_required: false, registration_open: true,
  });
  const forgot = vi.spyOn(api, "forgotPassword").mockResolvedValue({ ok: true, message: "sent" });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(button(container, "Continue with Google")).toBeTruthy();
    await act(async () => { setInput(visibleInputs(container)[0], "Alice@Example.com"); });
    await act(async () => { submit(container); });
    expect(identify).toHaveBeenCalledWith("alice@example.com");
    expect(container.textContent).toContain("alice");
    await act(async () => { button(container, "Forgot password?").click(); });
    expect(container.textContent).toContain("Reset your password");
    expect(visibleInputs(container)[0].value).toBe("alice");
    await act(async () => { submit(container); });
    expect(forgot).toHaveBeenCalledWith("alice");
    expect(container.querySelector('[role="status"]')?.textContent).toContain("reset link is on its way");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

it("chooses a new password from a reset link and signs in", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  window.history.replaceState(null, "", "/?reset_token=amxt_abc");
  vi.spyOn(api, "authSession").mockResolvedValue({ ...signedOut, password_reset: true });
  const reset = vi.spyOn(api, "resetPassword").mockResolvedValue({ account: { id: "acct_1", login: "alice", role: "member" }, signed_in: true });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(window.location.search).toBe("");
    expect(container.textContent).toContain("Choose a new password");
    const [password, confirm] = visibleInputs(container);
    await act(async () => {
      setInput(password, "new-password-1");
      setInput(confirm, "new-password-1");
    });
    await act(async () => { submit(container); });
    expect(reset).toHaveBeenCalledWith("amxt_abc", "new-password-1");
  } finally {
    await act(async () => { root.unmount(); });
    window.history.replaceState(null, "", "/");
  }
});

it("says why a Google sign-in did not finish", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  window.history.replaceState(null, "", "/?google_error=" + encodeURIComponent("Google sign-in was cancelled."));
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Google sign-in was cancelled.");
    expect(window.location.search).toBe("");
  } finally {
    await act(async () => { root.unmount(); });
    window.history.replaceState(null, "", "/");
  }
});

it("opens the Console in a browser the desktop app's Google sign-in signed in, and switches to the app", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  window.history.replaceState(null, "", "/?google=app");
  const open = vi.spyOn(appLink, "open").mockImplementation(() => undefined);
  vi.spyOn(api, "authSession").mockResolvedValue({
    ...signedOut, sign_in_required: false, authenticated: true, account: { id: "acct_1", login: "ning", role: "member" },
  });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).toContain("console");
    expect(container.textContent).toContain("The AgentMux app is signed in, and so is this browser");
    expect(window.location.search).toBe("");
    await act(async () => { vi.advanceTimersByTime(1000); });
    expect(open).toHaveBeenCalledWith(DESKTOP_APP_LINK);
    const link = Array.from(container.querySelectorAll("a")).find((anchor) => anchor.textContent?.includes("Open the AgentMux app"));
    expect(link?.getAttribute("href")).toBe(DESKTOP_APP_LINK);
  } finally {
    vi.useRealTimers();
    await act(async () => { root.unmount(); });
    window.history.replaceState(null, "", "/");
  }
});

it("mails a sign-up code and sends it with the registration", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "authSession").mockResolvedValue({ ...signedOut, password_reset: true });
  vi.spyOn(api, "identify").mockResolvedValue({
    login: "dana", email: "dana@example.com", state: "unregistered", setup_required: false, registration_open: true,
  });
  const sendCode = vi.spyOn(api, "requestSignupCode").mockResolvedValue({ ok: true, expires_in_minutes: 15 });
  const register = vi.spyOn(api, "register").mockResolvedValue({ account: { id: "acct_9", login: "dana", role: "member" }, status: "pending" });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    await act(async () => { setInput(visibleInputs(container)[0], "dana@example.com"); });
    await act(async () => { submit(container); });
    // name, email (prefilled), password, repeat
    const [, emailField, password, confirm] = visibleInputs(container);
    expect(emailField.value).toBe("dana@example.com");
    await act(async () => {
      setInput(password, "dana-password-1");
      setInput(confirm, "dana-password-1");
    });
    await act(async () => { submit(container); });
    expect(register).not.toHaveBeenCalled();
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Send a code");

    await act(async () => { button(container, "Send code").click(); });
    expect(sendCode).toHaveBeenCalledWith("dana@example.com");
    expect(container.textContent).toContain("We sent a 6-digit code to dana@example.com");
    const code = container.querySelector<HTMLInputElement>('input[autocomplete="one-time-code"]')!;
    await act(async () => { setInput(code, "123456"); });
    await act(async () => { submit(container); });
    expect(register).toHaveBeenCalledWith({
      login: "dana", password: "dana-password-1", email: "dana@example.com", email_code: "123456",
    });
    expect(container.textContent).toContain("Waiting for approval");
  } finally {
    await act(async () => { root.unmount(); });
  }
});

describe("the desktop app in hosted mode", () => {
  afterEach(async () => {
    delete (window as { go?: unknown }).go;
    await loadDesktopHosting();
  });

  async function hosted(extra: Record<string, unknown> = {}) {
    window.go = { main: { App: {
      GetHosting: vi.fn().mockResolvedValue({ mode: "hosted", hosted_url: "https://hub.example", local_running: false }),
      ...extra,
    } } };
    await loadDesktopHosting();
  }

  it("signs in to the hosted server in Online mode and registers accounts there", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    await hosted();
    vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      expect(container.textContent).not.toContain("console");
      expect(container.textContent).toContain("Sign in online");
      expect(container.textContent).toContain("hub.example");
      expect(modeRadio(container, "Online mode").getAttribute("aria-checked")).toBe("true");
      expect(modeRadio(container, "Local mode").getAttribute("aria-checked")).toBe("false");
      expect(modeRadio(container, "Local mode").disabled).toBe(false);

      await act(async () => { button(container, "Create account").click(); });
      expect(container.textContent).toContain("Register an account on hub.example");
      expect(container.textContent).toContain("An administrator approves new accounts");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });

  it("signs in with Google in the system browser and collects it from the server", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const OpenExternalURL = vi.fn().mockResolvedValue(undefined);
    await hosted({ OpenExternalURL });
    vi.spyOn(api, "authSession").mockResolvedValue({ ...signedOut, google_start_url: "https://hub.example/api/v1/auth/google/start" });
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      const google = Array.from(container.querySelectorAll("button")).find((button) => button.textContent?.includes("Google"))!;
      await act(async () => { google.click(); });
      // The PKCE challenge is computed with WebCrypto before the browser opens.
      await act(async () => { await vi.waitFor(() => expect(OpenExternalURL).toHaveBeenCalledTimes(1)); });
      const opened = new URL(OpenExternalURL.mock.calls[0][0]);
      expect(opened.host).toBe("hub.example");
      expect(opened.searchParams.get("app_challenge")).toBeTruthy();
      expect(opened.searchParams.get("app_return")).toBe("desktop");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });

  it("keeps waiting for the Google sign-in through dropped requests to the server", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const OpenExternalURL = vi.fn().mockResolvedValue(undefined);
    await hosted({ OpenExternalURL });
    const authSession = vi.spyOn(api, "authSession").mockResolvedValue({ ...signedOut, google_start_url: "https://hub.example/api/v1/auth/google/start" });
    const exchange = vi.spyOn(api, "googleExchange")
      // The browser part is not done yet (202 answers with no account).
      .mockResolvedValueOnce({} as { account: never })
      // A request that never reached the server, then the app's proxy failing.
      .mockRejectedValueOnce(new TypeError("Load failed"))
      .mockRejectedValueOnce(new APIError("hosted AgentMux cannot be reached", 502, {}))
      .mockResolvedValueOnce({ account: { id: "acct_1", login: "ning", role: "member" } });
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await act(async () => { button(container, "Google").click(); });
      await act(async () => { await vi.waitFor(() => expect(OpenExternalURL).toHaveBeenCalledTimes(1)); });
      expect(container.textContent).toContain("Finish signing in with Google");
      authSession.mockResolvedValue({ ...signedOut, sign_in_required: false, authenticated: true, account: { id: "acct_1", login: "ning", role: "member" } });
      for (let poll = 0; poll < 4; poll++) {
        await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
      }
      expect(exchange).toHaveBeenCalledTimes(4);
      expect(container.querySelector('[role="alert"]')).toBeNull();
      expect(container.textContent).toContain("console");
    } finally {
      vi.useRealTimers();
      await act(async () => { root.unmount(); });
    }
  });

  it("says the server could not be reached, not that AgentMux is not running", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    await hosted();
    vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
    vi.spyOn(api, "identify").mockRejectedValue(new TypeError("Load failed"));
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      await act(async () => { setInput(visibleInputs(container)[0], "ning"); });
      await act(async () => { submit(container); });
      const alert = container.querySelector('[role="alert"]')?.textContent ?? "";
      expect(alert).toContain("Could not reach hub.example");
      expect(alert).not.toContain("AgentMux is running");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });

  it("says when the hosted server cannot be reached", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    await hosted();
    vi.spyOn(api, "authSession").mockRejectedValue(new Error("unauthorized"));
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      expect(container.textContent).not.toContain("console");
      expect(container.textContent).toContain("The AgentMux server cannot be reached");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });
});

function modeRadio(container: HTMLElement, label: string) {
  return Array.from(container.querySelectorAll<HTMLButtonElement>('[role="radiogroup"] [role="radio"]'))
    .find((radio) => radio.textContent?.includes(label))!;
}

describe("the desktop app in Local mode", () => {
  afterEach(async () => {
    delete (window as { go?: unknown }).go;
    await loadDesktopHosting();
  });

  const deviceSignIn: AuthSession = {
    ...signedOut, accounts_enabled: true, sign_in_required: false, authenticated: true, admin: true,
    device: { signed_in: false, authority: "primary", setup_allowed: false, saved_accounts: [{ login: "ning" }] },
  };

  it("offers Online mode on the sign-in screen and switches after confirming", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, protocol: "wails:", reload });
    const confirm = vi.fn().mockReturnValue(true);
    vi.stubGlobal("confirm", confirm);
    const SetHosting = vi.fn().mockResolvedValue({ mode: "hosted", hosted_url: "https://hub.example", local_running: false });
    window.go = { main: { App: {
      GetHosting: vi.fn().mockResolvedValue({ mode: "local", hosted_url: "https://hub.example", local_running: true }),
      SetHosting,
    } } };
    await loadDesktopHosting();
    vi.spyOn(api, "authSession").mockResolvedValue(deviceSignIn);
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      expect(container.textContent).toContain("Choose an account");
      expect(modeRadio(container, "Local mode").getAttribute("aria-checked")).toBe("true");
      expect(container.textContent).toContain("Your account and password are stored on this Mac.");

      // Choosing the mode already in use does nothing.
      await act(async () => { modeRadio(container, "Local mode").click(); });
      expect(confirm).not.toHaveBeenCalled();

      await act(async () => { modeRadio(container, "Online mode").click(); });
      expect(confirm).toHaveBeenCalledTimes(1);
      expect(SetHosting).toHaveBeenCalledWith("hosted");
      expect(reload).toHaveBeenCalledTimes(1);
    } finally {
      await act(async () => { root.unmount(); });
    }
  });

  it("stays in Local mode when the switch is not confirmed", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    vi.stubGlobal("location", { ...window.location, protocol: "wails:", reload: vi.fn() });
    vi.stubGlobal("confirm", vi.fn().mockReturnValue(false));
    const SetHosting = vi.fn();
    window.go = { main: { App: {
      GetHosting: vi.fn().mockResolvedValue({ mode: "local", hosted_url: "https://hub.example", local_running: true }),
      SetHosting,
    } } };
    await loadDesktopHosting();
    vi.spyOn(api, "authSession").mockResolvedValue(deviceSignIn);
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      await act(async () => { modeRadio(container, "Online mode").click(); });
      expect(SetHosting).not.toHaveBeenCalled();
      expect(modeRadio(container, "Local mode").getAttribute("aria-checked")).toBe("true");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });

  it("disables Online mode when the hosted server is not configured", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    vi.stubGlobal("location", { ...window.location, protocol: "wails:" });
    window.go = { main: { App: {
      GetHosting: vi.fn().mockResolvedValue({ mode: "local", hosted_url: "", local_running: true, error: "no server address" }),
    } } };
    await loadDesktopHosting();
    vi.spyOn(api, "authSession").mockResolvedValue(deviceSignIn);
    const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
    try {
      expect(modeRadio(container, "Online mode").disabled).toBe(true);
      expect(container.textContent).toContain("Online mode is unavailable: no server address");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });
});

describe("the desktop app's first start", () => {
  afterEach(async () => {
    delete (window as { go?: unknown }).go;
    await loadDesktopHosting();
  });

  it("asks where AgentMux runs before anything else", async () => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    const SetHosting = vi.fn().mockResolvedValue({ mode: "hosted", hosted_url: "https://hub.example", local_running: false });
    window.go = { main: { App: {
      GetHosting: vi.fn().mockResolvedValue({ mode: "", hosted_url: "https://hub.example", local_running: false }),
      SetHosting,
    } } };
    await loadDesktopHosting();
    const { container, root } = await render(<HostingGate><p>console</p></HostingGate>);
    try {
      expect(container.textContent).toContain("Where should AgentMux run?");
      expect(container.textContent).not.toContain("console");
      const hostedOption = Array.from(container.querySelectorAll("button")).find((button) => button.textContent?.includes("Online mode"))!;
      await act(async () => { hostedOption.click(); });
      const go = Array.from(container.querySelectorAll("button")).find((button) => button.textContent?.includes("Continue"))!;
      await act(async () => { go.click(); });
      expect(SetHosting).toHaveBeenCalledWith("hosted");
      expect(container.textContent).toContain("console");
    } finally {
      await act(async () => { root.unmount(); });
    }
  });
});

it("greets visitors of a hub's public Console with its homepage, then signs in on its own page", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("scrollTo", vi.fn());
  document.documentElement.dataset.hosted = "true";
  window.history.replaceState(null, "", "/");
  const authSession = vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  vi.spyOn(api, "identify").mockResolvedValue({ login: "ning", state: "registered", setup_required: false, registration_open: true });
  vi.spyOn(api, "signIn").mockResolvedValue({ account: { id: "acct_1", login: "ning", role: "member" } });
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.querySelector(".hosted-home")).not.toBeNull();
    expect(container.textContent).not.toContain("console");

    const signInLink = Array.from(container.querySelectorAll<HTMLAnchorElement>("a")).find((link) => link.getAttribute("href") === "/sign-in")!;
    await act(async () => { signInLink.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 })); });
    expect(window.location.pathname).toBe("/sign-in");
    expect(container.querySelector(".hosted-auth .sign-in-card")).not.toBeNull();
    expect(container.textContent).toContain("Sign in to AgentMux");

    await act(async () => { setInput(visibleInputs(container)[0], "ning"); });
    await act(async () => { submit(container); });
    authSession.mockResolvedValue({ ...signedOut, sign_in_required: false, authenticated: true, account: { id: "acct_1", login: "ning", role: "member" } });
    await act(async () => { setInput(visibleInputs(container)[0], "ning-password-1"); });
    await act(async () => { submit(container); });
    expect(container.textContent).toContain("console");
    // The signed-in Console lives at /, not at the sign-in page's address.
    expect(window.location.pathname).toBe("/");
  } finally {
    await act(async () => { root.unmount(); });
    delete document.documentElement.dataset.hosted;
    window.history.replaceState(null, "", "/");
  }
});

it("opens sign-up directly at /sign-up on a hub's public Console", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("scrollTo", vi.fn());
  document.documentElement.dataset.hosted = "true";
  window.history.replaceState(null, "", "/sign-up");
  vi.spyOn(api, "authSession").mockResolvedValue(signedOut);
  const { container, root } = await render(<SignInGate><p>console</p></SignInGate>);
  try {
    expect(container.textContent).toContain("Create account");
    expect(container.querySelector(".hosted-auth")).not.toBeNull();
    const home = container.querySelector<HTMLAnchorElement>(".hosted-auth-back")!;
    await act(async () => { home.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 })); });
    expect(window.location.pathname).toBe("/");
    expect(container.querySelector(".hosted-home")).not.toBeNull();
  } finally {
    await act(async () => { root.unmount(); });
    delete document.documentElement.dataset.hosted;
    window.history.replaceState(null, "", "/");
  }
});
