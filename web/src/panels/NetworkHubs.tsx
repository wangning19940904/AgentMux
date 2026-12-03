import { LogOut, Pencil, Plus, RadioTower, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import {
  DEFAULT_NETWORK_LIMITS,
  HUB_LIMIT_KEYS,
  networkAPI,
  type NetworkDirectory,
  type NetworkLimits,
  type Peer,
} from "../api/network";
import { confirmAction } from "../components/ConfirmDialog";
import { StatusBadge } from "../components/ui";
import { useAsync } from "../useAsync";
import type { NetworkShared } from "./NetworkPanel";
import { errorText, keyFingerprint, keyPairFingerprint, limitDrafts, limitsFromDrafts, peerKeyChanged, type LimitDrafts } from "./networkModel";
import { useNetworkDates, useNetworkText } from "./networkText";

// Hubs: this hub's identity and listener, the peer hubs it knows and their
// pin state, the directories it joined and, for administrators, its limits.
// Members see the hub, its peers and directories; changing any of them is
// an administrator's.

const fieldStyle = { display: "grid", gap: 4 } as const;

function useRunner() {
  const [busy, setBusy] = useState("");
  const [problem, setProblem] = useState("");
  const [notice, setNotice] = useState("");
  async function run(key: string, action: () => Promise<unknown>, done = ""): Promise<boolean> {
    setBusy(key);
    setProblem("");
    setNotice("");
    try {
      await action();
      if (done) setNotice(done);
      return true;
    } catch (error) {
      setProblem(errorText(error));
      return false;
    } finally {
      setBusy("");
    }
  }
  return { busy, problem, notice, run };
}

export function NetworkHubs({ shared }: { shared: NetworkShared }) {
  return (
    <>
      <ThisHub shared={shared} />
      <Peers shared={shared} />
      <Directories shared={shared} />
      {shared.admin && <Policy />}
    </>
  );
}

function ThisHub({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const { hub } = shared;
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(hub.name ?? "");
  // PUT /hub sets the stored addresses; the ones shown above are those in
  // force, which the config's win over.
  const [endpoints, setEndpoints] = useState(hub.stored_endpoints.join("\n"));
  const { busy, problem, notice, run } = useRunner();

  async function save(event: FormEvent) {
    event.preventDefault();
    const saved = await run("hub", async () => {
      await networkAPI.updateHub({ name: name.trim(), endpoints: endpoints.split(/\s+/).map((item) => item.trim()).filter(Boolean) });
      await shared.reloadHub();
    }, t("hubs.saved"));
    if (saved) setEditing(false);
  }

  return (
    <section className="surface" aria-label={t("hubs.self")}>
      <div className="surface-header">
        <div>
          <h2>{t("hubs.self")}</h2>
          <p>{t("hubs.selfHint")}</p>
        </div>
        {shared.admin && !editing && (
          <button className="ghost-action" type="button" onClick={() => setEditing(true)}><Pencil size={14} /> {t("hubs.edit")}</button>
        )}
      </div>
      {notice && <div className="surface-body"><div className="session-notice" role="status">{notice}</div></div>}
      {problem && <div className="surface-body"><div className="session-notice error" role="alert">{problem}</div></div>}
      <div className="surface-body">
        <dl className="network-facts">
          <div className="network-fact"><dt>{t("hubs.id")}</dt><dd className="network-mono">{hub.hub_id}</dd></div>
          <div className="network-fact"><dt>{t("hubs.name")}</dt><dd>{hub.name || "—"}</dd></div>
          <div className="network-fact"><dt>{t("hubs.endpoints")}</dt><dd className="network-mono">{hub.endpoints.join(", ") || "—"}</dd></div>
          <div className="network-fact"><dt>{t("hubs.fingerprint")}</dt><dd><code className="network-mono">{shared.selfFingerprint}</code></dd></div>
          <div className="network-fact">
            <dt>{t("hubs.listener")}</dt>
            <dd>
              <StatusBadge tone={hub.listening ? "success" : "warning"}
                label={hub.listening ? t("hubs.listenerOn", { address: hub.listen_address || "" }) : t("hubs.listenerOff")} />
            </dd>
          </div>
        </dl>
      </div>
      <ListenerControl shared={shared} />
      {editing && (
        <form className="surface-body network-form" onSubmit={(event) => void save(event)} aria-label={t("hubs.edit")}>
          <label style={fieldStyle}>
            <span>{t("hubs.name")}</span>
            <input value={name} onChange={(event) => setName(event.target.value)} />
          </label>
          <label style={fieldStyle}>
            <span>{t("hubs.endpoints")}</span>
            <textarea rows={3} className="network-mono" spellCheck={false} value={endpoints} onChange={(event) => setEndpoints(event.target.value)} />
            <small className="muted">{t("hubs.endpointsHint")}</small>
          </label>
          <div className="control-row">
            <button className="primary-action" type="submit" disabled={Boolean(busy)}>{t("save")}</button>
            <button className="ghost-action" type="button" onClick={() => setEditing(false)}>{t("cancel")}</button>
          </div>
        </form>
      )}
    </section>
  );
}

// ListenerControl turns the network listener on or off. config.toml's
// [network] listen wins, so while it is set there is nothing to change here.
function ListenerControl({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const { hub } = shared;
  const [address, setAddress] = useState(hub.stored_listen || ":8768");
  const { busy, problem, notice, run } = useRunner();

  if (hub.configured_listen) {
    return <div className="surface-body"><p className="muted">{t("hubs.listenConfigured")}</p></div>;
  }
  if (!shared.admin) return null;

  async function turnOn(event: FormEvent) {
    event.preventDefault();
    const listen = address.trim();
    await run("listen", async () => {
      const updated = await networkAPI.updateHub({ listen });
      await shared.reloadHub();
      return updated;
    }, t("hubs.listenTurnedOn", { address: listen }));
  }

  async function turnOff() {
    await run("listen", async () => {
      await networkAPI.updateHub({ listen: "" });
      await shared.reloadHub();
    }, t("hubs.listenTurnedOff"));
  }

  const unchanged = hub.listening && address.trim() === hub.stored_listen;
  return (
    <form className="surface-body network-form" onSubmit={(event) => void turnOn(event)} aria-label={t("hubs.listener")}>
      {notice && <div className="session-notice" role="status">{notice}</div>}
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <label style={fieldStyle}>
        <span>{t("hubs.listenAddress")}</span>
        <input className="network-mono" spellCheck={false} value={address} placeholder=":8768" onChange={(event) => setAddress(event.target.value)} />
        <small className="muted">{t("hubs.listenHint")}</small>
      </label>
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={Boolean(busy) || !address.trim() || unchanged}>
          {hub.listening ? t("hubs.listenChange") : t("hubs.listenOn")}
        </button>
        {hub.listening && (
          <button className="ghost-action" type="button" disabled={Boolean(busy)} onClick={() => void turnOff()}>{t("hubs.listenOff")}</button>
        )}
      </div>
    </form>
  );
}

function peerName(peer: Peer) {
  return peer.name || peer.hub_id;
}

function Peers({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const { busy, problem, notice, run } = useRunner();

  async function repin(peer: Peer) {
    // The hub's fingerprint covers its signing key alone, and is the same
    // for both pairs when only the box key changed: show the pairs apart.
    const oldPrint = keyPairFingerprint(peer.sign_key, peer.box_key);
    const newPrint = keyPairFingerprint(peer.new_sign_key || peer.sign_key, peer.new_box_key || peer.box_key);
    if (!(await confirmAction(t("hubs.repinConfirm", { name: peerName(peer), old: oldPrint, new: newPrint }), { danger: true, confirmLabel: t("hubs.repin") }))) return;
    await run(`repin:${peer.hub_id}`, async () => {
      await networkAPI.repinPeer(peer.hub_id);
      await shared.reloadPeers();
    }, t("hubs.repinned", { name: peerName(peer) }));
  }

  return (
    <section className="surface" aria-label={t("hubs.peers")}>
      <div className="surface-header">
        <div>
          <h2>{t("hubs.peers")}</h2>
          <p>{t("hubs.peersHint")}</p>
        </div>
      </div>
      {notice && <div className="surface-body"><div className="session-notice" role="status">{notice}</div></div>}
      {problem && <div className="surface-body"><div className="session-notice error" role="alert">{problem}</div></div>}
      {shared.peers.length === 0 ? <div className="empty-state">{t("hubs.peersEmpty")}</div> : (
        <div className="surface-body">
          {shared.peers.map((peer) => {
            const changed = peerKeyChanged(peer);
            return (
              <article className="agent-registry-row network-peer" key={peer.hub_id} aria-label={peerName(peer)}>
                <div className="agent-list-main">
                  <span>
                    <strong>{peerName(peer)}</strong>
                    <small>
                      <span className="network-mono">{peer.hub_id}</span>
                      {(peer.endpoints ?? []).length > 0 ? ` · ${(peer.endpoints ?? []).join(", ")}` : ""}
                    </small>
                    <small className="network-mono">{t("hubs.fingerprint")}: {keyFingerprint(peer.sign_key)}</small>
                    <small>
                      {[peer.pinned_at ? t("hubs.pinnedSince", { date: date(peer.pinned_at) }) : t("hubs.notPinned"),
                        peer.last_seen_at ? t("hubs.lastSeen", { date: date(peer.last_seen_at) }) : ""].filter(Boolean).join(" · ")}
                    </small>
                    {peer.last_error && <small className="network-failed">{peer.last_error}</small>}
                  </span>
                </div>
                <div className="agent-list-meta">
                  <StatusBadge tone={peer.status === "accepted" ? "success" : peer.status === "blocked" ? "danger" : "warning"}
                    label={t(`hubs.status.${peer.status}`)} />
                  {changed && <StatusBadge tone="danger" label={t("pin.changed")} />}
                </div>
                {shared.admin && (
                  <div className="table-actions">
                    {changed && (
                      <button className="ghost-action" type="button" disabled={Boolean(busy)} onClick={() => void repin(peer)}>
                        <ShieldAlert size={14} /> {t("hubs.repin")}
                      </button>
                    )}
                    <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                      if (!(await confirmAction(t("hubs.removePeerConfirm", { name: peerName(peer) }), { danger: true }))) return;
                      await run(`remove:${peer.hub_id}`, async () => { await networkAPI.removePeer(peer.hub_id); await shared.reloadPeers(); });
                    })()}>
                      <Trash2 size={14} /> {t("remove")}
                    </button>
                  </div>
                )}
                {changed && <div className="session-notice error network-pin-warning" role="alert">{t("hubs.keyChanged")}</div>}
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}

function directoryName(directory: NetworkDirectory) {
  return directory.name || directory.url;
}

function Directories({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const directories = useAsync(() => networkAPI.directories(), []);
  const { busy, problem, run } = useRunner();
  const [joining, setJoining] = useState(false);
  const [url, setURL] = useState("");
  const [invite, setInvite] = useState("");

  async function join(event: FormEvent) {
    event.preventDefault();
    const joined = await run("join", async () => {
      await networkAPI.joinDirectory({ url: url.trim(), invite: invite.trim() });
      await directories.reload();
    });
    if (joined) {
      setJoining(false);
      setURL("");
      setInvite("");
    }
  }

  const items = directories.data ?? [];
  return (
    <section className="surface" aria-label={t("hubs.directories")}>
      <div className="surface-header">
        <div>
          <h2>{t("hubs.directories")}</h2>
          <p>{t("hubs.directoriesHint")}</p>
        </div>
        {shared.admin && !joining && (
          <button className="primary-action" type="button" onClick={() => setJoining(true)}><Plus size={15} /> {t("hubs.join")}</button>
        )}
      </div>
      {(problem || directories.error) && <div className="surface-body"><div className="session-notice error" role="alert">{problem || errorText(directories.error)}</div></div>}
      {joining && (
        <form className="surface-body network-search" onSubmit={(event) => void join(event)} aria-label={t("hubs.join")}>
          <label style={fieldStyle}>
            <span>{t("hubs.joinURL")}</span>
            <input type="url" className="network-mono" spellCheck={false} value={url} placeholder="https://directory.example.com:8768" onChange={(event) => setURL(event.target.value)} />
          </label>
          <label style={fieldStyle}>
            <span>{t("hubs.joinInvite")}</span>
            <input className="network-mono" spellCheck={false} value={invite} onChange={(event) => setInvite(event.target.value)} />
          </label>
          <button className="primary-action" type="submit" disabled={Boolean(busy) || !url.trim()}>{t("hubs.joinSubmit")}</button>
          <button className="ghost-action" type="button" onClick={() => setJoining(false)}>{t("cancel")}</button>
        </form>
      )}
      {!directories.data && !directories.error ? <div className="empty-state">{t("loading")}</div> : items.length === 0 ? (
        <div className="empty-state">{t("hubs.directoriesEmpty")}</div>
      ) : (
        <div className="surface-body">
          {items.map((directory) => (
            <article className="agent-registry-row" key={directory.id}>
              <div className="agent-list-main">
                <span>
                  <strong>{directoryName(directory)}</strong>
                  <small>
                    <span className="network-mono">{directory.url}</span>
                    {directory.last_sync_at ? ` · ${t("hubs.synced", { date: date(directory.last_sync_at) })}` : ""}
                  </small>
                  {directory.last_error && <small className="network-failed">{directory.last_error}</small>}
                  {directory.relay && (
                    <small>
                      {directory.relay.connected && directory.relay.since
                        ? t("hubs.relayConnected", { date: date(directory.relay.since) })
                        : t("hubs.relayWaiting")}
                    </small>
                  )}
                  {directory.relay?.last_error && !directory.relay.connected && <small className="network-failed">{directory.relay.last_error}</small>}
                </span>
              </div>
              {shared.admin && (
                <div className="table-actions">
                  <button className="ghost-action" type="button" disabled={Boolean(busy)} title={t("hubs.relayHint")}
                    onClick={() => void run(`relay:${directory.id}`, async () => { await networkAPI.setDirectoryRelay(directory.id, !directory.relay); await directories.reload(); })}>
                    <RadioTower size={14} /> {directory.relay ? t("hubs.relayOff") : t("hubs.relayOn")}
                  </button>
                  <button className="ghost-action" type="button" disabled={Boolean(busy)}
                    onClick={() => void run(`sync:${directory.id}`, async () => { await networkAPI.syncDirectory(directory.id); await directories.reload(); })}>
                    <RefreshCw size={14} /> {t("hubs.sync")}
                  </button>
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                    if (!(await confirmAction(t("hubs.leaveConfirm", { name: directoryName(directory) }), { danger: true }))) return;
                    await run(`leave:${directory.id}`, async () => { await networkAPI.leaveDirectory(directory.id); await directories.reload(); });
                  })()}>
                    <LogOut size={14} /> {t("hubs.leave")}
                  </button>
                </div>
              )}
            </article>
          ))}
        </div>
      )}
    </section>
  );
}

// Policy is the hub's own limits, which every owner, card and contact on
// this hub can only tighten. Administrators only.
function Policy() {
  const t = useNetworkText();
  const policy = useAsync(() => networkAPI.policy(), []);
  if (policy.error) {
    return (
      <section className="surface" aria-label={t("hubs.policy")}>
        <div className="surface-header"><h2>{t("hubs.policy")}</h2></div>
        <div className="surface-body"><div className="session-notice error" role="alert">{t("loadFailed", { error: errorText(policy.error) })}</div></div>
      </section>
    );
  }
  if (!policy.data) return null;
  // `hub` is what the administrators set; an empty field uses the default.
  return (
    <PolicyForm key={JSON.stringify(policy.data.hub ?? {})} initial={limitDrafts(policy.data.hub, HUB_LIMIT_KEYS)}
      defaults={{ ...DEFAULT_NETWORK_LIMITS, ...(policy.data.defaults ?? {}) }} onSaved={() => policy.reload()} />
  );
}

function PolicyForm({ initial, defaults, onSaved }: { initial: LimitDrafts; defaults: Required<NetworkLimits>; onSaved: () => Promise<unknown> }) {
  const t = useNetworkText();
  const [drafts, setDrafts] = useState<LimitDrafts>(initial);
  const { busy, problem, notice, run } = useRunner();
  const [invalid, setInvalid] = useState(false);

  async function save(event: FormEvent) {
    event.preventDefault();
    const { limits, invalid: bad } = limitsFromDrafts(drafts);
    setInvalid(Boolean(bad));
    if (bad) return;
    await run("policy", async () => { await networkAPI.setPolicy({ limits }); await onSaved(); }, t("hubs.policySaved"));
  }

  return (
    <section className="surface" aria-label={t("hubs.policy")}>
      <div className="surface-header">
        <div>
          <h2>{t("hubs.policy")}</h2>
          <p>{t("hubs.policyHint")}</p>
        </div>
      </div>
      <form className="surface-body network-form" onSubmit={(event) => void save(event)}>
        <div className="network-limit-grid">
          {HUB_LIMIT_KEYS.map((key) => (
            <label key={key} style={fieldStyle}>
              <span>{t(`limit.${key}`)}</span>
              <input inputMode="numeric" value={drafts[key] ?? ""}
                placeholder={t("hubs.default", { value: defaults[key] || t("contacts.off") })}
                onChange={(event) => { setDrafts({ ...drafts, [key]: event.target.value }); setInvalid(false); }} />
              <small className="muted">{t(`limit.${key}.hint`)}</small>
            </label>
          ))}
        </div>
        {invalid && <div className="session-notice error" role="alert">{t("contacts.invalidNumber")}</div>}
        {problem && <div className="session-notice error" role="alert">{problem}</div>}
        {notice && <div className="session-notice" role="status">{notice}</div>}
        <div className="control-row">
          <button className="primary-action" type="submit" disabled={Boolean(busy)}>{t("save")}</button>
        </div>
      </form>
    </section>
  );
}
