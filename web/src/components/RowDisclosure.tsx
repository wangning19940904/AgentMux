import { ChevronDown } from "lucide-react";
import { useCallback, useId, useState, type MouseEvent, type ReactNode } from "react";
import { useI18n } from "../i18n";

const INTERACTIVE_SELECTOR = "button, a, input, select, textarea, summary, label, [role='switch'], [role='button'], .disclosure-body";

export function DisclosurePanel({ id, expanded, children }: {
  id: string;
  expanded: boolean;
  children: ReactNode;
}) {
  const setPanel = useCallback((panel: HTMLDivElement | null) => {
    if (panel) panel.inert = !expanded;
  }, [expanded]);
  return (
    <div className="disclosure-body" id={id} ref={setPanel} aria-hidden={!expanded}>
      <div className="disclosure-clip">{children}</div>
    </div>
  );
}

export function RowDisclosure({ className, name, summary, preview, quickActions, children, onDoubleClick }: {
  className: string;
  name: string;
  summary: ReactNode;
  preview?: ReactNode;
  quickActions?: ReactNode;
  children: ReactNode;
  onDoubleClick?: () => void;
}) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const panelId = useId();
  function handleRowClick(event: MouseEvent<HTMLElement>) {
    const target = event.target as HTMLElement | null;
    if (target?.closest(INTERACTIVE_SELECTOR)) return;
    if (window.getSelection?.()?.toString().trim()) return;
    setExpanded((open) => !open);
  }
  return (
    <article className={`disclosure-row ${className}`} onClick={handleRowClick} onDoubleClick={onDoubleClick}>
      <div className="disclosure-summary">
        {summary}
        <div className="disclosure-controls">
          {quickActions && !expanded && (
            <div
              className="disclosure-quick-actions"
              onClick={(event) => event.stopPropagation()}
              onDoubleClick={(event) => event.stopPropagation()}
            >
              {quickActions}
            </div>
          )}
          <button
            className="ghost-action disclosure-toggle"
            type="button"
            aria-expanded={expanded}
            aria-controls={panelId}
            aria-label={t(expanded ? "common.collapseDetailsFor" : "common.detailsFor", { name })}
            onClick={(event) => {
              event.stopPropagation();
              setExpanded((open) => !open);
            }}
            onDoubleClick={(event) => event.stopPropagation()}
          >
            {t(expanded ? "common.collapseDetails" : "common.details")}
            <ChevronDown size={14} aria-hidden="true" />
          </button>
        </div>
      </div>
      {preview && <div className="disclosure-preview">{preview}</div>}
      <DisclosurePanel id={panelId} expanded={expanded}>
        <div className="disclosure-content">{children}</div>
      </DisclosurePanel>
    </article>
  );
}
