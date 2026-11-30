import { SlidingSelection } from "../SlidingSelection";
import { RefreshCw, X } from "lucide-react";
import { createPortal } from "react-dom";
import { useEffect, useId, useLayoutEffect, useState, type ReactNode } from "react";
import { useI18n } from "../../i18n";

/**
 * HeaderActions portals page-level primary/utility actions into the top
 * .workspace-header bar when mounted inside App, falling back inline in
 * standalone panel renders (e.g. unit tests).
 */
export function HeaderActions({ children, className }: { children: ReactNode; className?: string }) {
  const [target, setTarget] = useState<HTMLElement | null>(() =>
    typeof document !== "undefined" ? document.getElementById("workspace-header-actions") : null,
  );
  useLayoutEffect(() => {
    setTarget(document.getElementById("workspace-header-actions"));
  }, []);
  if (target) {
    return createPortal(children, target);
  }
  return <div className={className ? `control-row ${className}` : "control-row"}>{children}</div>;
}

/** Surface is the standard card container: header row + body. */
export function Surface({
  title,
  actions,
  children,
  className,
}: {
  title: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={className ? `surface ${className}` : "surface"}>
      <div className="surface-header">
        {typeof title === "string" ? <h2>{title}</h2> : title}
        {actions}
      </div>
      {children}
    </section>
  );
}

/** StatusBadge renders the shared dot + label badge. */
export function StatusBadge({
  tone,
  label,
  withDot = true,
}: {
  tone: "success" | "warning" | "danger" | "neutral";
  label: ReactNode;
  withDot?: boolean;
}) {
  return (
    <span className={`status-badge ${tone}`}>
      {withDot && <span className="status-dot" />}
      {label}
    </span>
  );
}

/** RefreshButton is the shared ghost refresh action used by panel headers. */
export function RefreshButton({ onClick, disabled }: { onClick: () => void; disabled?: boolean }) {
  const { t } = useI18n();
  return (
    <button className="ghost-action" onClick={onClick} disabled={disabled}>
      <RefreshCw size={15} />
      {t("common.refresh")}
    </button>
  );
}

/** SegmentedTabs renders the shared segmented sub-tab switcher. */
export function SegmentedTabs<T extends string>({
  value,
  onChange,
  options,
}: {
  value: T;
  onChange: (next: T) => void;
  options: { id: T; label: ReactNode }[];
}) {
  return (
    <SlidingSelection className="segmented" selected={value} role="group">
      {options.map((option) => (
        <button
          key={option.id}
          type="button"
          className={value === option.id ? "active" : ""}
          aria-pressed={value === option.id}
          onClick={() => onChange(option.id)}
        >
          {option.label}
        </button>
      ))}
    </SlidingSelection>
  );
}

/** SummaryStat is one label/value block of a panel summary strip. */
export function SummaryStat({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="summary-stat">
      <span className="summary-label">{label}</span>
      <span className="summary-value">{value}</span>
    </div>
  );
}

/**
 * Drawer renders a right-side overlay panel in a portal, closing on Escape
 * and locking body scroll while open.
 */
export function Drawer({
  open,
  onClose,
  children,
  className,
  title,
  subtitle,
  headerActions,
  titleId,
}: {
  open: boolean;
  onClose: () => void;
  children: ReactNode;
  className?: string;
  title?: ReactNode;
  subtitle?: ReactNode;
  headerActions?: ReactNode;
  titleId?: string;
}) {
  const { t } = useI18n();
  const generatedTitleId = useId();
  const headingId = titleId ?? generatedTitleId;
  useEffect(() => {
    if (!open) return;
    const previousOverflow = document.body.style.overflow;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector(".confirm-dialog-layer, .meeting-dialog-layer, .remote-directory-picker")) return;
      event.preventDefault();
      onClose();
    };
    document.body.style.overflow = "hidden";
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [open, onClose]);
  if (!open) return null;
  const hasFrame = title !== undefined;
  const usePortal = typeof document !== "undefined" && Boolean(document.getElementById("workspace-header-actions"));
  const layer = (
    <div className="provider-drawer-layer">
      <button className="provider-drawer-backdrop" type="button" aria-label={t("common.close")} onClick={onClose} />
      <aside
        className={className ? `provider-drawer ${className}` : "provider-drawer"}
        role={hasFrame ? "dialog" : undefined}
        aria-modal={hasFrame ? "true" : undefined}
        aria-labelledby={hasFrame ? headingId : undefined}
      >
        {hasFrame ? (
          <>
            <div className="provider-builder-head">
              <div className="provider-form-title">
                <div>
                  <h2 id={headingId}>{title}</h2>
                  {subtitle && <span className="muted">{subtitle}</span>}
                </div>
              </div>
              <div className="table-actions">
                {headerActions}
                <button className="ghost-action drawer-close" type="button" onClick={onClose}>
                  <X size={15} aria-hidden="true" />
                  {t("common.close")}
                </button>
              </div>
            </div>
            <div className="surface-body provider-builder-body agent-drawer-body">{children}</div>
          </>
        ) : children}
      </aside>
    </div>
  );
  return usePortal ? createPortal(layer, document.body) : layer;
}
