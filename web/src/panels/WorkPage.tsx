import { Suspense, lazy } from "react";
import { PageTabs, useHashSubview } from "../components/PageTabs";
import { useI18n } from "../i18n";
import { WorkPanel } from "./WorkPanel";

const SessionsPanel = lazy(() => import("./SessionsPanel").then((module) => ({ default: module.SessionsPanel })));

// What the agents are doing now, and the record of the sessions they ran.
const WORK_VIEWS = ["running", "sessions"] as const;

export function WorkPage() {
  const { t } = useI18n();
  const [view, select] = useHashSubview("work", WORK_VIEWS);
  return (
    <div className="page-stack">
      <PageTabs label={t("nav.work")} views={WORK_VIEWS} selected={view} onSelect={select} labelFor={(item) => t(`work.view.${item}`)} />
      {view === "running" && <WorkPanel />}
      {view === "sessions" && (
        <Suspense fallback={<div className="empty-state">{t("common.loading")}</div>}>
          <SessionsPanel />
        </Suspense>
      )}
    </div>
  );
}
