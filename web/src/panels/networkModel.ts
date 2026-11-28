import type {
  Card,
  CardContact,
  CardDocument,
  CardInput,
  CardSkill,
  DirectoryResult,
  HubDescriptor,
  LimitKey,
  NetworkLimits,
  NetworkMailMessage,
  NetworkThread,
  Peer,
  PinState,
  PublicCard,
  RemoteCard,
} from "../api/network";

// The Network page's logic, apart from rendering, so it can be tested alone.

// ------------------------------------------------------------- fingerprints

const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

// sha256 hashes bytes. It is synchronous so a fingerprint renders with the
// card that carries the key, without waiting for crypto.subtle.
export function sha256(data: Uint8Array): Uint8Array {
  const bitLength = data.length * 8;
  const padded = new Uint8Array(((data.length + 9 + 63) >> 6) << 6);
  padded.set(data);
  padded[data.length] = 0x80;
  const view = new DataView(padded.buffer);
  view.setUint32(padded.length - 8, Math.floor(bitLength / 0x1_0000_0000));
  view.setUint32(padded.length - 4, bitLength >>> 0);
  const h = new Uint32Array([0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]);
  const w = new Uint32Array(64);
  const rotr = (x: number, n: number) => (x >>> n) | (x << (32 - n));
  for (let offset = 0; offset < padded.length; offset += 64) {
    for (let i = 0; i < 16; i += 1) w[i] = view.getUint32(offset + i * 4);
    for (let i = 16; i < 64; i += 1) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let [a, b, c, d, e, f, g, hh] = h;
    for (let i = 0; i < 64; i += 1) {
      const t1 = (hh + (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) + ((e & f) ^ (~e & g)) + SHA256_K[i] + w[i]) >>> 0;
      const t2 = ((rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) >>> 0;
      hh = g; g = f; f = e; e = (d + t1) >>> 0; d = c; c = b; b = a; a = (t1 + t2) >>> 0;
    }
    h[0] += a; h[1] += b; h[2] += c; h[3] += d; h[4] += e; h[5] += f; h[6] += g; h[7] += hh;
  }
  const out = new Uint8Array(32);
  const outView = new DataView(out.buffer);
  h.forEach((value, index) => outView.setUint32(index * 4, value));
  return out;
}

export function base64Bytes(value: string): Uint8Array {
  try {
    const normal = value.trim().replace(/-/g, "+").replace(/_/g, "/");
    const binary = atob(normal + "=".repeat((4 - (normal.length % 4)) % 4));
    return Uint8Array.from(binary, (char) => char.charCodeAt(0));
  } catch {
    return new TextEncoder().encode(value);
  }
}

// keyFingerprint is how the page shows a hub's keys to a person comparing
// them: the first 16 bytes of SHA-256 over the signing key and then the box
// key, in groups of four hex digits.
export function keyFingerprint(signKey: string, boxKey = ""): string {
  if (!signKey) return "";
  const sign = base64Bytes(signKey);
  const box = boxKey ? base64Bytes(boxKey) : new Uint8Array();
  const joined = new Uint8Array(sign.length + box.length);
  joined.set(sign);
  joined.set(box, sign.length);
  const hex = Array.from(sha256(joined).slice(0, 16), (byte) => byte.toString(16).padStart(2, "0")).join("");
  return hex.toUpperCase().match(/.{4}/g)!.join(" ");
}

// hubFingerprint prefers the fingerprint the server computed.
export function hubFingerprint(hub: Pick<HubDescriptor, "sign_key" | "box_key"> & { fingerprint?: string }): string {
  return hub.fingerprint || keyFingerprint(hub.sign_key, hub.box_key);
}

// ------------------------------------------------------------------ pinning

// pinStateFor compares the keys a hub presents with what this hub pinned
// for it.
export function pinStateFor(hub: Pick<HubDescriptor, "hub_id" | "sign_key" | "box_key">, peers: ReadonlyArray<Peer>): PinState {
  const peer = peers.find((item) => item.hub_id === hub.hub_id);
  if (!peer || !peer.pinned_at) return "new";
  if (peer.new_sign_key || peer.new_box_key) return "changed";
  return peer.sign_key === hub.sign_key && peer.box_key === hub.box_key ? "pinned" : "changed";
}

// peerKeyChanged reports a pinned peer that now presents other keys.
export function peerKeyChanged(peer: Peer): boolean {
  return Boolean(peer.pinned_at && (peer.new_sign_key || peer.new_box_key));
}

// ------------------------------------------------------------- card import

export type CardPaste = { link: string } | { document: unknown };

export const CARD_LINK_PREFIX = "amxcard1:";

// parseCardPaste reads what a person pasted: an amxcard1: link or a card
// document's JSON. null when it is neither.
export function parseCardPaste(text: string): CardPaste | null {
  const value = text.trim();
  if (!value) return null;
  if (value.startsWith(CARD_LINK_PREFIX)) return value.length > CARD_LINK_PREFIX.length ? { link: value.replace(/\s+/g, "") } : null;
  if (!value.startsWith("{")) return null;
  try {
    const document = JSON.parse(value) as unknown;
    return document && typeof document === "object" ? { document } : null;
  } catch {
    return null;
  }
}

// ------------------------------------------------------------ card entries

export type CardSource = "mine" | "imported" | "directory";

// CardEntry is one card the Directory tab lists, whichever source it came
// from, with what the card view needs about its hub.
export type CardEntry = {
  key: string;
  source: CardSource;
  card: PublicCard;
  hubID: string;
  hubName: string;
  fingerprint: string;
  pin: PinState | "self";
  local?: Card;
  remote?: RemoteCard;
  directory?: DirectoryResult;
};

export function cardMatches(card: PublicCard, query: string, skill: string): boolean {
  const needle = query.trim().toLocaleLowerCase();
  const skillNeedle = skill.trim().toLocaleLowerCase();
  const skills = card.skills ?? [];
  if (skillNeedle && !skills.some((item) => [item.id, item.name, ...(item.tags ?? [])].some((value) => value?.toLocaleLowerCase().includes(skillNeedle)))) {
    return false;
  }
  if (!needle) return true;
  const haystack = [
    card.name, card.handle, card.description, card.owner_name,
    ...skills.flatMap((item) => [item.name, item.description, ...(item.tags ?? [])]),
  ];
  return needle.split(/\s+/).every((token) => haystack.some((value) => value?.toLocaleLowerCase().includes(token)));
}

export function documentKey(document: CardDocument): string {
  return `${document.card.handle}@${document.hub.hub_id}`;
}

// directoryEntries merges this hub's cards, imported cards and directory
// results. A card found in a directory that is already imported is listed
// once, as imported, so its contact action is at hand.
export function directoryEntries({ own, remote, results, self, peers, query, skill }: {
  own: ReadonlyArray<Card>;
  remote: ReadonlyArray<RemoteCard>;
  results: ReadonlyArray<DirectoryResult>;
  self: { hub_id: string; name?: string; fingerprint: string } | null;
  peers: ReadonlyArray<Peer>;
  query: string;
  skill: string;
}): CardEntry[] {
  const entries: CardEntry[] = [];
  for (const card of own) {
    if (!cardMatches(card, query, skill)) continue;
    entries.push({
      key: `mine:${card.id}`, source: "mine", card, local: card, pin: "self",
      hubID: self?.hub_id ?? "", hubName: self?.name ?? "", fingerprint: self?.fingerprint ?? "",
    });
  }
  const imported = new Set<string>();
  for (const card of remote) {
    imported.add(documentKey(card.document));
    if (!cardMatches(card.document.card, query, skill)) continue;
    entries.push({
      key: `imported:${card.id}`, source: "imported", card: card.document.card, remote: card,
      hubID: card.hub_id, hubName: card.document.hub.name ?? "", fingerprint: hubFingerprint(card.document.hub),
      pin: pinStateFor(card.document.hub, peers),
    });
  }
  for (const result of results) {
    const key = documentKey(result.document);
    if (imported.has(key) || result.document.hub.hub_id === self?.hub_id) continue;
    imported.add(key);
    entries.push({
      key: `directory:${result.directory}:${key}`, source: "directory", card: result.document.card, directory: result,
      hubID: result.document.hub.hub_id, hubName: result.document.hub.name ?? "", fingerprint: hubFingerprint(result.document.hub),
      pin: pinStateFor(result.document.hub, peers),
    });
  }
  return entries;
}

// entryFromImport is the entry of a card just imported.
export function entryFromImport(result: { card: RemoteCard; fingerprint?: string; pin: PinState }): CardEntry {
  const { document } = result.card;
  return {
    key: `imported:${result.card.id}`, source: "imported", card: document.card, remote: result.card,
    hubID: result.card.hub_id, hubName: document.hub.name ?? "",
    fingerprint: result.fingerprint || hubFingerprint(document.hub), pin: result.pin,
  };
}

// contactAllowed says whether a card view may offer "ask for contact": the
// card is imported and its hub's keys are not in doubt.
export function contactAllowed(entry: Pick<CardEntry, "source" | "pin">): boolean {
  return entry.source === "imported" && entry.pin !== "changed";
}

// A contact method is usable by agents, or only by people.
export function methodForAgents(method: CardContact): boolean {
  return method.audience !== "people";
}

// -------------------------------------------------------------- card form

export const HANDLE_PATTERN = /^[a-z0-9-]{2,32}$/;

export type SkillDraft = { id: string; name: string; description: string; tags: string };
export type ContactDraft = { kind: string; value: string; audience: string };

export type CardForm = {
  subject: string;
  kind: string;
  handle: string;
  name: string;
  description: string;
  skills: SkillDraft[];
  accepts: string[];
  inbound_mode: string;
  visibility: string;
  contacts: ContactDraft[];
};

// suggestHandle turns a name into a handle a person can keep or change.
export function suggestHandle(name: string): string {
  const handle = name.normalize("NFKD").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32).replace(/-+$/, "");
  return handle.length >= 2 ? handle : "";
}

export function emptyCardForm(subject = "", kind = "agent", name = "", description = ""): CardForm {
  return {
    subject, kind, name, description,
    handle: suggestHandle(name),
    skills: [],
    accepts: ["ask"],
    inbound_mode: "contacts_only",
    visibility: "private",
    contacts: [],
  };
}

export function cardFormFrom(card: Card): CardForm {
  return {
    subject: card.subject ?? "",
    kind: card.kind,
    handle: card.handle,
    name: card.name,
    description: card.description ?? "",
    skills: (card.skills ?? []).map((skill) => ({
      id: skill.id, name: skill.name, description: skill.description ?? "", tags: (skill.tags ?? []).join(", "),
    })),
    accepts: [...(card.accepts ?? [])],
    inbound_mode: card.inbound_mode || "contacts_only",
    visibility: card.visibility || "private",
    // The agentmux method is the hub's own and always present; the form
    // edits the others.
    contacts: (card.contacts ?? []).filter((method) => method.kind !== "agentmux").map((method) => ({
      kind: method.kind, value: method.value, audience: method.audience,
    })),
  };
}

// cardFormProblem names what keeps the form from saving, as a text key.
export function cardFormProblem(form: CardForm): string {
  if (!form.name.trim()) return "cards.problem.name";
  if (!HANDLE_PATTERN.test(form.handle.trim())) return "cards.problem.handle";
  if (form.skills.some((skill) => !skill.name.trim())) return "cards.problem.skill";
  if (form.contacts.some((method) => !method.value.trim())) return "cards.problem.contact";
  return "";
}

function skillID(name: string, taken: Set<string>): string {
  const base = suggestHandle(name) || "skill";
  let candidate = base;
  for (let index = 2; taken.has(candidate); index += 1) candidate = `${base}-${index}`;
  taken.add(candidate);
  return candidate;
}

export function cardInputFrom(form: CardForm): CardInput {
  const taken = new Set(form.skills.map((skill) => skill.id).filter(Boolean));
  const skills: CardSkill[] = form.skills.map((skill) => ({
    id: skill.id || skillID(skill.name, taken),
    name: skill.name.trim(),
    description: skill.description.trim() || undefined,
    tags: skill.tags.split(/[,，]/).map((tag) => tag.trim()).filter(Boolean),
  }));
  return {
    subject: form.subject || undefined,
    kind: form.kind,
    handle: form.handle.trim(),
    name: form.name.trim(),
    description: form.description.trim() || undefined,
    skills,
    accepts: form.accepts,
    inbound_mode: form.inbound_mode,
    visibility: form.visibility,
    contacts: form.contacts.map((method) => ({ kind: method.kind, value: method.value.trim(), audience: method.audience })),
  };
}

// capabilityLines lists a card's derived capabilities as label/value pairs.
export function capabilityLines(card: Pick<PublicCard, "capabilities">): { key: string; value: string }[] {
  const capabilities = card.capabilities ?? {};
  return [
    { key: "card.capability.runtime", value: capabilities.runtime ?? "" },
    { key: "card.capability.tools", value: (capabilities.tools ?? []).join(", ") },
    { key: "card.capability.machines", value: (capabilities.machines ?? []).join(", ") },
    { key: "card.capability.approval", value: capabilities.approval_mode ?? "" },
  ].filter((line) => line.value);
}

// ---------------------------------------------------------------- limits

export type LimitDrafts = Partial<Record<LimitKey, string>>;

export function limitDrafts(limits: NetworkLimits | null | undefined, keys: ReadonlyArray<LimitKey>): LimitDrafts {
  const drafts: LimitDrafts = {};
  for (const key of keys) {
    const value = limits?.[key];
    drafts[key] = value ? String(value) : "";
  }
  return drafts;
}

// limitsFromDrafts reads the typed limits. An empty field is "use the level
// above". It returns the field that is not a whole number, if any.
export function limitsFromDrafts(drafts: LimitDrafts): { limits: NetworkLimits; invalid: LimitKey | null } {
  const limits: NetworkLimits = {};
  for (const [key, raw] of Object.entries(drafts) as [LimitKey, string | undefined][]) {
    const text = (raw ?? "").trim();
    if (!text) continue;
    if (!/^\d+$/.test(text)) return { limits, invalid: key };
    const value = Number(text);
    if (value > 0) limits[key] = value;
  }
  return { limits, invalid: null };
}

// ------------------------------------------------------------- addresses

export function isHubID(machine: string): boolean {
  return machine.length === 18 && machine.startsWith("hx");
}

// remoteAddress splits agent:<handle>@<hub id>; null for a local address.
export function remoteAddress(address: string): { kind: string; handle: string; hubID: string } | null {
  const colon = address.indexOf(":");
  if (colon < 0) return null;
  const rest = address.slice(colon + 1);
  const at = rest.lastIndexOf("@");
  if (at < 0) return null;
  const hubID = rest.slice(at + 1);
  return isHubID(hubID) ? { kind: address.slice(0, colon), handle: rest.slice(0, at), hubID } : null;
}

// remoteParty names a party on another hub by its card and its hub.
export function remoteParty(address: string, remote: ReadonlyArray<RemoteCard>, peers: ReadonlyArray<Peer>): { card: string; hub: string } | null {
  const parsed = remoteAddress(address);
  if (!parsed) return null;
  const card = remote.find((item) => item.hub_id === parsed.hubID && item.handle === parsed.handle);
  const peer = peers.find((item) => item.hub_id === parsed.hubID);
  return {
    card: card?.document.card.name || parsed.handle,
    hub: card?.document.hub.name || peer?.name || parsed.hubID,
  };
}

// --------------------------------------------------------------- threads

export type ThreadGroup = { thread: string; messages: NetworkMailMessage[] };

// groupByThread keeps the messages in order and starts a group whenever the
// thread changes; messages without a thread stay in their own groups.
export function groupByThread(messages: ReadonlyArray<NetworkMailMessage>): ThreadGroup[] {
  const groups: ThreadGroup[] = [];
  for (const message of messages) {
    const thread = message.thread ?? "";
    const last = groups[groups.length - 1];
    if (last && last.thread === thread) last.messages.push(message);
    else groups.push({ thread, messages: [message] });
  }
  return groups;
}

export function pausedThreads(threads: ReadonlyArray<NetworkThread>): Map<string, NetworkThread> {
  return new Map(threads.filter((thread) => thread.paused).map((thread) => [thread.id, thread]));
}

// errorText is an error's message without the "Error:" a String() adds.
export function errorText(error: unknown): string {
  return (error instanceof Error ? error.message : String(error)).replace(/^\w*Error:\s*/, "");
}
