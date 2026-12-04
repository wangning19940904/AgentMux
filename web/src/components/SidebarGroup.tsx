import type { LucideIcon } from "lucide-react";
import { DisclosurePanel } from "./RowDisclosure";
import { SlidingSelection } from "./SlidingSelection";

export function SidebarGroup<T extends string>({
  id, label, icon: Icon, items, current, expanded, disabled, onToggle, onSelect, onPrefetch, badges,
}: {
  id: string;
  label: string;
  icon: LucideIcon;
  items: readonly { id: T; label: string; icon: LucideIcon }[];
  current: T | "";
  expanded: boolean;
  disabled: boolean;
  onToggle: () => void;
  onSelect: (id: T) => void;
  onPrefetch?: (id: T) => void;
  // badges marks pages with a small dot, such as an available update, keyed
  // by page id with the dot's accessible description. The group button
  // carries the dot too while it is collapsed.
  badges?: Partial<Record<T, string>>;
}) {
  const panelId = `sidebar-group-${id}`;
  const groupBadge = expanded ? undefined : items.map((item) => badges?.[item.id]).find(Boolean);
  const groupLabel = groupBadge ? `${label} · ${groupBadge}` : label;
  return (
    <div className="sidebar-nav-group">
      <button
        type="button"
        className={`nav-item nav-primary-item sidebar-group-button${current && !expanded ? " active" : ""}`}
        aria-expanded={expanded}
        aria-controls={panelId}
        aria-label={groupLabel}
        title={groupLabel}
        disabled={disabled}
        onClick={onToggle}
      >
        <Icon size={17} aria-hidden="true" />
        <span>{label}</span>
        {groupBadge && <i className="nav-badge-dot" aria-hidden="true" />}
      </button>
      <DisclosurePanel id={panelId} expanded={expanded}>
        <SlidingSelection className="sidebar-subnav-list" selected={current} previewOnHover role="group" aria-label={label}>
          {items.map(({ id: itemId, label: itemLabel, icon: ItemIcon }) => {
            const badge = badges?.[itemId];
            const itemTitle = badge ? `${itemLabel} · ${badge}` : itemLabel;
            return (
              <button
                key={itemId}
                type="button"
                className={`sidebar-child${current === itemId ? " active" : ""}`}
                aria-current={current === itemId ? "page" : undefined}
                aria-label={badge ? itemTitle : undefined}
                title={itemTitle}
                disabled={disabled}
                onClick={() => onSelect(itemId)}
                onFocus={() => onPrefetch?.(itemId)}
                onMouseEnter={() => onPrefetch?.(itemId)}
              >
                <ItemIcon size={16} aria-hidden="true" />
                <span>{itemLabel}</span>
                {badge && <i className="nav-badge-dot" aria-hidden="true" />}
              </button>
            );
          })}
        </SlidingSelection>
      </DisclosurePanel>
    </div>
  );
}

// SidebarLink is a top-level destination with no pages under it: one button
// that opens the page, styled like a group's button but without a chevron.
export function SidebarLink<T extends string>({
  id, label, icon: Icon, current, disabled, onSelect, onPrefetch,
}: {
  id: T;
  label: string;
  icon: LucideIcon;
  current: boolean;
  disabled: boolean;
  onSelect: (id: T) => void;
  onPrefetch?: (id: T) => void;
}) {
  return (
    <div className="sidebar-nav-group">
      <button
        type="button"
        className={`nav-item nav-primary-item sidebar-link${current ? " active" : ""}`}
        aria-current={current ? "page" : undefined}
        aria-label={label}
        title={label}
        disabled={disabled}
        onClick={() => onSelect(id)}
        onFocus={() => onPrefetch?.(id)}
        onMouseEnter={() => onPrefetch?.(id)}
      >
        <Icon size={17} aria-hidden="true" />
        <span>{label}</span>
      </button>
    </div>
  );
}
