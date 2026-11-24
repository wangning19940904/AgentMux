import { Check, FileText, X } from "lucide-react";
import { useEffect, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { api } from "../api";
import type { SuperAgent, SuperAgentReport, SuperAgentReportLesson, SuperAgentReportTask } from "../api";
import { usePolling } from "../hooks/usePolling";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";
import { PlanCard, TicketCard } from "./superAgentCards";
import type { CardContext } from "./superAgentCards";

const taskOrder: SuperAgentReportTask["status"][] = ["done", "in_progress", "waiting", "failed", "stopped"];

export function taskStatusClass(status: string) {
  return { done: "succeeded", in_progress: "running", waiting: "queued", failed: "failed", stopped: "cancelled" }[status] ?? "running";
}

export function lessonStatusClass(status: string) {
  return { proposed: "queued", saved: "running", confirmed: "succeeded", rejected: "cancelled" }[status] ?? "queued";
}

// lessonsWaiting counts the lessons of a report nobody has decided yet.
export function lessonsWaiting(report: SuperAgentReport) {
  return (report.lessons ?? []).filter((lesson) => lesson.status === "proposed" || lesson.status === "saved").length;
}

// SuperAgentReports shows an agent's daily reports: every task and where it
// stands, each lesson with its Confirm and Reject, and what waits for a
// person, with the Tickets and plans it names so the next step can be taken
// here. reportID opens one report, as a link from a chat does.
export function SuperAgentReports({ agent, context, reportID, declineNotes, onDeclineNote }: {
  agent: SuperAgent;
  context: CardContext;
  reportID?: string;
  declineNotes: Record<string, string>;
  onDeclineNote: (planID: string, value: string) => void;
}) {
  const { t } = useI18n();
  const reports = useAsync(() => api.superAgentReports(agent.id), [agent.id]);
  usePolling(reports.reload, 10_000);
  const [chosen, setChosen] = useState(reportID ?? "");
  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState("");
  useEffect(() => {
    if (reportID) setChosen(reportID);
  }, [reportID]);

  const items = reports.data ?? [];
  const report = items.find((item) => item.id === chosen) ?? items[0];
  const { time, activity } = context;

  async function run(label: string, action: () => Promise<unknown>) {
    setBusy(label);
    setNotice("");
    try {
      await action();
      await reports.reload();
    } catch (error) {
      setNotice(error instanceof Error ? error.message : String(error));
      await reports.reload();
    } finally {
      setBusy("");
    }
  }

  const tickets = (ids?: string[]) => (ids ?? []).map((id) => activity?.tickets.find((ticket) => ticket.id === id)).filter((ticket) => ticket !== undefined);
  const pendingPlans = (activity?.plans ?? []).filter((plan) => plan.status === "pending");
  const counts = (tasks: SuperAgentReportTask[]) => taskOrder
    .map((status) => ({ status, count: tasks.filter((task) => task.status === status).length }))
    .filter((entry) => entry.count > 0);

  return (
    <div className="super-agent-reports">
      <div className="control-row super-agent-reports-bar">
        {items.length > 0 && (
          <select aria-label={t("superAgents.reports.choose")} value={report?.id ?? ""} onChange={(event) => setChosen(event.target.value)}>
            {items.map((item) => (
              <option key={item.id} value={item.id}>
                {reportDay(item)}{item.pending ? ` · ${t("superAgents.reports.writing")}` : lessonsWaiting(item) > 0 ? ` · ${t("superAgents.reports.waitingCount", { count: lessonsWaiting(item) })}` : ""}
              </option>
            ))}
          </select>
        )}
        <button className="ghost-action" disabled={Boolean(busy) || !agent.enabled} onClick={() => void run("write", async () => {
          await api.runSuperAgentDailyReport(agent.id);
          setNotice(t("superAgents.reports.requested"));
        })}><FileText size={14} /> {t("superAgentForm.dailyReport.runNow")}</button>
      </div>
      {notice && <div className="session-notice" role="status">{notice}</div>}
      {reports.error && <div className="session-notice error" role="alert">{String(reports.error)}</div>}
      {!reports.loading && items.length === 0 && <div className="empty-state">{t("superAgents.reports.empty")}</div>}

      {report && (
        <article className="super-agent-report">
          <header>
            <div>
              <h4>{t("superAgents.reports.title", { day: reportDay(report) })}</h4>
              <small className="muted">
                {t("superAgents.reports.covers", { from: time(report.from), to: time(report.to) })}
                {report.sent_to ? ` · ${t(report.card ? "superAgents.reports.sentCard" : "superAgents.reports.sent", { place: report.sent_to })}` : ` · ${t("superAgents.reports.kept")}`}
              </small>
            </div>
            {report.pending && <span className="status-badge status-running">{t("superAgents.reports.writing")}</span>}
          </header>
          {report.send_error && <div className="session-notice error" role="alert">{t("superAgents.reports.sendError", { error: report.send_error })}</div>}
          {report.facts && <div className="session-notice" role="status">{t("superAgents.reports.facts")}</div>}
          {report.summary && <p className="super-agent-report-summary">{report.summary}</p>}

          {(report.tasks ?? []).length > 0 && (
            <section>
              <h5>
                {t("superAgents.reports.tasks")} <span className="muted">{(report.tasks ?? []).length}</span>
                <span className="control-row">
                  {counts(report.tasks ?? []).map((entry) => (
                    <span key={entry.status} className={`status-badge status-${taskStatusClass(entry.status)}`}>{entry.count} {t(`superAgents.reports.task.${entry.status}`)}</span>
                  ))}
                </span>
              </h5>
              <ul className="super-agent-report-tasks">
                {(report.tasks ?? []).map((task, index) => (
                  <li key={index}>
                    <span className={`status-badge status-${taskStatusClass(task.status)}`}>{t(`superAgents.reports.task.${task.status}`)}</span>
                    <div>
                      <strong>{task.title}</strong>
                      {task.recorded && <small className="muted"> · {t("superAgents.reports.recorded")}</small>}
                      {task.detail && <p>{task.detail}</p>}
                      {task.next && <p className="muted">{t("superAgents.reports.next")}: {task.next}</p>}
                      <LinkedTickets tickets={tickets(task.ticket_ids)} context={context} />
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          )}

          {(report.lessons ?? []).length > 0 && (
            <section>
              <h5>{t("superAgents.reports.lessons")} <span className="muted">{(report.lessons ?? []).length}</span></h5>
              <p className="muted">{t("superAgents.reports.lessonsHelp")}</p>
              <div className="super-agent-report-cards">
                {(report.lessons ?? []).map((lesson) => (
                  <LessonCard key={lesson.id} lesson={lesson} busy={busy} time={time}
                    decide={(verdict) => void run(`${lesson.id}-${verdict}`, () => api.decideSuperAgentReportLesson(agent.id, report.id, lesson.id, verdict))} />
                ))}
              </div>
            </section>
          )}

          {((report.needs_attention ?? []).length > 0 || pendingPlans.length > 0) && (
            <section>
              <h5>{t("superAgents.reports.attention")} <span className="muted">{(report.needs_attention ?? []).length}</span></h5>
              <div className="super-agent-report-cards">
                {(report.needs_attention ?? []).map((item, index) => (
                  <article key={index} className="super-agent-report-item attention">
                    <header><strong>{item.title}</strong>{item.who && <span className="super-agent-tier">{item.who}</span>}</header>
                    {item.detail && <Prose text={item.detail} />}
                    {item.action && <div className="super-agent-report-action"><strong>{t("superAgents.reports.action")}</strong><Prose text={item.action} /></div>}
                    <LinkedTickets tickets={tickets(item.ticket_ids)} context={context} />
                  </article>
                ))}
              </div>
              {pendingPlans.length > 0 && (
                <>
                  <p className="muted">{t("superAgents.reports.pendingPlans")}</p>
                  <div className="ticket-list">
                    {pendingPlans.map((plan) => (
                      <PlanCard key={plan.id} plan={plan} context={context} declineNote={declineNotes[plan.id] ?? ""} onDeclineNote={(value) => onDeclineNote(plan.id, value)} />
                    ))}
                  </div>
                </>
              )}
            </section>
          )}

          {(report.other ?? []).length > 0 && (
            <section>
              <h5>{t("superAgents.reports.other")}</h5>
              <ul>{(report.other ?? []).map((line, index) => <li key={index}>{line}</li>)}</ul>
            </section>
          )}

          {report.text && !report.summary && (report.lessons ?? []).length === 0 && (report.needs_attention ?? []).length === 0 && (
            <section><pre className="super-agent-report-text">{report.text}</pre></section>
          )}
        </article>
      )}
    </div>
  );
}

// reportDay is the day a report is named after, from its title.
function reportDay(report: SuperAgentReport) {
  return report.title.replace(/^Daily report\s+/, "");
}

function Prose({ text }: { text: string }) {
  return <div className="super-agent-report-prose"><ReactMarkdown remarkPlugins={[remarkGfm]}>{text}</ReactMarkdown></div>;
}

function LinkedTickets({ tickets, context }: { tickets: NonNullable<CardContext["activity"]>["tickets"]; context: CardContext }) {
  const { t } = useI18n();
  if (tickets.length === 0) return null;
  return (
    <details className="super-agent-report-tickets">
      <summary>{t("superAgents.reports.tickets", { count: tickets.length })}</summary>
      <div className="ticket-list">{tickets.map((ticket) => <TicketCard key={ticket.id} ticket={ticket} context={context} />)}</div>
    </details>
  );
}

function LessonCard({ lesson, busy, time, decide }: {
  lesson: SuperAgentReportLesson;
  busy: string;
  time: (value?: string) => string;
  decide: (verdict: "confirm" | "reject") => void;
}) {
  const { t } = useI18n();
  const open = lesson.status === "proposed" || lesson.status === "saved";
  return (
    <article className={`super-agent-report-item lesson-${lesson.status}`}>
      <header>
        <strong>{lesson.title}</strong>
        <span className="control-row">
          <span className="super-agent-tier">{t(`superAgents.reports.kind.${lesson.kind ?? "lesson"}`)}</span>
          <span className={`status-badge status-${lessonStatusClass(lesson.status)}`}>{t(`superAgents.reports.lesson.${lesson.status}`)}</span>
        </span>
      </header>
      {lesson.when && <p className="super-agent-report-fact"><strong>{t("superAgents.reports.when")}</strong> {lesson.when}</p>}
      {lesson.detail && <Prose text={lesson.detail} />}
      {lesson.why && <p className="super-agent-report-fact"><strong>{t("superAgents.reports.why")}</strong> {lesson.why}</p>}
      {lesson.source && <small className="muted">{t("superAgents.reports.source", { source: lesson.source })}</small>}
      {open ? (
        <>
          <small className="muted">{lesson.status === "saved" ? t("superAgents.reports.savedHelp", { file: lesson.file ?? "" }) : t("superAgents.reports.proposedHelp")}</small>
          <div className="control-row">
            <button className="action" disabled={Boolean(busy)} onClick={() => decide("confirm")}><Check size={13} /> {t(lesson.status === "saved" ? "superAgents.reports.keep" : "superAgents.reports.confirm")}</button>
            <button className="ghost-action danger-action" disabled={Boolean(busy)} onClick={() => decide("reject")}><X size={13} /> {t(lesson.status === "saved" ? "superAgents.reports.remove" : "superAgents.reports.reject")}</button>
          </div>
        </>
      ) : (
        <small className="muted">
          {t("superAgents.reports.decidedBy", { status: t(`superAgents.reports.lesson.${lesson.status}`), name: lesson.decided_by || "", time: time(lesson.decided_at) })}
          {lesson.status === "confirmed" && lesson.file ? ` · ${lesson.file}` : ""}
        </small>
      )}
    </article>
  );
}
