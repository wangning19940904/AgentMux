import { Bot, Pencil } from "lucide-react";
import type { SuperAgent, SuperAgentSource } from "../../api";
import { useI18n } from "../../i18n";

// AgentTriggerRow is one of an agent's own triggers, such as a Feishu message
// source or a custom callback (a Meego poller); it is edited in the agent.
export function AgentTriggerRow({ agent, source, onEdit }: { agent: SuperAgent; source: SuperAgentSource; onEdit?: () => void }) {
  const { t } = useI18n();
  const kind = t(`superAgents.kind.${source.kind}`);
  const name = source.name?.trim() || source.id;
  return (
    <div className="connect-row agent-trigger-row">
      <div className="connect-row-summary">
        <div className="agent-list-main">
          <span className="provider-icon"><Bot size={16} aria-hidden="true" /></span>
          <span>
            <strong>{name}</strong>
            <small>{kind} → {agent.name}</small>
          </span>
          <span className={`status-badge ${source.enabled ? "success" : ""}`}>
            <span className="status-dot" />
            {source.enabled ? t("common.enabled") : t("common.disabled")}
          </span>
          {onEdit && (
            <button className="ghost-action" type="button" onClick={onEdit}>
              <Pencil size={14} aria-hidden="true" />
              {t("triggers.editInAgent")}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
