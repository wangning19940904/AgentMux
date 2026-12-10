import { ArrowDown, ArrowLeft, ArrowLeftRight, ArrowRight, CheckCircle2, ChevronRight, Globe, Info, Laptop, RadioTower, RefreshCw, Server, ShieldAlert, ShieldCheck, TriangleAlert, WifiOff } from "lucide-react";
import type { ReactNode } from "react";
import { useI18n } from "../i18n";
import { hubVerdict } from "./hubTopologyModel";
import type { HubState, HubTopology as Topology, HubTopologyHub, HubTopologyNode, HubVerdictTone } from "./hubTopologyModel";

// HubTopology shows whether the Hub would survive losing its primary, then
// draws each Hub on the host it runs on: the machines that connect, the relay
// or the front door they connect through, and the primary and the standbys
// that copy it. How the data moves is folded away below. The rules it states
// follow docs/architecture/hub-and-super-agents.md §4.2.
// HubActions are the role controls the diagram offers, where this Console
// may use them: making a Hub or a machine the primary (id is a machine's
// device id, or "server").
export interface HubActions {
  makePrimary?: (id: string) => void;
  // A machine may be made the primary from here: the server can front one.
  canSetUp?: (node: HubTopologyNode) => boolean;
  busy?: string;
}

export function HubTopology({ topology, hubElsewhere, actions }: { topology: Topology; hubElsewhere: boolean; actions?: HubActions }) {
  const { t } = useI18n();
  const { mode, standbys, nodes, front } = topology;
  const primary = hubElsewhere ? { ...topology.primary, here: false } : topology.primary;
  const replicated = mode === "relay" || mode === "pair" || mode === "front";
  const verdict = hubVerdict(topology);
  const switchTo = (hub: HubTopologyHub) => actions?.makePrimary && (
    <button className="ghost-action" type="button" disabled={Boolean(actions.busy) || Boolean(front?.switching)}
      onClick={() => actions.makePrimary?.(hub.id)}>
      {actions.busy === hub.id ? t("hubTopology.switching") : t("hubTopology.makePrimary")}
    </button>
  );

  // The front door server holds the entry and one of the two Hubs, so it is
  // drawn once, on the left, whichever Hub it holds.
  const server = mode === "front" ? [primary, ...standbys].find((hub) => hub.id === "server") : undefined;
  const left = server ?? primary;
  const right = mode === "front" ? [primary, ...standbys].filter((hub) => hub !== left) : standbys;
  const leftIsPrimary = left === primary;
  const online = nodes.filter((node) => node.online).length;

  return (
    <section className={`hub-topology mode-${mode}`} aria-label={t("hubTopology.label")}>
      <header className="hub-topology-summary">
        <strong>{t(`hubTopology.mode.${mode}`)}</strong>
        {typeof topology.epoch === "number" && topology.epoch > 0 && (
          <span className="pill" title={t("hubTopology.epochHint")}>{t("hubTopology.epoch", { epoch: topology.epoch })}</span>
        )}
        {typeof topology.headSeq === "number" && topology.headSeq > 0 && (
          <span className="pill" title={t("hubTopology.headHint")}>{t("hubTopology.head", { seq: topology.headSeq })}</span>
        )}
      </header>

      <div className={`hub-topology-verdict ${verdict.tone}`} role="status">
        <VerdictIcon tone={verdict.tone} />
        <span>{t(`hubTopology.verdict.${verdict.key}`, verdict.params)}</span>
      </div>

      <div className="hub-topology-readings">
        <Reading label={t("hubTopology.primary")} value={primary.name} detail={stateLabel(t, primary, true)} tone={STATE_TONE[primary.state]} />
        {standbys.length === 0
          ? <Reading label={t("hubTopology.standby")} value={t("hubTopology.none")} tone="warning" />
          : <Reading label={t("hubTopology.standby")}
            value={standbys.length === 1 ? standbys[0].name : t("hubTopology.standbyCount", { count: standbys.length })}
            detail={standbyDetail(t, standbys[0])} tone={STATE_TONE[standbys[0].state]} />}
        <Reading label={t("hubTopology.machines")} value={String(nodes.length)}
          detail={nodes.length ? t("hubTopology.machinesOnline", { count: online }) : undefined} />
        {front && (
          <Reading label={t("hubTopology.autoReturn")}
            value={t(front.returnPaused ? "hubTopology.autoReturnPaused" : "hubTopology.autoReturnOn")}
            tone={front.returnPaused ? "warning" : ""} />
        )}
      </div>

      {front && !front.switching && (front.switchError || front.returnPaused) && (
        <p className="remote-backup-line warning" role="status">
          {front.returnPaused
            ? t("hubTopology.frontReturnPaused", { count: front.failovers })
            : t("hubTopology.frontSwitchFailed", { error: front.switchError ?? "" })}
        </p>
      )}

      <div className="hub-topology-map">
        <div className="hub-topology-clients">
          <span className="hub-topology-title">{t("hubTopology.nodes", { count: nodes.length })}</span>
          {nodes.length === 0
            ? <span className="hub-topology-empty">{t("hubTopology.noNodes")}</span>
            : (
              <div className="hub-topology-chips">
                {nodes.map((node) => (
                  <NodeChip key={node.id} node={node}
                    action={actions?.makePrimary && actions.canSetUp?.(node) ? (
                      <button className="ghost-action" type="button" disabled={Boolean(actions.busy)}
                        onClick={() => actions.makePrimary?.(node.id)}>
                        {actions.busy === node.id ? t("hubTopology.settingUp") : t("hubTopology.makePrimary")}
                      </button>
                    ) : undefined} />
                ))}
              </div>
            )}
        </div>

        <div className="hub-topology-drop">
          <ArrowDown size={14} aria-hidden="true" />
          <span>{t(mode === "front" ? "hubTopology.connect.front" : mode === "relay" ? "hubTopology.connect.relay" : "hubTopology.connect.direct")}</span>
        </div>

        {mode === "relay" && (
          <>
            <div className="hub-topology-relay">
              <RadioTower size={16} aria-hidden="true" />
              <div>
                <strong>{t("hubTopology.relay")}</strong>
                <span>{t("hubTopology.relayHint")}</span>
              </div>
            </div>
            <div className="hub-topology-drop">
              <ArrowDown size={14} aria-hidden="true" />
              <span>{t("hubTopology.connect.lease")}</span>
            </div>
          </>
        )}

        <div className="hub-topology-hosts">
          <HostCard hub={left} isPrimary={leftIsPrimary} entry={server ? front?.publicURL || t("hubTopology.frontDoorHint") : undefined}
            action={!leftIsPrimary && mode === "front" ? switchTo(left) : undefined} />

          <div className="hub-topology-link">
            {server && primary !== server && <LinkArrow forward label={t("hubTopology.link.forward")} />}
            {right.length > 0 && <LinkArrow forward={leftIsPrimary} label={t("hubTopology.link.changes")} />}
          </div>

          <div className="hub-topology-stack">
            {right.length === 0
              ? <div className="hub-topology-host placeholder">{t("hubTopology.noStandby")}</div>
              : right.map((hub) => (
                <HostCard key={hub.id} hub={hub} isPrimary={hub === primary}
                  action={hub !== primary && mode === "front" ? switchTo(hub) : undefined} />
              ))}
          </div>
        </div>
      </div>

      <details className="hub-topology-details">
        <summary><ChevronRight size={14} aria-hidden="true" />{t("hubTopology.howItWorks")}</summary>
        <div className="hub-topology-flows">
          <FlowGroup title={t("hubTopology.flowsNodes")} items={[
            t("hubTopology.flow.reports"),
            t("hubTopology.flow.requests"),
            t(mode === "relay" ? "hubTopology.flow.nodesViaRelay" : mode === "front" ? "hubTopology.flow.nodesViaFront" : "hubTopology.flow.nodesDialOut"),
          ]} />
          {mode === "front" && (
            <FlowGroup title={t("hubTopology.frontDoor")} items={[t("hubTopology.flow.frontForward"), t("hubTopology.flow.frontFailover")]} />
          )}
          {mode === "relay" && (
            <FlowGroup title={t("hubTopology.relay")} items={[t("hubTopology.flow.lease"), t("hubTopology.flow.leaseFailover")]} />
          )}
          <FlowGroup title={t("hubTopology.flowsHubs")} items={replicated || standbys.length ? [
            t("hubTopology.flow.changes"),
            t("hubTopology.flow.snapshot"),
            ...(mode === "relay" ? [t("hubTopology.flow.identity")] : []),
            ...(mode === "front" ? [t("hubTopology.flow.frontFence")] : []),
            t(mode === "pair" ? "hubTopology.flow.accountsHandOver" : "hubTopology.flow.accounts"),
            t("hubTopology.flow.pulled"),
          ] : [t("hubTopology.flow.none")]} />
        </div>
        <div className="hub-topology-notes">
          <Note title={t("hubTopology.failoverTitle")}>{t(`hubTopology.failover.${mode}`)}</Note>
          <Note title={t("hubTopology.setRolesTitle")}>
            {t(rolesNote(mode, Boolean(actions?.canSetUp), hubElsewhere))}
          </Note>
          {(replicated || standbys.length > 0) && <Note title={t("hubTopology.notCopiedTitle")}>{t("hubTopology.notCopied")}</Note>}
        </div>
      </details>
    </section>
  );
}

type Translate = ReturnType<typeof useI18n>["t"];

// rolesNote says how the primary and standby are chosen in mode.
function rolesNote(mode: Topology["mode"], canFront: boolean, hubElsewhere: boolean): string {
  if (mode === "relay") return "hubTopology.setRoles.relay";
  if (mode === "front") return "hubTopology.setRoles.front";
  if (canFront) return "hubTopology.setRoles.canFront";
  if (mode === "node") return "hubTopology.setRoles.node";
  return hubElsewhere ? "hubTopology.setRoles.elsewhere" : "hubTopology.setRoles.pair";
}

function stateLabel(t: Translate, hub: HubTopologyHub, primary: boolean): string {
  return t(`hubTopology.state.${hub.state}${primary && hub.state === "ok" ? "Primary" : ""}`);
}

// standbyDetail is how far a standby's copy is from the primary, where known.
function standbyDetail(t: Translate, hub: HubTopologyHub): string {
  if (hub.state === "ok" && typeof hub.lag === "number") {
    return hub.lag === 0 ? t("hubTopology.caughtUp") : t("hubTopology.behind", { count: hub.lag });
  }
  return stateLabel(t, hub, false);
}

function VerdictIcon({ tone }: { tone: HubVerdictTone }) {
  if (tone === "success") return <ShieldCheck size={18} aria-hidden="true" />;
  if (tone === "danger") return <ShieldAlert size={18} aria-hidden="true" />;
  if (tone === "warning") return <TriangleAlert size={18} aria-hidden="true" />;
  return <Info size={18} aria-hidden="true" />;
}

function Reading({ label, value, detail, tone = "" }: { label: string; value: string; detail?: string; tone?: string }) {
  return (
    <div className={`hub-topology-reading${tone ? ` ${tone}` : ""}`}>
      <span>{label}</span>
      <strong title={value}>{value}</strong>
      {detail && <small>{detail}</small>}
    </div>
  );
}

function FlowGroup({ title, items }: { title: string; items: string[] }) {
  return (
    <div className="hub-topology-flow-group">
      <strong>{title}</strong>
      <ul>{items.map((item) => <li key={item}>{item}</li>)}</ul>
    </div>
  );
}

function Note({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="hub-topology-note">
      <strong>{title}</strong>
      <p>{children}</p>
    </div>
  );
}

// LinkArrow is one labelled arrow between the two hosts: forward runs from
// the left host to the right one, and turns to point down when they stack.
function LinkArrow({ forward, label }: { forward: boolean; label: string }) {
  return (
    <span className={`hub-topology-arrow ${forward ? "forward" : "back"}`}>
      {forward ? <ArrowRight size={16} aria-hidden="true" /> : <ArrowLeft size={16} aria-hidden="true" />}
      <span>{label}</span>
    </span>
  );
}

const STATE_TONE: Record<HubState, string> = {
  ok: "success",
  syncing: "warning",
  fenced: "danger",
  isolated: "warning",
  offline: "warning",
  unknown: "",
};

function StateIcon({ state }: { state: HubState }) {
  if (state === "ok") return <CheckCircle2 size={13} />;
  if (state === "syncing") return <RefreshCw size={13} />;
  if (state === "offline" || state === "isolated") return <WifiOff size={13} />;
  if (state === "fenced") return <ShieldAlert size={13} />;
  return <ArrowLeftRight size={13} />;
}

// HostCard is one host and the roles it plays: the Hub it runs, primary or
// standby, and for the front door server also the address everyone uses.
function HostCard({ hub, isPrimary, entry, action }: { hub: HubTopologyHub; isPrimary: boolean; entry?: string; action?: ReactNode }) {
  const { t } = useI18n();
  const facts: string[] = [];
  if (!isPrimary && typeof hub.lag === "number") {
    facts.push(hub.lag === 0 ? t("hubTopology.caughtUp") : t("hubTopology.behind", { count: hub.lag }));
  } else if (!isPrimary && typeof hub.appliedSeq === "number") {
    facts.push(t("hubTopology.applied", { seq: hub.appliedSeq }));
  }
  if (hub.lastSync) facts.push(t("hubTopology.lastSync", { time: new Date(hub.lastSync).toLocaleString() }));
  const Icon = entry ? Globe : hub.here ? Laptop : Server;
  return (
    <div className={`hub-topology-host ${isPrimary ? "has-primary" : "has-standby"}`} title={hub.error}>
      <div className="hub-topology-host-head">
        <Icon size={16} aria-hidden="true" />
        <strong>
          {hub.name}
          {hub.here && <em>{t("hubTopology.here")}</em>}
        </strong>
      </div>
      {entry && (
        <div className="hub-topology-role entry">
          <span className="hub-topology-role-name">{t("hubTopology.frontDoor")}</span>
          <span className="hub-topology-facts">{entry}</span>
        </div>
      )}
      <div className={`hub-topology-role ${isPrimary ? "primary" : "standby"}`}>
        <span className="hub-topology-role-name">{t(isPrimary ? "hubTopology.primary" : "hubTopology.standby")}</span>
        <span className={`status-badge ${STATE_TONE[hub.state]}`}>
          <StateIcon state={hub.state} />
          {t(`hubTopology.state.${hub.state}${isPrimary && hub.state === "ok" ? "Primary" : ""}`)}
        </span>
        {facts.length > 0 && <span className="hub-topology-facts">{facts.join(" · ")}</span>}
        {hub.error && <span className="hub-topology-error">{hub.error}</span>}
        {action}
      </div>
    </div>
  );
}

function NodeChip({ node, action }: { node: HubTopologyNode; action?: ReactNode }) {
  const { t } = useI18n();
  const tone = node.online === false ? " offline" : node.online ? " online" : "";
  return (
    <div className={`hub-topology-node${tone}`} title={t(`hubTopology.via.${node.via}`)}>
      {node.here ? <Laptop size={14} /> : <Server size={14} />}
      <span>{node.name}</span>
      {node.here && <em>{t("hubTopology.here")}</em>}
      <small>{t(`hubTopology.via.${node.via}`)}</small>
      {action && <span className="hub-topology-node-action">{action}</span>}
    </div>
  );
}
