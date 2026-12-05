import { afterEach, describe, expect, it, vi } from "vitest";
import { APIError } from "./client";
import { libraryAPI } from "./library";

afterEach(() => {
  vi.unstubAllGlobals();
});

function stubFetch(respond: (path: string, init?: RequestInit) => Response) {
  const fetchMock = vi.fn(async (path: string, init?: RequestInit) => respond(path, init));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("shared library API", () => {
  it("asks the Console's own server, whatever machine is selected", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "ssh-1" });
    const fetchMock = stubFetch(() => new Response(JSON.stringify({ ok: true })));

    await libraryAPI.get();
    await libraryAPI.saveInstructions("Be brief.");
    await libraryAPI.topic("deploy rules.md");
    await libraryAPI.saveTopic({ file: "deploys.md", title: "Deploys", description: "", content: "Deploy on Tuesdays." });
    await libraryAPI.deleteTopic("deploys.md");
    await libraryAPI.discover();
    await libraryAPI.discover("claudecode");
    await libraryAPI.sync();
    await libraryAPI.syncNow();

    expect(fetchMock.mock.calls.map(([path, init]) => [init?.method ?? "GET", path, init?.body])).toEqual([
      ["GET", "/api/v1/library", undefined],
      ["PUT", "/api/v1/library/instructions", JSON.stringify({ instructions: "Be brief." })],
      ["GET", "/api/v1/library/memory?file=deploy%20rules.md", undefined],
      ["PUT", "/api/v1/library/memory", JSON.stringify({ file: "deploys.md", title: "Deploys", description: "", content: "Deploy on Tuesdays." })],
      ["DELETE", "/api/v1/library/memory?file=deploys.md", undefined],
      ["GET", "/api/v1/library/discovery", undefined],
      ["GET", "/api/v1/library/discovery?framework=claudecode", undefined],
      ["GET", "/api/v1/library/sync", undefined],
      ["POST", "/api/v1/library/sync", "{}"],
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      expect(new Headers(init?.headers).get("X-AgentMux-Console")).toBe("1");
    }
  });

  it("sends replace only when asked to", async () => {
    const fetchMock = stubFetch(() => new Response(JSON.stringify({ results: [{ id: "codex:skill:deploy", target: "deploy" }] })));

    await expect(libraryAPI.importItems(["codex:skill:deploy"])).resolves.toEqual({ results: [{ id: "codex:skill:deploy", target: "deploy" }] });
    await libraryAPI.importItems(["codex:skill:deploy"], true);

    expect(fetchMock.mock.calls.map(([path, init]) => [init?.method, path, init?.body])).toEqual([
      ["POST", "/api/v1/library/import", JSON.stringify({ ids: ["codex:skill:deploy"] })],
      ["POST", "/api/v1/library/import", JSON.stringify({ ids: ["codex:skill:deploy"], replace: true })],
    ]);
  });

  it("reports the server's reason for a refusal", async () => {
    stubFetch(() => new Response(JSON.stringify({ error: "the shared AGENTS.md may hold at most 64 KB; it would hold 80 KB" }), { status: 400 }));

    const refusal = await libraryAPI.saveInstructions("x").catch((error: unknown) => error);
    expect(refusal).toBeInstanceOf(APIError);
    expect((refusal as APIError).message).toBe("the shared AGENTS.md may hold at most 64 KB; it would hold 80 KB");
  });

  it("returns the sync status as the server gave it", async () => {
    const status = { role: "node", following: true, synced_at: "2026-12-04T08:00:00Z", needs_credentials: { github: ["GITHUB_TOKEN"] }, interval: "5m0s" };
    stubFetch(() => new Response(JSON.stringify(status)));

    await expect(libraryAPI.sync()).resolves.toEqual(status);
    await expect(libraryAPI.syncNow()).resolves.toEqual(status);
  });

  it("reports why a library that follows its hub refused a change", async () => {
    stubFetch(() => new Response(JSON.stringify({ error: "this library follows the hub; change it there" }), { status: 409 }));

    for (const write of [
      () => libraryAPI.saveInstructions("x"),
      () => libraryAPI.saveTopic({ file: "a.md", title: "A", description: "", content: "x" }),
      () => libraryAPI.deleteTopic("a.md"),
      () => libraryAPI.importItems(["codex:skill:deploy"]),
    ]) {
      const refusal = await write().catch((error: unknown) => error);
      expect(refusal).toBeInstanceOf(APIError);
      expect((refusal as APIError).status).toBe(409);
      expect((refusal as APIError).message).toBe("this library follows the hub; change it there");
    }
  });
});
