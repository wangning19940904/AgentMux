// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../i18n";
import { clearResourceCache } from "../resourceCache";
import { clearUsageAnswers } from "./usage/usageData";

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return {
    ...actual,
    activeMachineScope: vi.fn(() => "local"),
    api: {
      usage: vi.fn(),
      usageDisplaySettings: vi.fn(),
      agentInstances: vi.fn(),
      superAgents: vi.fn(),
      channelHealth: vi.fn(),
      frameworkHealthOverview: vi.fn(),
      fleet: vi.fn(),
      usageSources: vi.fn(),
      localStatus: vi.fn(),
      superAgentWork: vi.fn(),
    },
  };
});

const { api } = await import("../api");
const { OverviewPanel } = await import("./OverviewPanel");

type Resolved<T extends (...args: never[]) => unknown> = Awaited<ReturnType<T>>;

function emptyUsageReport() {
  return {
    period: "hourly",
    from: "2026-10-14",
    to: "2026-10-14",
    totals: {
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      cost_usd: 0,
      records: 0,
      sessions: 0,
      estimated_tokens: 0,
      estimated_records: 0,
    },
    buckets: [],
    by_model: [],
    by_runtime: [],
    by_agent: [],
    by_source: [],
  };
}

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-10-14T15:00:00"));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  clearResourceCache();
  clearUsageAnswers();
  vi.mocked(api.usage).mockResolvedValue(emptyUsageReport() as Resolved<typeof api.usage>);
  vi.mocked(api.usageDisplaySettings).mockResolvedValue({ currency: "cny", cny_rate: 7 });
  vi.mocked(api.agentInstances).mockResolvedValue([]);
  vi.mocked(api.superAgents).mockResolvedValue([]);
  vi.mocked(api.channelHealth).mockResolvedValue([]);
  vi.mocked(api.frameworkHealthOverview).mockResolvedValue([]);
  vi.mocked(api.fleet).mockResolvedValue({ source: "local", fetched_at: "2026-10-14T07:00:00Z", machines: [] });
  vi.mocked(api.usageSources).mockResolvedValue([]);
  vi.mocked(api.localStatus).mockResolvedValue({ ok: true, version: "0.2.0" });
  vi.mocked(api.superAgentWork).mockResolvedValue([]);
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

async function mount(language: "en" | "zh" = "en") {
  await act(async () => root.render(<I18nProvider language={language}><OverviewPanel /></I18nProvider>));
  await act(async () => { await vi.advanceTimersByTimeAsync(0); });
}

describe("overview dashboard", () => {
  it("shows KPIs, top rankings, health issues, active work, and agents at a glance", async () => {
    vi.mocked(api.usage).mockResolvedValue({
      period: "hourly",
      from: "2026-10-14",
      to: "2026-10-14",
      totals: {
        input_tokens: 40_000,
        output_tokens: 10_000,
        cache_read_tokens: 50_000,
        cache_write_tokens: 0,
        cost_usd: 2.0,
        records: 18,
        sessions: 4,
        estimated_tokens: 0,
        estimated_records: 0,
      },
      buckets: [
        {
          key: "2026-10-14 14:00",
          totals: { input_tokens: 40_000, output_tokens: 10_000, cache_read_tokens: 50_000, cache_write_tokens: 0, cost_usd: 2.0, records: 18, sessions: 4, estimated_tokens: 0, estimated_records: 0 },
          by_runtime: [{ runtime: "codex", tokens: 100_000, cost_usd: 2.0 }],
          by_model: [{ model: "gpt-6.2-sol", tokens: 100_000, cost_usd: 2.0 }],
        },
      ],
      by_runtime: [{ runtime: "codex", tokens: 100_000, cost_usd: 2.0 }],
      by_model: [{ model: "gpt-6.2-sol", tokens: 100_000, cost_usd: 2.0 }],
      by_agent: [{ agent: "agent:sa_ops", tokens: 100_000, cost_usd: 2.0 }],
      by_source: [],
    } as unknown as Resolved<typeof api.usage>);
    vi.mocked(api.agentInstances).mockResolvedValue([
      { id: "ag_helper", name: "Helper", runtime_id: "claude", enabled: true },
      { id: "sar_ops", name: "Ops router", runtime_id: "codex", enabled: true, source: "super_agent_router" },
    ] as Resolved<typeof api.agentInstances>);
    vi.mocked(api.superAgents).mockResolvedValue([
      {
        id: "sa_ops",
        name: "Ops Pilot",
        router_agent_id: "sar_ops",
        router_runtime: "codex",
        max_concurrency: 2,
        workers: [],
        sources: [],
        enabled: true,
      },
    ] as Resolved<typeof api.superAgents>);
    vi.mocked(api.channelHealth).mockResolvedValue([
      { id: "ch_ok", name: "Feishu Ops", type: "feishu", agent_id: "ag_helper", enabled: true, state: "running", connected: true },
      { id: "ch_bad", name: "Alert Bot", type: "feishu", enabled: true, state: "error", connected: false, error: "token expired" },
    ] as Resolved<typeof api.channelHealth>);
    vi.mocked(api.frameworkHealthOverview).mockResolvedValue([
      { kind: "codex", ok: true, latency_ms: 1200, checked_at: "2026-10-14T06:00:00Z" },
      { kind: "claude", ok: false, latency_ms: 0, error_detail: "auth required", checked_at: "2026-10-14T06:10:00Z" },
    ] as Resolved<typeof api.frameworkHealthOverview>);
    vi.mocked(api.superAgentWork).mockResolvedValue([
      {
        target_id: "local",
        target_name: "Local",
        work: {
          routing: [],
          tickets: [
            {
              id: "tk_1",
              super_agent_id: "sa_ops",
              super_agent_name: "Ops Pilot",
              title: "Investigate deploy alert",
              worker: "codex",
              runtime: "codex",
              status: "running",
              created_at: "2026-10-14T14:55:00Z",
              updated_at: "2026-10-14T14:58:00Z",
            },
          ],
          timers: [],
          events: [],
        },
      },
    ] as unknown as Resolved<typeof api.superAgentWork>);

    await mount("en");

    const kpis = [...container.querySelectorAll(".overview-kpi-tile")].map((tile) => tile.textContent ?? "");
    expect(kpis).toHaveLength(4);
    expect(kpis[0]).toContain("2");
    expect(kpis[0]).toContain("2 enabled");
    expect(kpis[1]).toContain("1");
    expect(kpis[1]).toContain("1 running");
    expect(kpis[2]).toContain("100.00K");
    expect(kpis[3]).toContain("¥14.00");

    expect(container.querySelector('.overview-health-pill')?.textContent).toContain("2 need attention");
    const attention = container.querySelector(".overview-attention-block")?.textContent ?? "";
    expect(attention).toContain("Alert Bot");
    expect(attention).toContain("token expired");
    expect(attention).toContain("auth required");

    expect(container.textContent).toContain("gpt-6.2-sol");
    expect(container.textContent).toContain("Ops Pilot");
    expect(container.textContent).toContain("Investigate deploy alert");

    const rankingLinks = [...container.querySelectorAll<HTMLAnchorElement>(".overview-rank-link")];
    expect(rankingLinks.some((link) => link.getAttribute("href")?.includes("framework=codex"))).toBe(true);
    expect(rankingLinks.some((link) => link.getAttribute("href")?.includes("model=gpt-6.2-sol"))).toBe(true);
  });

  it("shows local machine online when standalone and switches usage ranges", async () => {
    await mount("zh");

    expect(container.textContent).toContain("本机运行中 · v0.2.0");
    expect(container.querySelector(".overview-attention-block")).toBeNull();
    expect(container.textContent).toContain("当前没有正在执行的任务");

    const sevenDaysButton = [...container.querySelectorAll<HTMLButtonElement>(".statistics-range button")]
      .find((button) => button.textContent === "近 7 天");
    expect(sevenDaysButton).toBeTruthy();
    await act(async () => { sevenDaysButton!.click(); });
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });

    expect(vi.mocked(api.usage)).toHaveBeenCalledWith("hourly", "2026-10-08", "2026-10-14", {});
  });
});
