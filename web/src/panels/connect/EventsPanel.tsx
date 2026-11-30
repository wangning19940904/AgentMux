import { RefreshCw } from "lucide-react";
import { api } from "../../api";
import { useI18n } from "../../i18n";
import { useAsync } from "../../useAsync";
import { EventSubscriptionsSection } from "./EventSubscriptionsPanel";
import { TriggerList } from "./TriggerList";

// EventsPanel is how events leave AgentMux: event actions (a shell command or
// an HTTP POST to any address) and event subscriptions (signed, retried,
// loopback only). Neither runs an agent; what starts an agent's work
// (webhooks, scheduled tasks, its triggers) opens from the agent's row.
export function EventsPanel() {
  const { t } = useI18n();
  const triggers = useAsync(() => api.triggers(), []);
  const channels = useAsync(() => api.channels(), []);
  const reload = () => Promise.all([triggers.reload(), channels.reload()]);

  return (
    <div className="page-stack connect-page">
      <div className="surface connect-summary">
        <div className="surface-header">
          <p className="subtle-copy">{t("events.pageHelp")}</p>
          <button className="ghost-action" onClick={() => void reload()}>
            <RefreshCw size={15} />
            {t("common.refresh")}
          </button>
        </div>
      </div>

      <TriggerList
        triggers={triggers.data ?? []}
        loading={triggers.loading}
        channels={channels.data ?? []}
        agents={[]}
        kinds={["event"]}
        title={t("triggers.outbound")}
        help={t("triggers.outboundHelp")}
        newLabel={t("triggers.newEventAction")}
        emptyLabel={t("triggers.noEventActions")}
        onChanged={reload}
      />

      <EventSubscriptionsSection />
    </div>
  );
}
