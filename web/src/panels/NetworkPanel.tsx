import { Network, RefreshCw } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import { api } from "../api";
import { isLocalDesktop } from "../api/desktop";
import { networkAPI, type Card, type NetworkHub, type Peer, type RemoteCard } from "../api/network";
import { SegmentedTabs } from "../components/ui";
import { consoleRole } from "../signIn";
import { useAsync } from "../useAsync";
import { NetworkCards } from "./NetworkCards";
import { NetworkContacts } from "./NetworkContacts";
import { NetworkDirectory } from "./NetworkDirectory";
import { NetworkHubs } from "./NetworkHubs";
import { NetworkMessages } from "./NetworkMessages";
import { NetworkRooms } from "./NetworkRooms";
import { errorText } from "./networkModel";
import { useNetworkText } from "./networkText";
import "./NetworkPanel.css";

// The Network page (docs/architecture/agent-network.md §8): publish agents
// as cards, find and import other hubs' cards, manage contacts and blocks,
// read the conversations of the viewer and their agents, and see this hub
// and its peers. Members see their own cards, the cards visible on the hub,
// and their own contacts, requests and blocks (the server filters);
// administrators see everything and also manage the hub, its peers, its
// directories and its limits.

export type NetworkTab = "directory" | "cards" | "contacts" | "messages" | "rooms" | "hubs";
const TABS: NetworkTab[] = ["directory", "cards", "contacts", "messages", "rooms", "hubs"];

// NetworkShared is what more than one tab needs: who is looking, this hub,
// and the cards and peers that name other hubs.
export type NetworkShared = {
  admin: boolean;
  hub: NetworkHub;
  selfFingerprint: string;
  // Every card of this hub the viewer may see, and those they own.
  cards: Card[];
  myCards: Card[];
  remoteCards: RemoteCard[];
  peers: Peer[];
  reloadCards: () => Promise<unknown>;
  reloadRemoteCards: () => Promise<unknown>;
  reloadPeers: () => Promise<unknown>;
  reloadHub: () => Promise<unknown>;
  openTab: (tab: NetworkTab) => void;
};

export function NetworkPanel() {
  const t = useNetworkText();
  const session = useAsync(() => api.authSession(), []);
  const hub = useAsync(() => networkAPI.hubState(), []);
  const [tab, setTab] = useState<NetworkTab>("directory");
  // Until the session says otherwise, show only what a member may do.
  const nativeDesktopAdmin = typeof window !== "undefined" && isLocalDesktop();
  const admin = session.data || nativeDesktopAdmin ? consoleRole(session.data, nativeDesktopAdmin) === "admin" : false;

  if (!hub.data) {
    return (
      <div className="page-stack">
        {hub.error ? (
          <section className="surface" role="alert">
            <div className="surface-header">
              <div>
                <h2>{t("title")}</h2>
                <p>{t("loadFailed", { error: errorText(hub.error) })}</p>
              </div>
              <button className="ghost-action" type="button" onClick={() => void hub.reload()}><RefreshCw size={15} /> {t("retry")}</button>
            </div>
          </section>
        ) : <div className="empty-state">{t("loading")}</div>}
      </div>
    );
  }
  if (hub.data.state === "missing") return <NotSetUp onRetry={() => void hub.reload()} />;
  return <NetworkPage hub={hub.data.hub} admin={admin} tab={tab} setTab={setTab} reloadHub={hub.reload} />;
}

function NotSetUp({ onRetry }: { onRetry: () => void }) {
  const t = useNetworkText();
  return (
    <div className="page-stack">
      <section className="surface network-missing" aria-labelledby="network-missing-title">
        <div className="surface-header">
          <div className="agent-list-main">
            <span className="provider-icon"><Network size={15} /></span>
            <span>
              <h2 id="network-missing-title">{t("missing.title")}</h2>
            </span>
          </div>
          <button className="ghost-action" type="button" onClick={onRetry}><RefreshCw size={15} /> {t("retry")}</button>
        </div>
        <div className="surface-body">
          <p>{t("missing.body")}</p>
          <pre className="network-config"><code>{t("missing.config")}</code></pre>
          <p className="muted">{t("missing.after")}</p>
        </div>
      </section>
    </div>
  );
}

function NetworkPage({ hub, admin, tab, setTab, reloadHub }: {
  hub: NetworkHub;
  admin: boolean;
  tab: NetworkTab;
  setTab: (tab: NetworkTab) => void;
  reloadHub: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const cards = useAsync(() => networkAPI.cards(), []);
  const remoteCards = useAsync(() => networkAPI.remoteCards(), []);
  const peers = useAsync(() => networkAPI.peers(), []);

  const shared: NetworkShared = useMemo(() => ({
    admin,
    hub,
    selfFingerprint: hub.fingerprint,
    cards: cards.data ?? [],
    myCards: (cards.data ?? []).filter((card) => card.mine),
    remoteCards: remoteCards.data ?? [],
    peers: peers.data ?? [],
    reloadCards: cards.reload,
    reloadRemoteCards: remoteCards.reload,
    reloadPeers: peers.reload,
    reloadHub,
    openTab: setTab,
  }), [admin, hub, cards.data, remoteCards.data, peers.data, cards.reload, remoteCards.reload, peers.reload, reloadHub, setTab]);

  const refresh = useCallback(() => {
    void reloadHub();
    void cards.reload();
    void remoteCards.reload();
    void peers.reload();
  }, [reloadHub, cards.reload, remoteCards.reload, peers.reload]);

  const sharedError = cards.error || remoteCards.error || peers.error;
  return (
    <div className="page-stack network-page">
      <section className="surface">
        <div className="surface-header">
          <div>
            <h2>{t("title")}</h2>
            <p>{t("subtitle")}</p>
          </div>
          <div className="control-row">
            <SegmentedTabs value={tab} onChange={setTab} options={TABS.map((id) => ({ id, label: t(`tab.${id}`) }))} />
            <button className="ghost-action" type="button" onClick={refresh}><RefreshCw size={15} /> {t("refresh")}</button>
          </div>
        </div>
        {!hub.listening && (
          <div className="surface-body">
            <div className="session-notice warning network-listener-notice" role="status">
              <span>
                {hub.listen_error
                  ? t("listenerFailed", { address: hub.stored_listen, error: hub.listen_error })
                  : t(admin ? "listenerOff" : "listenerOffMember")}
              </span>
              {admin && tab !== "hubs" && (
                <button className="ghost-action" type="button" onClick={() => setTab("hubs")}>{t("listenerTurnOn")}</button>
              )}
            </div>
          </div>
        )}
        {sharedError && <div className="surface-body"><div className="session-notice error" role="alert">{t("loadFailed", { error: errorText(sharedError) })}</div></div>}
      </section>
      {tab === "directory" && <NetworkDirectory shared={shared} />}
      {tab === "cards" && <NetworkCards shared={shared} />}
      {tab === "contacts" && <NetworkContacts shared={shared} />}
      {tab === "messages" && <NetworkMessages shared={shared} />}
      {tab === "rooms" && <NetworkRooms shared={shared} />}
      {tab === "hubs" && <NetworkHubs shared={shared} />}
    </div>
  );
}
