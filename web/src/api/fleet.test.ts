import { afterEach, describe, expect, it, vi } from "vitest";
import { fleetQuery, resolveMachineScope, setFleetStartupRetry } from "./client";
import { beginFleetWarningUpdate, currentFleetWarnings, currentOfflineTargets, fleetWarningMessage, fleetWarningResourceKey, fleetWarningWithContext, resetFleetWarnings } from "./fleetWarnings";
import { api, mergeFleetObservationOverview, mergeFleetUsage } from "./index";
import { fleetCall, fleetReadArray, interactiveFleetGet } from "./fleet";
import type { FleetBatchResult, ObservationOverview, UsageReport } from "./types";

function target<T>(id: string, name: string, key: string, data?: T, error?: string) {
  return {
    target: { id, name, kind: id === "local" ? "local" as const : "ssh" as const, trusted: true, online: !error },
    responses: [{ key, status: error ? 502 : 200, ok: !error, data, error, duration_ms: 1 }],
  };
}

describe("machine scope", () => {
  it("defaults missing legacy state to all machines", () => {
    expect(resolveMachineScope(null)).toBe("all");
    expect(resolveMachineScope("")).toBe("all");
    expect(resolveMachineScope("local")).toBe("local");
    expect(resolveMachineScope("ssh-1")).toBe("ssh-1");
  });

});

it("renders an empty fleet feedback report when a daemon returns null items", async () => {
  vi.stubGlobal("localStorage", { getItem: () => "all" });
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
    targets: [target("local", "Local", "feedback", { items: null, counts: { positive: 0, progress: 0, negative: 0 }, total: 0 })],
  }))));
  await expect(api.feedback()).resolves.toEqual({
    items: [], counts: { positive: 0, progress: 0, negative: 0 }, total: 0,
  });
});

afterEach(() => {
  resetFleetWarnings();
  vi.unstubAllGlobals();
});

describe("Console login identity", () => {
  it.each(["all", "local", "offline-ssh"])("checks the current session on this Console's own server with machine %s", async (machine) => {
    vi.stubGlobal("localStorage", { getItem: () => machine });
    const session = { accounts_enabled: true, setup_available: false, sign_in_required: false, authenticated: true, admin: true, sign_in_methods: ["password"] };
    const fetchMock = vi.fn(async (path: string, _init?: RequestInit) => path === "/api/v1/auth/session"
      ? new Response(JSON.stringify(session))
      : new Response("remote unavailable", { status: 502 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(api.authSession()).resolves.toEqual(session);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("X-AgentMux-Console")).toBe("1");
  });
});

describe("device ownership", () => {
  it("hands a device to an account, or back to administrators, on this Console's server", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "ssh-1" });
    const fetchMock = vi.fn(async (_path: string, _init?: RequestInit) => new Response(JSON.stringify({ ok: true })));
    vi.stubGlobal("fetch", fetchMock);

    await expect(api.assignDeviceOwner("dev_1", "acct_1")).resolves.toEqual({ ok: true });
    await api.assignDeviceOwner("dev_1", "");
    expect(fetchMock.mock.calls.map((call) => call[0])).toEqual(["/api/v1/devices/owner", "/api/v1/devices/owner"]);
    expect(JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))).toEqual({ id: "dev_1", account_id: "acct_1" });
    expect(JSON.parse(String(fetchMock.mock.calls[1]?.[1]?.body))).toEqual({ id: "dev_1", account_id: "" });
    expect(fetchMock.mock.calls[0]?.[1]?.method).toBe("POST");
  });
});

describe("Slack setup verification routing", () => {
  it("routes saved remote channels via fleet execute and local channels directly to local", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all" });
    const verifyResult = { ok: true, bot_ok: true, socket_ok: true, bot_name: "RemoteBot", team: "Acme" };
    const fetchMock = vi.fn(async (path: string, _init?: RequestInit) => {
      if (path === "/api/v1/remote/fleet/execute") {
        return new Response(JSON.stringify({
          targets: [target("ssh-1", "Remote Box", "verify", verifyResult)],
        }));
      }
      return new Response(JSON.stringify(verifyResult));
    });
    vi.stubGlobal("fetch", fetchMock);

    const remoteRes = await api.verifySlackSetup(
      { channel_id: "ch-remote", bot_token: "<redacted>", app_token: "<redacted>" },
      "ssh-1",
    );
    expect(remoteRes.ok).toBe(true);
    expect(remoteRes.bot_name).toBe("RemoteBot");
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/remote/fleet/execute");
    expect(JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))).toEqual({
      target_ids: ["ssh-1"],
      requests: [{
        key: "verify",
        method: "POST",
        path: "/api/v1/setup/slack/verify",
        body: { channel_id: "ch-remote", bot_token: "<redacted>", app_token: "<redacted>" },
      }],
    });

    vi.stubGlobal("localStorage", { getItem: () => "ssh-2" });
    await api.verifySlackSetup(
      { channel_id: "ch-local", bot_token: "<redacted>", app_token: "<redacted>" },
      "local",
    );
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/setup/slack/verify");

    await api.verifySlackSetup({ bot_token: "xoxb-new", app_token: "xapp-new" });
    expect(fetchMock.mock.calls[2]?.[0]).toBe("/api/v1/remote/proxy/ssh-2/setup/slack/verify");
  });
});

describe("fleet warning recovery", () => {
  it("identifies the failed endpoint and time without exposing query values", () => {
    const occurredAt = new Date("2026-09-06T08:00:00Z");
    expect(fleetWarningWithContext("Remote: EOF", { path: "/api/v1/providers?token=secret" }, occurredAt))
      .toBe(`Remote: EOF · GET /api/v1/providers · ${occurredAt.toLocaleString()}`);
  });
  it("deduplicates the same host timeout across tunnel and request errors", () => {
    beginFleetWarningUpdate("frameworks")([fleetWarningMessage("lemon_claw", "remote lemon_claw: open SSH tunnel to 127.0.0.1:8765: context deadline exceeded")]);
    beginFleetWarningUpdate("auth")([fleetWarningMessage("lemon_claw", "remote lemon_claw: context deadline exceeded")]);
    expect(currentFleetWarnings()).toEqual(["lemon_claw: request timed out"]);
    beginFleetWarningUpdate("frameworks")([]);
    expect(currentFleetWarnings()).toHaveLength(1);
    beginFleetWarningUpdate("auth")([]);
    expect(currentFleetWarnings()).toEqual([]);
  });

  it("distinguishes CLI identities but keeps date refreshes in the same read", () => {
    expect(fleetWarningResourceKey("/api/v1/frameworks/auth?kind=codex"))
      .not.toBe(fleetWarningResourceKey("/api/v1/frameworks/auth?kind=claude"));
    expect(fleetWarningResourceKey("/api/v1/usage?from=yesterday"))
      .toBe(fleetWarningResourceKey("/api/v1/usage?from=today"));
  });
  it("reports total failure and clears it only when the same read recovers", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "", setItem: () => undefined });
    let failure = true;
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
      targets: [target("ssh-1", "Remote", "data", failure ? undefined : [], failure ? "Host key verification failed" : undefined)],
    }), { status: 200 })));

    await expect(fleetReadArray("/api/v1/agents")).rejects.toThrow("Host key verification failed");
    expect(currentFleetWarnings()).toEqual([expect.stringContaining("Remote: Host key verification failed · GET /api/v1/agents · ")]);
    failure = false;
    await fleetQuery([{ key: "data", path: "/api/v1/usage?from=today" }]);
    expect(currentFleetWarnings()).toEqual([expect.stringContaining("Remote: Host key verification failed · GET /api/v1/agents · ")]);
    await fleetReadArray("/api/v1/agents");
    expect(currentFleetWarnings()).toEqual([]);
  });

  it("tracks transport failures and recovery even for raw fleet queries", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "" });
    vi.stubGlobal("fetch", vi.fn().mockRejectedValueOnce(new Error("Connection lost"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ targets: [target("ssh-1", "Remote", "usage", {})] }), { status: 200 })));
    await expect(fleetQuery([{ key: "usage", path: "/api/v1/usage?from=yesterday" }])).rejects.toThrow("Connection lost");
    expect(currentFleetWarnings()).toEqual([expect.stringContaining("Connection lost · GET /api/v1/usage · ")]);
    await fleetQuery([{ key: "usage", path: "/api/v1/usage?from=today" }]);
    expect(currentFleetWarnings()).toEqual([]);
  });

  it("ignores out-of-order results and requests from a previous machine scope", () => {
    const old = beginFleetWarningUpdate("agents");
    const current = beginFleetWarningUpdate("agents");
    current([]);
    old(["stale failure"]);
    expect(currentFleetWarnings()).toEqual([]);
    const pending = beginFleetWarningUpdate("usage");
    resetFleetWarnings();
    pending(["previous scope failure"]);
    expect(currentFleetWarnings()).toEqual([]);
  });
});

describe("fleet array responses", () => {
  it("treats a successful null list as empty rather than unavailable", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
      targets: [{
        target: { id: "ssh", name: "Remote", kind: "ssh", trusted: true, online: true },
        responses: [{ key: "data", status: 200, ok: true, data: null, duration_ms: 1 }],
      }],
    }), { status: 200, headers: { "Content-Type": "application/json" } })));
    await expect(fleetReadArray<{ id: string }>("/api/v1/guard/policies")).resolves.toEqual([]);
  });

});

describe("agents across machines", () => {
  it("lists every machine's agents with the machine each lives on, and skips a machine without them quietly", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify({
      targets: [
        target("local", "Local", "data", []),
        target("dev_1", "mini", "data", [{ id: "sa_ops", name: "Ops" }]),
        { target: { id: "dev_2", name: "old-box", kind: "link", trusted: true, online: true }, responses: [{ key: "data", status: 404, ok: false, error: "404 page not found" }] },
      ],
    }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(api.superAgents()).resolves.toEqual([{ id: "sa_ops", name: "Ops", target_id: "dev_1", target_name: "mini" }]);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/remote/fleet/query");
    expect(currentFleetWarnings()).toEqual([]);
  });

  it("deletes an agent on the machine that owns it and saves without the machine labels", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify(
      String(input).includes("/fleet/") ? { targets: [target("dev_1", "mini", "agent", { ok: true })] } : { id: "sa_ops" },
    ), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await api.deleteSuperAgent("sa_ops", "dev_1");
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/remote/fleet/execute");
    expect(JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))).toMatchObject({ target_ids: ["dev_1"], requests: [{ method: "DELETE", path: "/api/v1/super-agents?id=sa_ops" }] });
    await api.deleteSuperAgent("sa_ops");
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/super-agents?id=sa_ops");
    await api.saveSuperAgent({ id: "sa_ops", name: "Ops", router_agent_id: "sar_ops", max_concurrency: 2, workers: [], sources: [], enabled: true, target_id: "local", target_name: "Local" });
    expect(JSON.parse(String(fetchMock.mock.calls[2]?.[1]?.body))).toEqual({ id: "sa_ops", name: "Ops", router_agent_id: "sar_ops", max_concurrency: 2, workers: [], sources: [], enabled: true });
  });
});

describe("interactive fleet reads", () => {
  it("uses the only target when the selected scope is all machines", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify({
      targets: [target("local", "Local", "data", { kind: "codex", state: "authenticated", installed: true, login_supported: true })],
    }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(api.frameworkAuth("codex"))
      .resolves.toMatchObject({ kind: "codex", state: "authenticated", target_id: "local" });
    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body));
    expect(body.target_ids).toEqual(["all"]);
  });

  it("still requires a selection when all machines resolves to multiple targets", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
      targets: [
        target("local", "Local", "data", { state: "authenticated" }),
        target("ssh-1", "Remote", "data", { state: "authenticated" }),
      ],
    }), { status: 200, headers: { "Content-Type": "application/json" } })));

    await expect(interactiveFleetGet("/api/v1/frameworks/auth?kind=codex"))
      .rejects.toThrow("Choose one machine for this interactive operation.");
  });
});

describe("fleet actions", () => {
  it("allows safe routine actions to skip the fleet confirmation", async () => {
    const confirm = vi.fn(() => false);
    vi.stubGlobal("window", { confirm, dispatchEvent: vi.fn() });
    vi.stubGlobal("document", { documentElement: { lang: "zh-CN" } });
    vi.stubGlobal("localStorage", { getItem: () => "", setItem: () => undefined });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
      targets: [{
        target: { id: "local", name: "Local", kind: "local", trusted: true, online: true },
        responses: [{ key: "monitor", status: 200, ok: true, data: { ok: true }, duration_ms: 1 }],
      }],
    }), { status: 200, headers: { "Content-Type": "application/json" } })));

    await expect(fleetCall(
      { key: "monitor", method: "POST", path: "/api/v1/providers/monitor/run", body: {} },
      ["all"],
      { confirm: false },
    )).resolves.toMatchObject({ first: { ok: true } });
    expect(confirm).not.toHaveBeenCalled();
  });

  it("updates only the framework row's machine without a fleet confirmation", async () => {
    const confirm = vi.fn(() => false);
    vi.stubGlobal("window", { confirm, dispatchEvent: vi.fn() });
    vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify({
      targets: [{
        target: { id: "ssh-1", name: "Remote", kind: "ssh", trusted: true, online: true },
        // The machine runs the update as a background operation; this one
        // has already settled when the start returns.
        responses: [{ key: "operation", status: 200, ok: true, data: {
          id: "fwop-1", kind: "codex", action: "update", state: "succeeded", progress: { phase: "complete", percent: 100 },
          result: { kind: "codex", action: "update", ok: true }, started_at: "2026-11-19T12:00:00Z", updated_at: "2026-11-19T12:00:00Z",
        }, duration_ms: 1 }],
      }],
    }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(api.installFramework("codex", "update", undefined, false, "ssh-1")).resolves.toMatchObject({ ok: true });
    expect(confirm).not.toHaveBeenCalled();
    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body));
    expect(body.target_ids).toEqual(["ssh-1"]);
    expect(body.requests[0]).toMatchObject({ method: "POST", path: "/api/v1/frameworks/operations" });
  });

	it("installs a managed CLI only on explicitly selected machines without a second confirmation", async () => {
		const confirm = vi.fn(() => false);
		vi.stubGlobal("window", { confirm, dispatchEvent: vi.fn() });
		vi.stubGlobal("localStorage", { getItem: () => "all", setItem: () => undefined });
		const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify({
			targets: [
				{
					target: { id: "local", name: "Local", kind: "local", trusted: true, online: true },
					responses: [{ key: "install", status: 200, ok: true, data: { id: "opencli", action: "install", ok: true }, duration_ms: 1 }],
				},
				{
					target: { id: "ssh-1", name: "Remote", kind: "ssh", trusted: true, online: true },
					responses: [{ key: "install", status: 200, ok: true, data: { id: "opencli", action: "install", ok: true }, duration_ms: 1 }],
				},
			],
		}), { status: 200, headers: { "Content-Type": "application/json" } }));
		vi.stubGlobal("fetch", fetchMock);

		const result = await api.installCLI("opencli", "install", undefined, false, ["local", "ssh-1"]);
		expect(result.successes).toHaveLength(2);
		expect(confirm).not.toHaveBeenCalled();
		const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body));
		expect(body.target_ids).toEqual(["local", "ssh-1"]);
	});
});

describe("fleet mergers", () => {
  it("sums usage and preserves partial failure warnings", () => {
    const report = (tokens: number, estimated: number): UsageReport => ({
      period: "daily",
      totals: { input_tokens: tokens, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, cost_usd: tokens / 100, records: 1, sessions: 1, estimated_tokens: estimated, estimated_records: estimated > 0 ? 1 : 0 },
      buckets: [{
        key: "2026-08-30 10:00",
        totals: { input_tokens: tokens, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, cost_usd: tokens / 100, records: 1, sessions: 1, estimated_tokens: estimated, estimated_records: estimated > 0 ? 1 : 0 },
        by_runtime: [{ runtime: "codex", tokens, cost_usd: tokens / 100, estimated_tokens: estimated }],
        by_model: [{ model: "gpt-5", tokens, cost_usd: tokens / 100, estimated_tokens: estimated }],
      }],
      by_model: [], by_source: [], by_agent: [{ agent: "demo", tokens, cost_usd: tokens / 100 }], by_runtime: [{ runtime: "codex", tokens, cost_usd: tokens / 100, estimated_tokens: estimated }],
      // Filter choices are summed across machines; an older build sends none.
      facets: tokens === 10
        ? { models: [{ value: "gpt-5", tokens: 10 }, { value: "o4", tokens: 4 }], runtimes: [], agents: [] }
        : { models: [{ value: "gpt-5", tokens: 21 }], runtimes: [], agents: [] },
    });
    const batch: FleetBatchResult<UsageReport> = { targets: [
      target("local", "Local", "usage", report(10, 2)),
      target("ssh", "Remote", "usage", report(20, 3)),
      target("down", "Down", "usage", undefined, "offline"),
    ] };
    const merged = mergeFleetUsage(batch);
    expect(merged.totals.input_tokens).toBe(30);
    expect(merged.totals.estimated_tokens).toBe(5);
    expect(merged.buckets[0].totals.input_tokens).toBe(30);
    expect(merged.buckets[0].by_runtime?.[0].tokens).toBe(30);
    expect(merged.buckets[0].by_runtime?.[0].estimated_tokens).toBe(5);
    expect(merged.buckets[0].by_model).toEqual([{ model: "gpt-5", tokens: 30, cost_usd: expect.closeTo(0.3), estimated_tokens: 5 }]);
    expect(merged.by_machine?.[0].buckets?.[0].key).toBe("2026-08-30 10:00");
    // One agent or project is one row, whichever machines it ran on.
    expect(merged.by_agent).toEqual([expect.objectContaining({ agent: "demo", tokens: 30 })]);
    expect(merged.facets?.models).toEqual([{ value: "gpt-5", tokens: 31 }, { value: "o4", tokens: 4 }]);
    expect(merged.facets?.agents).toEqual([]);
    expect(merged.warnings).toContain("Down: offline");
  });

  it("recomputes observability error rate", () => {
    const overview = (traces: number, failed: number): ObservationOverview => ({ traces, failed_traces: failed, usage: { total_tokens: traces * 10 } });
    const batch: FleetBatchResult<ObservationOverview> = { targets: [
      target("local", "Local", "overview", overview(4, 1)),
      target("ssh", "Remote", "overview", overview(6, 2)),
    ] };
    const merged = mergeFleetObservationOverview(batch);
    expect(merged.traces).toBe(10);
    expect(merged.error_rate).toBe(0.3);
    expect(merged.usage?.total_tokens).toBe(100);
  });
});

describe("data an offline linked machine last reported", () => {
  const reportedAt = "2026-11-12T12:00:00Z";

  it("is shown with its age instead of as a failed load", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all" });
    const stale = target("dev_1", "home-box", "data", [{ id: "a" }]);
    stale.target.kind = "link" as never;
    stale.target.online = false;
    Object.assign(stale.responses[0], { reported_at: reportedAt });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ targets: [target("local", "Local machine", "data", [{ id: "b" }]), stale] }))));

    const items = await fleetReadArray<{ id: string }>("/api/v1/agent-instances");
    expect(items.map((item) => `${item.target_name}:${item.id}`)).toEqual(["Local machine:b", "home-box:a"]);
    expect(currentFleetWarnings()).toEqual(["home-box is offline; showing the data it last reported"]);
    // Another list of the same machine, reported at another time, adds nothing.
    Object.assign(stale.responses[0], { reported_at: "2026-11-12T12:05:00Z" });
    await fleetReadArray<{ id: string }>("/api/v1/channels");
    expect(currentFleetWarnings()).toHaveLength(1);

    expect(currentOfflineTargets()).toEqual(["dev_1"]);

    // Once the machine answers for itself again the notice goes.
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ targets: [target("dev_1", "home-box", "data", [{ id: "a" }])] }))));
    await fleetReadArray<{ id: string }>("/api/v1/agent-instances");
    await fleetReadArray<{ id: string }>("/api/v1/channels");
    expect(currentFleetWarnings()).toEqual([]);
    expect(currentOfflineTargets()).toEqual([]);
  });

  it("remembers which machines failed because they were offline", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all" });
    const failed = (id: string, name: string, error: string) => ({
      target: { id, name, kind: "link", trusted: true, online: false },
      responses: [{ key: "tools", status: 502, ok: false, error }],
    });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ targets: [
      failed("dev_1", "home-box", "device is offline"),
      failed("dev_2", "gpu-box", "remote gpu-box: connection refused"),
    ] }))));
    await fleetQuery([{ key: "tools", path: "/api/v1/tools" }]).catch(() => undefined);
    expect(currentFleetWarnings()).toHaveLength(2);
    // Only the machine that is merely away can come back by itself.
    expect(currentOfflineTargets()).toEqual(["dev_1"]);
  });

  it("is noticed when that one machine is selected", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "dev_1" });
    const fetchMock = vi.fn(async (_path: string) => new Response("[]", { headers: { "X-AgentMux-Reported-At": reportedAt } }));
    vi.stubGlobal("fetch", fetchMock);
    await api.superAgents();
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/remote/proxy/dev_1/super-agents");
    expect(currentFleetWarnings()).toEqual(["This machine is offline; showing the data it last reported"]);

    vi.stubGlobal("fetch", vi.fn(async () => new Response("[]")));
    await api.superAgents();
    expect(currentFleetWarnings()).toEqual([]);
  });
});

describe("machines found offline as the Console starts", () => {
  const offline = (id: string, name: string) => ({
    target: { id, name, kind: "link", trusted: true, online: false },
    responses: [{ key: "tools", status: 502, ok: false, error: "device is offline" }],
  });
  afterEach(() => setFleetStartupRetry({ windowMs: 30_000, delaysMs: [] }));

  it("are asked again before they are reported", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all" });
    setFleetStartupRetry({ windowMs: Number.MAX_SAFE_INTEGER, delaysMs: [0, 0] });
    const bodies: { target_ids: string[] }[] = [];
    const answers = [
      { targets: [target("local", "Local machine", "tools", { clis: [] }), offline("dev_1", "home-box"), offline("dev_2", "gpu-box")] },
      { targets: [target("dev_1", "home-box", "tools", { clis: [] }), offline("dev_2", "gpu-box")] },
      { targets: [target("dev_2", "gpu-box", "tools", { clis: [] })] },
    ];
    vi.stubGlobal("fetch", vi.fn(async (_path: string, init: RequestInit) => {
      bodies.push(JSON.parse(String(init.body)));
      return new Response(JSON.stringify(answers[bodies.length - 1]));
    }));

    const result = await fleetQuery<{ clis: unknown[] }>([{ key: "tools", path: "/api/v1/tools" }]);
    // Only the machines still away are asked again.
    expect(bodies.map((body) => body.target_ids)).toEqual([["all"], ["dev_1", "dev_2"], ["dev_2"]]);
    expect(result.targets.map((item) => [item.target.id, item.responses[0].ok])).toEqual([["local", true], ["dev_1", true], ["dev_2", true]]);
    expect(currentFleetWarnings()).toEqual([]);
  });

  it("are reported at once later on", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "all" });
    setFleetStartupRetry({ windowMs: 0, delaysMs: [0, 0] });
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ targets: [offline("dev_1", "home-box")] })));
    vi.stubGlobal("fetch", fetchMock);
    await fleetQuery([{ key: "tools", path: "/api/v1/tools" }]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(currentFleetWarnings()).toHaveLength(1);
  });
});
