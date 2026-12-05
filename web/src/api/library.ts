// The shared library: one AGENTS.md and a shared memory that every agent on a
// machine shares, plus what the installed agent frameworks hold that could go
// into it. Like the mailbox, these calls always go to the Console's own
// server: the library and the frameworks' files belong to that machine.
import { delChecked, getChecked, postChecked, putChecked } from "./client";

export interface LibraryTopic {
  file: string;
  title: string;
  description?: string;
  bytes: number;
  // The scan item the topic was imported from.
  source?: string;
  // Set when one topic is read, not in a list.
  content?: string;
}

export interface LibraryView {
  dir: string;
  instructions_path: string;
  instructions: string;
  memory: LibraryTopic[] | null;
  // The frameworks a scan can read.
  frameworks: string[] | null;
  // The library is this machine's hub's: it cannot be changed here, and a
  // write is refused with HTTP 409.
  following: boolean;
}

// hub: linked machines mirror this machine's library. node: this machine
// mirrors its hub's. standalone: linked to none.
export type LibrarySyncRole = "hub" | "node" | "standalone";

// How this machine's library stands against its hub's. The server leaves out
// what is empty, so a new answer replaces the old one whole.
export interface LibrarySyncStatus {
  role: LibrarySyncRole;
  following: boolean;
  digest?: string;
  // The last successful mirror.
  synced_at?: string;
  // What this machine got from the hub: skills by name with their digest,
  // and MCP servers by name.
  skills?: Record<string, string>;
  mcp_servers?: string[];
  // Hub items this machine did not take, each a sentence to show.
  conflicts?: string[];
  // Per MCP server, the environment variables not set on this machine.
  needs_credentials?: Record<string, string[]>;
  // On a node: what the hub holds and does not share, as sentences.
  skipped?: string[];
  // When the hub was last asked, and why that failed. After a failure the
  // library stays as last mirrored.
  checked_at?: string;
  error?: string;
  // On the hub: what it holds and does not share, as sentences.
  without_share?: string[];
  // How often a node asks its hub, as Go prints a duration: "5m0s".
  interval: string;
}

export type LibraryItemKind = "instructions" | "memory" | "mcp_server" | "skill";
export type LibraryItemState = "new" | "imported" | "differs";

// An MCP server as a scan shows it: environment values are left out and
// arguments that look like credentials are masked.
export interface LibraryMCPView {
  transport: string;
  command?: string;
  args?: string[];
  url?: string;
  env_keys?: string[];
}

export interface LibraryItem {
  id: string;
  framework: string;
  kind: LibraryItemKind;
  name: string;
  description?: string;
  // The project a memory file belongs to in its framework.
  group?: string;
  path: string;
  bytes?: number;
  preview?: string;
  mcp?: LibraryMCPView;
  state: LibraryItemState;
  // What an import leaves out, or why there can be none.
  note?: string;
  blocked?: boolean;
}

export interface LibraryFrameworkScan {
  framework: string;
  name: string;
  root: string;
  items: LibraryItem[] | null;
}

export interface LibraryScan {
  frameworks: LibraryFrameworkScan[] | null;
  scanned_at: string;
}

export interface LibraryImportResult {
  id: string;
  // What the library now holds for the item.
  target?: string;
  error?: string;
}

export type LibraryTopicInput = Pick<LibraryTopic, "file" | "title" | "description" | "content">;

const local = { local: true } as const;
const topicPath = (file: string) => `/api/v1/library/memory?file=${encodeURIComponent(file)}`;

export const libraryAPI = {
  get: () => getChecked<LibraryView>("/api/v1/library", local),
  saveInstructions: (instructions: string) =>
    putChecked<{ ok: boolean }>("/api/v1/library/instructions", { instructions }, local),
  topic: (file: string) => getChecked<LibraryTopic>(topicPath(file), local),
  saveTopic: (topic: LibraryTopicInput) => putChecked<{ ok: boolean }>("/api/v1/library/memory", topic, local),
  deleteTopic: (file: string) => delChecked(topicPath(file)),
  // Reads the frameworks' own files on this machine; it changes nothing there.
  discover: (framework = "") =>
    getChecked<LibraryScan>(`/api/v1/library/discovery${framework ? `?framework=${encodeURIComponent(framework)}` : ""}`, local),
  // replace overwrites a skill or MCP server the library already holds under
  // the same name with other content.
  importItems: (ids: string[], replace = false) =>
    postChecked<{ results: LibraryImportResult[] | null }>("/api/v1/library/import", replace ? { ids, replace: true } : { ids }, local),
  // The sync status as the server holds it, without asking the hub.
  sync: () => getChecked<LibrarySyncStatus>("/api/v1/library/sync", local),
  // Asks the hub now, mirrors what it holds, and returns the new status.
  syncNow: () => postChecked<LibrarySyncStatus>("/api/v1/library/sync", {}, local),
};
