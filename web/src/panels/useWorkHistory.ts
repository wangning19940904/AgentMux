import { useCallback, useEffect, useRef, useState } from "react";
import { api, type MachineWork } from "../api";

// How many pages one "load older" may read on a machine when a page brings
// nothing the page does not already show, such as the Tickets of the last
// day that the work in hand already carries.
const MAX_PAGES_PER_LOAD = 5;

type Machine = { target_id: string; target_name?: string };

// useWorkHistory reads finished work a page at a time from each machine.
// machines are the ones whose work in hand loaded; known says whether a
// Ticket (target::id) is already on the page.
export function useWorkHistory(machines: Machine[], known: (key: string) => boolean) {
  const [loaded, setLoaded] = useState<MachineWork[]>([]);
  // Each machine's next page: absent before the first, null after the last.
  const [cursors, setCursors] = useState<Record<string, string | null>>({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(true);
  const cursorsRef = useRef(cursors);
  cursorsRef.current = cursors;
  const knownRef = useRef(known);
  knownRef.current = known;

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const pending = machines.filter((machine) => cursors[machine.target_id] !== null);
  const started = Object.keys(cursors).length > 0;
  const done = machines.length > 0 && pending.length === 0;

  const loadMore = useCallback(async () => {
    const targets = machines.filter((machine) => cursorsRef.current[machine.target_id] !== null);
    if (targets.length === 0) return;
    setLoading(true);
    setError("");
    const failures: string[] = [];
    await Promise.all(targets.map(async (machine) => {
      let cursor = cursorsRef.current[machine.target_id] ?? "";
      const pages: MachineWork[] = [];
      let failed = false;
      try {
        for (let read = 0; read < MAX_PAGES_PER_LOAD; read++) {
          const page = await api.superAgentWorkHistory(machine.target_id, cursor);
          if (!page) {
            cursor = "";
            break;
          }
          pages.push({ target_id: machine.target_id, target_name: machine.target_name, work: page });
          cursor = page.next ?? "";
          const fresh = (page.tickets ?? []).some((ticket) => !knownRef.current(`${machine.target_id}::${ticket.id}`));
          if (fresh || !cursor) break;
        }
      } catch (loadError) {
        failed = true;
        failures.push(loadError instanceof Error ? loadError.message : String(loadError));
      }
      if (!mounted.current) return;
      if (pages.length > 0) setLoaded((current) => [...current, ...pages]);
      // A machine that failed resumes after its last page on the next try.
      if (!failed || pages.length > 0) setCursors((current) => ({ ...current, [machine.target_id]: cursor || null }));
    }));
    if (!mounted.current) return;
    setError(failures.join("; "));
    setLoading(false);
  }, [machines]);

  return { loaded, loading, error, started, done, loadMore };
}
