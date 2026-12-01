import { Suspense, lazy } from "react";
import { PageTabs, useHashSubview } from "../components/PageTabs";
import { useI18n } from "../i18n";
import { HealthPanel } from "./HealthPanel";

const MachineStatusPanel = lazy(() => import("./MachineStatusPanel").then((module) => ({ default: module.MachineStatusPanel })));

// Health answers "is everything working": the summary of every dependency,
// and the live resources of each machine.
const HEALTH_VIEWS = ["overview", "machines"] as const;

export function HealthPage() {
  const { t } = useI18n();
  const [view, select] = useHashSubview("health", HEALTH_VIEWS);
  return (
    <div className="page-stack">
      <PageTabs label={t("health.title")} views={HEALTH_VIEWS} selected={view} onSelect={select} labelFor={(item) => t(`health.view.${item}`)} />
      {view === "overview" && <HealthPanel />}
      {view === "machines" && (
        <Suspense fallback={<div className="empty-state">{t("common.loading")}</div>}>
          <MachineStatusPanel />
        </Suspense>
      )}
    </div>
  );
}
