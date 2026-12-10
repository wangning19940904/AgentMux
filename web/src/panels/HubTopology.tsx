import { ArrowLeftRight, CheckCircle2, Globe, Laptop, RadioTower, RefreshCw, Server, ShieldAlert, WifiOff } from "lucide-react";
import type { ReactNode } from "react";
import { useI18n } from "../i18n";
import type { HubState, HubTopology as Topology, HubTopologyHub, HubTopologyNode } from "./hubTopologyModel";

// HubTopology draws how messages move between the primary Hub, the Hubs that
// keep a copy of it, the relay in front of them (where there is one) and the
// machines that report to the primary. The rules it states follow
// docs/architecture/hub-and-super-agents.md §4.2.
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
  const { mode, primary, standbys, nodes } = topology;
  const replicated = mode === "relay" || mode === "pair" || mode === "front";
  const switchTo = (hub: HubTopologyHub) => actions?.makePrimary && (
    <button className="ghost-action" type="button" disabled={Boolean(actions.busy) || Boolean(topology.front?.switching)}
      onClick={() => actions.makePrimary?.(hub.id)}>
      {actions.busy === hub.id ? t("hubTopology.switching") : t("hubTopology.makePrimary")}
    </button>
  );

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

      <div className="hub-topology-grid">
        {mode === "front" && (
          <>
            <div className="hub-topology-box relay front">
              <Globe size={16} />
              <div>
                <strong>{t("hubTopology.frontDoor")}</strong>
                <span>{topology.front?.publicURL || t("hubTopology.frontDoorHint")}</span>
              </div>
            </div>
            <div className="hub-topology-relay-wire to-primary">
              <Flow direction="down" label={t("hubTopology.flow.frontForward")} />
            </div>
            <div className="hub-topology-relay-wire to-standby">
              <Flow direction="down" dashed label={t("hubTopology.flow.frontFailover")} />
            </div>
          </>
        )}
        {mode === "relay" && (
          <>
            <div className="hub-topology-box relay">
              <RadioTower size={16} />
              <div>
                <strong>{t("hubTopology.relay")}</strong>
                <span>{t("hubTopology.relayHint")}</span>
              </div>
            </div>
            <div className="hub-topology-relay-wire to-primary">
              <Flow direction="down" label={t("hubTopology.flow.lease")} />
            </div>
            <div className="hub-topology-relay-wire to-standby">
              <Flow direction="down" dashed label={t("hubTopology.flow.leaseFailover")} />
            </div>
          </>
        )}
        <div className="hub-topology-column nodes">
          <span className="hub-topology-column-title">{t("hubTopology.nodes", { count: nodes.length })}</span>
          {nodes.length === 0
            ? <span className="hub-topology-empty">{t("hubTopology.noNodes")}</span>
            : nodes.map((node) => (
              <NodeChip key={node.id} node={node}
                action={actions?.makePrimary && actions.canSetUp?.(node) ? (
                  <button className="ghost-action" type="button" disabled={Boolean(actions.busy)}
                    onClick={() => actions.makePrimary?.(node.id)}>
                    {actions.busy === node.id ? t("hubTopology.settingUp") : t("hubTopology.makePrimary")}
                  </button>
                ) : undefined} />
            ))}
        </div>

        <div className="hub-topology-lane">
          <Flow direction="right" label={t("hubTopology.flow.reports")} />
          <Flow direction="left" label={t("hubTopology.flow.requests")} />
          <span className="hub-topology-lane-note">
            {t(mode === "relay" ? "hubTopology.flow.nodesViaRelay" : mode === "front" ? "hubTopology.flow.nodesViaFront" : "hubTopology.flow.nodesDialOut")}
          </span>
        </div>

        <div className="hub-topology-column">
          <span className="hub-topology-column-title">{t("hubTopology.primary")}</span>
          <HubCard hub={hubElsewhere ? { ...primary, here: false } : primary} primary />
        </div>

        <div className="hub-topology-lane">
          {replicated || standbys.length ? (
            <>
              <Flow direction="right" label={t("hubTopology.flow.changes")} />
              <Flow direction="right" dashed label={t("hubTopology.flow.snapshot")} />
              {mode === "relay" && <Flow direction="right" dashed label={t("hubTopology.flow.identity")} />}
              {mode === "front" && <Flow direction="right" dashed label={t("hubTopology.flow.frontFence")} />}
              <Flow direction="left" label={t(mode === "pair" ? "hubTopology.flow.accountsHandOver" : "hubTopology.flow.accounts")} />
              <span className="hub-topology-lane-note">{t("hubTopology.flow.pulled")}</span>
            </>
          ) : (
            <span className="hub-topology-lane-note">{t("hubTopology.flow.none")}</span>
          )}
        </div>

        <div className="hub-topology-column">
          <span className="hub-topology-column-title">{t("hubTopology.standby")}</span>
          {standbys.length === 0
            ? <div className="hub-topology-box placeholder">{t("hubTopology.noStandby")}</div>
            : standbys.map((hub) => <HubCard key={hub.id} hub={hub} action={mode === "front" ? switchTo(hub) : undefined} />)}
        </div>
      </div>

      {topology.front && (topology.front.switching || topology.front.switchError || topology.front.returnPaused) && (
        <p className={`remote-backup-line${topology.front.switchError || topology.front.returnPaused ? " warning" : ""}`} role="status">
          {topology.front.switching
            ? t("hubTopology.frontSwitching")
            : topology.front.returnPaused
              ? t("hubTopology.frontReturnPaused", { count: topology.front.failovers })
              : t("hubTopology.frontSwitchFailed", { error: topology.front.switchError ?? "" })}
        </p>
      )}
      <div className="hub-topology-notes">
        <Note title={t("hubTopology.failoverTitle")}>{t(`hubTopology.failover.${mode}`)}</Note>
        <Note title={t("hubTopology.setRolesTitle")}>
          {t(rolesNote(mode, Boolean(actions?.canSetUp), hubElsewhere))}
        </Note>
        {(replicated || standbys.length > 0) && <Note title={t("hubTopology.notCopiedTitle")}>{t("hubTopology.notCopied")}</Note>}
      </div>
    </section>
  );
}

// rolesNote says how the primary and standby are chosen in mode.
function rolesNote(mode: Topology["mode"], canFront: boolean, hubElsewhere: boolean): string {
  if (mode === "relay") return "hubTopology.setRoles.relay";
  if (mode === "front") return "hubTopology.setRoles.front";
  if (canFront) return "hubTopology.setRoles.canFront";
  if (mode === "node") return "hubTopology.setRoles.node";
  return hubElsewhere ? "hubTopology.setRoles.elsewhere" : "hubTopology.setRoles.pair";
}

function Note({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="hub-topology-note">
      <strong>{title}</strong>
      <p>{children}</p>
    </div>
  );
}

// Flow is one labelled arrow. Down arrows run from the relay to the hubs.
function Flow({ direction, label, dashed = false }: { direction: "left" | "right" | "down"; label: string; dashed?: boolean }) {
  return (
    <div className={`hub-flow ${direction}${dashed ? " dashed" : ""}`}>
      <span className="hub-flow-label">{label}</span>
      <span className="hub-flow-line" aria-hidden="true"><span className="hub-flow-pulse" /></span>
    </div>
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

function HubCard({ hub, primary = false, action }: { hub: HubTopologyHub; primary?: boolean; action?: ReactNode }) {
  const { t } = useI18n();
  const facts: string[] = [];
  if (typeof hub.lag === "number") {
    facts.push(hub.lag === 0 ? t("hubTopology.caughtUp") : t("hubTopology.behind", { count: hub.lag }));
  } else if (typeof hub.appliedSeq === "number") {
    facts.push(t("hubTopology.applied", { seq: hub.appliedSeq }));
  }
  if (hub.lastSync) facts.push(t("hubTopology.lastSync", { time: new Date(hub.lastSync).toLocaleString() }));
  return (
    <div className={`hub-topology-box hub${primary ? " primary" : ""}`} title={hub.error}>
      {hub.here ? <Laptop size={16} /> : <Server size={16} />}
      <div>
        <strong>
          {hub.name}
          {hub.here && <em>{t("hubTopology.here")}</em>}
        </strong>
        <span className={`status-badge ${STATE_TONE[hub.state]}`}>
          <StateIcon state={hub.state} />
          {t(`hubTopology.state.${hub.state}${primary && hub.state === "ok" ? "Primary" : ""}`)}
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
