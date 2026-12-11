import { Check, ChevronDown, Clock, ExternalLink, Inbox, RefreshCw, X } from "lucide-react";
import { useMemo, useState } from "react";
import { api } from "../api";
import type { NeedsYouItem } from "../api";
import { mailboxAPI } from "../api/mailbox";
import { networkAPI } from "../api/network";
import { confirmAction } from "../components/ConfirmDialog";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";

// An item nobody acted on for this long has most likely stopped mattering:
// it is shown apart, folded away, with a way to close the lot.
export const STALE_AFTER_MS = 7 * 24 * 60 * 60 * 1000;

type Translate = ReturnType<typeof useI18n>["t"];
type Run = (key: string, action: () => Promise<unknown>) => Promise<void>;

export function isStale(item: NeedsYouItem, now = Date.now()) {
  const since = new Date(item.since).getTime();
  return !Number.isNaN(since) && now - since > STALE_AFTER_MS;
}

// Only a decision's Ticket can be closed from here: stopping it is what
// takes it off the list.
const closable = (item: NeedsYouItem) => item.kind === "decision" && Boolean(item.ticket_id);

// Everything waiting on the signed-in person in one place: plans to approve,
// questions to answer, decisions a ticket needs, paused network threads and
// contact requests. Each card says what it is, how long it has waited, which
// task it belongs to and how to settle it; the quick decisions are taken here,
// the rest open where they live. Items untouched for over a week sit in their
// own folded group, since the agent has most likely moved on.
export function NeedsYouPanel() {
  const { t } = useI18n();
  const list = useAsync(() => api.needsYou(), []);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const [filter, setFilter] = useState<string>("all");
  const run: Run = async (key, action) => {
    setBusy(key);
    setFailure("");
    try {
      await action();
    } catch (error) {
      setFailure(String(error));
    } finally {
      await list.reload();
      setBusy("");
    }
  };
  const items = list.data?.items ?? [];
  const now = Date.now();
  const kinds = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of items) counts.set(item.kind, (counts.get(item.kind) ?? 0) + 1);
    return [...counts.entries()];
  }, [items]);
  const staleCount = items.filter((item) => isStale(item, now)).length;
  const shown = items.filter((item) => filter === "all" || (filter === "stale" ? isStale(item, now) : item.kind === filter));
  // Newest first within each group: what was raised lately is likeliest to
  // still matter.
  const newestFirst = (left: NeedsYouItem, right: NeedsYouItem) => right.since.localeCompare(left.since);
  const recent = shown.filter((item) => !isStale(item, now)).sort(newestFirst);
  const stale = shown.filter((item) => isStale(item, now)).sort(newestFirst);
  const staleClosable = stale.filter(closable);

  const closeStale = async () => {
    if (!await confirmAction(t("needsYou.closeStaleConfirm", { count: staleClosable.length }), { title: t("needsYou.closeTitle"), confirmLabel: t("needsYou.close"), danger: true })) return;
    await run("stale", async () => {
      const failed: string[] = [];
      for (const item of staleClosable) {
        try {
          await api.stopSuperAgentTicket(item.ticket_id ?? "");
        } catch (error) {
          failed.push(`${item.title}: ${String(error)}`);
        }
      }
      if (failed.length) throw new Error(failed.join("\n"));
    });
  };

  const card = (item: NeedsYouItem) => <NeedsYouCard key={`${item.kind}:${item.id}`} item={item} now={now} busy={busy} run={run} />;
  return (
    <div className="page-stack needs-you-page">
      <section className="surface">
        <div className="surface-header">
          <div>
            <h2>{t("needsYou.title")}</h2>
            <p>{t("needsYou.subtitle")}</p>
          </div>
          <button className="ghost-action" type="button" onClick={() => void list.reload()}><RefreshCw size={15} /> {t("needsYou.refresh")}</button>
        </div>
        <div className="surface-body">
          {failure && <div className="session-notice warning needs-you-failure" role="alert">{failure}</div>}
          {list.error && <div className="session-notice warning" role="alert">{list.error}</div>}
          {(list.data?.problems ?? []).map((problem) => <div key={problem} className="session-notice warning" role="status">{problem}</div>)}
          {!list.loading && items.length === 0 && !list.error && <p className="muted"><Inbox size={15} /> {t("needsYou.empty")}</p>}
          {items.length > 0 && (
            <div className="needs-you-filters" role="tablist">
              <FilterChip active={filter === "all"} onClick={() => setFilter("all")} label={t("needsYou.filter.all")} count={items.length} />
              {kinds.map(([kind, count]) => <FilterChip key={kind} active={filter === kind} onClick={() => setFilter(kind)} label={t(`needsYou.kind.${kind}`)} count={count} />)}
              {staleCount > 0 && <FilterChip active={filter === "stale"} onClick={() => setFilter("stale")} label={t("needsYou.filter.stale")} count={staleCount} tone="stale" />}
            </div>
          )}
          {recent.length > 0 && (
            <section className="needs-you-group">
              {filter !== "stale" && <h3>{t("needsYou.group.recent")} <span>{recent.length}</span></h3>}
              <div className="needs-you-list">{recent.map(card)}</div>
            </section>
          )}
          {stale.length > 0 && (
            <details className="needs-you-group needs-you-stale" open={recent.length === 0 || filter === "stale"}>
              <summary>
                <ChevronDown size={15} className="needs-you-chevron" />
                <h3>{t("needsYou.group.stale")} <span>{stale.length}</span></h3>
              </summary>
              <div className="needs-you-stale-bar">
                <p>{t("needsYou.group.staleHint")}</p>
                {staleClosable.length > 0 && (
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void closeStale()}>
                    <X size={13} /> {t("needsYou.closeStale", { count: staleClosable.length })}
                  </button>
                )}
              </div>
              <div className="needs-you-list">{stale.map(card)}</div>
            </details>
          )}
        </div>
      </section>
    </div>
  );
}

function FilterChip({ active, onClick, label, count, tone }: { active: boolean; onClick: () => void; label: string; count: number; tone?: "stale" }) {
  return (
    <button type="button" role="tab" aria-selected={active} className={`needs-you-chip${active ? " active" : ""}${tone ? ` ${tone}` : ""}`} onClick={onClick}>
      {label} <span>{count}</span>
    </button>
  );
}

// ago words how long ago a time was, coarsely.
function ago(t: Translate, since: string, now: number) {
  const time = new Date(since).getTime();
  if (Number.isNaN(time)) return "";
  const minutes = Math.floor(Math.max(0, now - time) / 60_000);
  if (minutes < 1) return t("needsYou.ago.now");
  if (minutes < 60) return t("needsYou.ago.minutes", { count: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t("needsYou.ago.hours", { count: hours });
  return t("needsYou.ago.days", { count: Math.floor(hours / 24) });
}

// placeText words where an item waits in the viewer's language, falling back
// to the server's own description.
export function placeText(t: Translate, item: NeedsYouItem) {
  const name = item.place_name ?? "";
  switch (item.place_kind) {
    case "feishu":
    case "slack":
    case "chat":
      return name ? t(`needsYou.place.${item.place_kind}`, { name }) : t(`needsYou.place.${item.place_kind}Unnamed`);
    case "github":
      return t("needsYou.place.github", { name });
    case "email":
    case "console":
      return t(`needsYou.place.${item.place_kind}`);
  }
  return item.where ?? "";
}

function howTo(t: Translate, item: NeedsYouItem, place: string) {
  switch (item.kind) {
    case "decision":
      return place ? t("needsYou.how.decision", { place }) : t("needsYou.how.decisionNoPlace");
    case "ask":
      return t("needsYou.how.ask", { place: place || "—" });
    default:
      return t(`needsYou.how.${item.kind}`);
  }
}

function statusTone(status: string) {
  return { ready: "success", failed: "danger", stopped: "" }[status] ?? "warning";
}

function NeedsYouCard({ item, now, busy, run }: { item: NeedsYouItem; now: number; busy: string; run: Run }) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const key = `${item.kind}:${item.id}`;
  const agentLink = item.agent_id ? `#agents?agent=${encodeURIComponent(item.agent_id)}` : "";
  const stale = isStale(item, now);
  const place = placeText(t, item);
  const disabled = Boolean(busy);
  const long = (item.detail ?? "").length > 140;

  const close = async () => {
    if (!await confirmAction(t("needsYou.closeConfirm", { title: item.title }), { title: t("needsYou.closeTitle"), confirmLabel: t("needsYou.close"), danger: true })) return;
    await run(key, () => api.stopSuperAgentTicket(item.ticket_id ?? ""));
  };

  let actions: React.ReactNode = null;
  switch (item.action) {
    case "approve":
      actions = (
        <>
          <button className="action" type="button" disabled={disabled} onClick={() => void run(key, () => api.approveSuperAgentPlan(item.agent_id ?? "", item.id, false))}><Check size={13} /> {t("needsYou.approve")}</button>
          <button className="ghost-action danger-action" type="button" disabled={disabled} onClick={() => void run(key, () => api.declineSuperAgentPlan(item.agent_id ?? "", item.id))}><X size={13} /> {t("needsYou.decline")}</button>
        </>
      );
      break;
    case "extend":
      actions = <button className="action" type="button" disabled={disabled} onClick={() => void run(key, () => networkAPI.extendThread(item.id))}>{t("needsYou.extend")}</button>;
      break;
    case "accept":
      actions = <button className="action" type="button" disabled={disabled} onClick={() => void run(key, () => mailboxAPI.acceptContact(item.id))}><Check size={13} /> {t("needsYou.accept")}</button>;
      break;
    case "answer":
      actions = agentLink ? <a className="action" href={agentLink}>{t("needsYou.answer")}</a> : null;
      break;
    default:
      actions = (
        <>
          {agentLink && <a className="ghost-action" href={agentLink}><ExternalLink size={13} /> {t("needsYou.openAgent")}</a>}
          {closable(item) && <button className="ghost-action danger-action" type="button" disabled={disabled} onClick={() => void close()}><X size={13} /> {t("needsYou.close")}</button>}
        </>
      );
  }

  return (
    <article className={`needs-you-card needs-you-${item.kind}${stale ? " is-stale" : ""}`}>
      <header>
        <span className={`needs-you-kind kind-${item.kind}`}>{t(`needsYou.kind.${item.kind}`)}</span>
        <strong>{item.title}</strong>
        <span className="needs-you-age" title={t("needsYou.since", { time: new Date(item.since).toLocaleString() })}>
          <Clock size={12} /> {ago(t, item.since, now)}
          {stale && <span className="status-badge warning">{t("needsYou.stale")}</span>}
        </span>
      </header>
      {item.detail && (
        <div className="needs-you-detail">
          <p className={long && !expanded ? "clamped" : ""}>{item.detail}</p>
          {long && <button type="button" className="link-button" onClick={() => setExpanded(!expanded)}>{expanded ? t("needsYou.less") : t("needsYou.more")}</button>}
        </div>
      )}
      {item.ticket_id ? (
        <dl className="needs-you-task" aria-label={t("needsYou.task.title")}>
          <div className="needs-you-task-head">{t("needsYou.task.title")}</div>
          {item.ticket_status && <div><dt>{t("needsYou.task.status")}</dt><dd><span className={`status-badge ${statusTone(item.ticket_status)}`}>{t(`superAgents.ticket.${item.ticket_status}`)}</span></dd></div>}
          {item.agent_name && <div><dt>{t("needsYou.task.agent")}</dt><dd>{item.agent_name}</dd></div>}
          {item.worker && <div><dt>{t("needsYou.task.worker")}</dt><dd>{item.worker}</dd></div>}
          {place && <div><dt>{t("needsYou.task.source")}</dt><dd>{place}</dd></div>}
          {item.ticket_ask && <div className="wide"><dt>{t("needsYou.task.ask")}</dt><dd className="clamped">{item.ticket_ask}</dd></div>}
          <div className="wide"><dt>{t("needsYou.task.id")}</dt><dd><code>{item.ticket_id}</code></dd></div>
        </dl>
      ) : (
        (item.agent_name || place) && (
          <p className="needs-you-meta">{[item.agent_name, place && `${t("needsYou.task.source")} ${place}`].filter(Boolean).join(" · ")}</p>
        )
      )}
      <footer>
        <div className="needs-you-how">
          <strong>{t("needsYou.how")}</strong>
          <span>{howTo(t, item, place)}</span>
        </div>
        <div className="needs-you-actions">
          {/* A question's "waiting" is the thread it was asked for, which the
              place above already covers; people and agents read as who waits. */}
          {item.kind !== "questions" && item.kind !== "ask" && <small className="muted">{t("needsYou.waiting", { who: item.waiting })}</small>}
          <div className="control-row">{actions}</div>
        </div>
      </footer>
    </article>
  );
}
