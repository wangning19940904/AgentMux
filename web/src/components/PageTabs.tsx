import { useCallback, useEffect, useState } from "react";
import { SlidingSelection } from "./SlidingSelection";

// hashSubview reads the view of a page with tabs from its #tab/view route. A
// route without a known view opens the first one.
export function hashSubview<V extends string>(tab: string, views: readonly V[]): V {
  const path = window.location.hash.replace(/^#\/?/, "").split("?", 1)[0];
  const [head, view] = path.split("/");
  return head === tab && (views as readonly string[]).includes(view) ? view as V : views[0];
}

// useHashSubview keeps a page's tab in its route, so a link or Back reopens
// the same tab. The first view is the page's plain #tab route.
export function useHashSubview<V extends string>(tab: string, views: readonly V[]): [V, (view: V) => void] {
  const [view, setView] = useState<V>(() => hashSubview(tab, views));
  useEffect(() => {
    const onHashChange = () => setView(hashSubview(tab, views));
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, [tab, views]);
  const select = useCallback((next: V) => {
    const hash = next === views[0] ? `#${tab}` : `#${tab}/${next}`;
    if (window.location.hash === hash) setView(next);
    else window.location.hash = hash;
  }, [tab, views]);
  return [view, select];
}

export function PageTabs<V extends string>({ label, views, selected, labelFor, onSelect }: {
  label: string;
  views: readonly V[];
  selected: V;
  labelFor: (view: V) => string;
  onSelect: (view: V) => void;
}) {
  return (
    <section className="surface page-tabs-bar">
      <SlidingSelection className="segmented page-tabs" selected={selected} role="group" aria-label={label}>
        {views.map((view) => (
          <button key={view} type="button" className={selected === view ? "active" : ""} aria-pressed={selected === view} onClick={() => onSelect(view)}>
            {labelFor(view)}
          </button>
        ))}
      </SlidingSelection>
    </section>
  );
}
