import { Check, Inbox, RefreshCw, X } from "lucide-react";
import { useState } from "react";
import { api } from "../api";
import type { NeedsYouItem } from "../api";
import { mailboxAPI } from "../api/mailbox";
import { networkAPI } from "../api/network";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";

// Everything waiting on the signed-in person in one place: plans to approve,
// questions to answer, decisions a ticket needs, paused network threads and
// contact requests. Each says what it is, who waits, since when, and what to
// do; the quick decisions are taken here, the rest open where they live.
export function NeedsYouPanel() {
  const { t } = useI18n();
  const list = useAsync(() => api.needsYou(), []);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const run = async (key: string, action: () => Promise<unknown>) => {
    setBusy(key);
    setFailure("");
    try {
      await action();
      await list.reload();
    } catch (error) {
      setFailure(String(error));
    } finally {
      setBusy("");
    }
  };
  const items = list.data?.items ?? [];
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
          {failure && <div className="session-notice warning" role="alert">{failure}</div>}
          {list.error && <div className="session-notice warning" role="alert">{list.error}</div>}
          {(list.data?.problems ?? []).map((problem) => <div key={problem} className="session-notice warning" role="status">{problem}</div>)}
          {!list.loading && items.length === 0 && !list.error && <p className="muted"><Inbox size={15} /> {t("needsYou.empty")}</p>}
          <div className="orchestration-task-list needs-you-list">
            {items.map((item) => <NeedsYouRow key={`${item.kind}:${item.id}`} item={item} busy={busy} run={run} />)}
          </div>
        </div>
      </section>
    </div>
  );
}

function NeedsYouRow({ item, busy, run }: { item: NeedsYouItem; busy: string; run: (key: string, action: () => Promise<unknown>) => Promise<void> }) {
  const { t } = useI18n();
  const key = `${item.kind}:${item.id}`;
  const agentLink = item.agent_id ? `#agents?agent=${encodeURIComponent(item.agent_id)}` : "";
  let action: React.ReactNode = null;
  switch (item.action) {
    case "approve":
      action = (
        <>
          <button className="action" disabled={Boolean(busy)} onClick={() => void run(key, () => api.approveSuperAgentPlan(item.agent_id ?? "", item.id, false))}><Check size={13} /> {t("needsYou.approve")}</button>
          <button className="ghost-action danger-action" disabled={Boolean(busy)} onClick={() => void run(key, () => api.declineSuperAgentPlan(item.agent_id ?? "", item.id))}><X size={13} /> {t("needsYou.decline")}</button>
        </>
      );
      break;
    case "extend":
      action = <button className="action" disabled={Boolean(busy)} onClick={() => void run(key, () => networkAPI.extendThread(item.id))}>{t("needsYou.extend")}</button>;
      break;
    case "accept":
      action = <button className="action" disabled={Boolean(busy)} onClick={() => void run(key, () => mailboxAPI.acceptContact(item.id))}><Check size={13} /> {t("needsYou.accept")}</button>;
      break;
    case "answer":
      action = agentLink ? <a className="action" href={agentLink}>{t("needsYou.answer")}</a> : null;
      break;
    default:
      action = (
        <>
          {item.where && <small>{t("needsYou.replyIn", { where: item.where })}</small>}
          {agentLink && <a className="ghost-action" href={agentLink}>{t("needsYou.openAgent")}</a>}
        </>
      );
  }
  return (
    <article className={`needs-you-item needs-you-${item.kind}`}>
      <header>
        <strong>{item.title}</strong>
        <span className="status-badge status-queued">{t(`needsYou.kind.${item.kind}`)}</span>
      </header>
      {item.detail && <p>{item.detail}</p>}
      <small>
        {[item.agent_name, t("needsYou.waiting", { who: item.waiting }), item.ticket_id].filter(Boolean).join(" · ")}
      </small>
      <div className="control-row">{action}</div>
      <time>{t("needsYou.since", { time: new Date(item.since).toLocaleString() })}</time>
    </article>
  );
}
