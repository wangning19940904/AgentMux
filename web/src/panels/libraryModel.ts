import type {
  LibraryImportResult,
  LibraryItem,
  LibraryItemKind,
  LibraryScan,
  LibrarySyncStatus,
  LibraryView,
} from "../api/library";

// The order a framework's findings are listed in.
export const LIBRARY_KINDS: LibraryItemKind[] = ["instructions", "memory", "mcp_server", "skill"];

export type LibraryKindGroup = { kind: LibraryItemKind; items: LibraryItem[] };
export type LibraryFrameworkGroup = {
  framework: string;
  name: string;
  root: string;
  count: number;
  kinds: LibraryKindGroup[];
};

// groupScan lists what a scan found by framework, then by kind, leaving out
// kinds and frameworks with nothing in them.
export function groupScan(scan: LibraryScan | null | undefined): LibraryFrameworkGroup[] {
  return (scan?.frameworks ?? [])
    .map((found) => {
      const items = found.items ?? [];
      const kinds = LIBRARY_KINDS
        .map((kind) => ({ kind, items: items.filter((item) => item.kind === kind) }))
        .filter((group) => group.items.length > 0);
      return {
        framework: found.framework,
        name: found.name || found.framework,
        root: found.root,
        count: kinds.reduce((total, group) => total + group.items.length, 0),
        kinds,
      };
    })
    .filter((group) => group.count > 0);
}

export function scanItems(scan: LibraryScan | null | undefined): LibraryItem[] {
  return groupScan(scan).flatMap((group) => group.kinds.flatMap((kind) => kind.items));
}

// An item can be picked for an import unless the scan blocked it or the
// library already holds it as it is.
export function itemSelectable(item: LibraryItem): boolean {
  return !item.blocked && item.state !== "imported";
}

// selectedItems are the picked items an import can take, in scan order.
export function selectedItems(scan: LibraryScan | null | undefined, selected: ReadonlySet<string>): LibraryItem[] {
  return scanItems(scan).filter((item) => selected.has(item.id) && itemSelectable(item));
}

// A skill or an MCP server that differs would overwrite something else of
// that name, so it needs replace and the operator's word. An instruction file
// or a memory file replaces only its own earlier import and needs neither.
export function itemNeedsReplace(item: LibraryItem): boolean {
  return item.state === "differs" && (item.kind === "skill" || item.kind === "mcp_server");
}

export function selectionNeedsReplace(items: ReadonlyArray<LibraryItem>): boolean {
  return items.some(itemNeedsReplace);
}

export type LibraryImportRequest = { ids: string[]; replace: boolean };

// importRequests splits a selection so replace reaches only the items the
// operator confirmed replacing: everything else goes without it, and the
// library still refuses an overwrite nobody asked for.
export function importRequests(items: ReadonlyArray<LibraryItem>): LibraryImportRequest[] {
  const plain = items.filter((item) => !itemNeedsReplace(item)).map((item) => item.id);
  const replacing = items.filter(itemNeedsReplace).map((item) => item.id);
  return [
    ...(plain.length > 0 ? [{ ids: plain, replace: false }] : []),
    ...(replacing.length > 0 ? [{ ids: replacing, replace: true }] : []),
  ];
}

export function failedImportIDs(results: ReadonlyArray<LibraryImportResult>): string[] {
  return results.filter((result) => Boolean(result.error)).map((result) => result.id);
}

// The server's rule for a shared memory file name. MEMORY.md is the index.
const TOPIC_FILE = /^[a-z0-9][a-z0-9._-]{0,95}\.md$/;

export function validTopicFile(file: string): boolean {
  return TOPIC_FILE.test(file) && file !== "memory.md";
}

// topicFileFromTitle proposes a file name for a new topic, or nothing when
// the title has no letters or digits a file name can keep.
export function topicFileFromTitle(title: string): string {
  const base = title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60).replace(/-+$/, "");
  if (!base) return "";
  const file = `${base}.md`;
  return validTopicFile(file) ? file : "";
}

// How an MCP server is started or reached, as one line.
export function mcpCommandLine(item: LibraryItem): string {
  const mcp = item.mcp;
  if (!mcp) return "";
  return [mcp.command || mcp.url, ...(mcp.args ?? [])].filter(Boolean).join(" ");
}

// The library is its hub's and cannot be changed on this machine. Either
// answer saying so is enough: the two are read one after the other, and a
// write the server would refuse is not offered.
export function libraryReadOnly(
  view: Pick<LibraryView, "following"> | null | undefined,
  sync: Pick<LibrarySyncStatus, "following"> | null | undefined,
): boolean {
  return Boolean(view?.following || sync?.following);
}

// node: this machine mirrors its hub, or will once the hub answers.
// hub: linked machines mirror this one. A machine linked to none gets no notice.
export type LibrarySyncNotice = "node" | "hub";

export function syncNotice(sync: Pick<LibrarySyncStatus, "role"> | null | undefined): LibrarySyncNotice | null {
  return sync?.role === "node" || sync?.role === "hub" ? sync.role : null;
}

export type LibraryCredentialLine = { server: string; variables: string[] };

// credentialLines lists, by server name, the environment variables an MCP
// server from the hub still needs on this machine.
export function credentialLines(needs: Record<string, string[] | null> | null | undefined): LibraryCredentialLine[] {
  return Object.entries(needs ?? {})
    .map(([server, variables]) => ({ server, variables: variables ?? [] }))
    .filter((line) => line.variables.length > 0)
    .sort((a, b) => a.server.localeCompare(b.server));
}

// syncMinutes reads how often a node asks its hub, as Go prints a duration
// ("5m0s", "1h30m0s"), in whole minutes. It is 5, the server's interval,
// when the text is not such a duration.
export function syncMinutes(interval: string | null | undefined): number {
  const match = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+(?:\.\d+)?)s)?$/.exec(interval ?? "");
  if (!match || !match[0]) return 5;
  const seconds = Number(match[1] ?? 0) * 3600 + Number(match[2] ?? 0) * 60 + Number(match[3] ?? 0);
  return seconds > 0 ? Math.max(1, Math.round(seconds / 60)) : 5;
}
