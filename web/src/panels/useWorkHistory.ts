import { useCallback, useEffect, useRef, useState } from "react";
import { activeMachineScope, api, type MachineWork } from "../api";

// How many finished Tickets one request reads; the history is read to its
// end in the background, so the table can say how many pages there are.
const HISTORY_PAGE = 100;

type Machine = { target_id: string; target_name?: string };

// What was read of each machine's history, kept for the machine scope so
// coming back to the page does not read it all again. Tasks that finish
// later reach the page with the work in hand.
type HistoryState = {
  scope: string;
  loaded: MachineWork[];
  // Each machine's next page: absent before the first, null after the last.
  cursors: Record<string, string | null>;
};
let kept: HistoryState | null = null;

// forgetWorkHistory drops what was read, so the next page reads it afresh.
export function forgetWorkHistory() {
  kept = null;
}

// useWorkHistory reads the finished work of each machine whose work in hand
// loaded, page after page until its end, and passes each page on as it
// arrives. A machine that fails keeps its place; retry resumes there.
export function useWorkHistory(machines: Machine[]) {
  const [scope] = useState(activeMachineScope);
  const [state, setState] = useState<HistoryState>(() => (kept?.scope === scope ? kept : { scope, loaded: [], cursors: {} }));
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(true);
  const reading = useRef(new Set<string>());
  const cursors = useRef(state.cursors);
  cursors.current = state.cursors;

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  useEffect(() => { kept = state; }, [state]);

  const read = useCallback(async (targets: Machine[]) => {
    const fresh = targets.filter((machine) => cursors.current[machine.target_id] !== null && !reading.current.has(machine.target_id));
    if (fresh.length === 0) return;
    fresh.forEach((machine) => reading.current.add(machine.target_id));
    setLoading(true);
    setError("");
    const failures: string[] = [];
    await Promise.all(fresh.map(async (machine) => {
      let cursor = cursors.current[machine.target_id] ?? "";
      try {
        while (mounted.current) {
          const page = await api.superAgentWorkHistory(machine.target_id, cursor, HISTORY_PAGE);
          const next = page?.next || null;
          if (!mounted.current) break;
          setState((current) => ({
            ...current,
            loaded: page ? [...current.loaded, { target_id: machine.target_id, target_name: machine.target_name, work: page }] : current.loaded,
            cursors: { ...current.cursors, [machine.target_id]: next },
          }));
          if (!next) break;
          cursor = next;
        }
      } catch (loadError) {
        failures.push(loadError instanceof Error ? loadError.message : String(loadError));
      } finally {
        reading.current.delete(machine.target_id);
      }
    }));
    if (!mounted.current) return;
    setError(failures.join("; "));
    setLoading(reading.current.size > 0);
  }, []);

  // A machine is read as soon as its work in hand loads.
  const targets = machines.map((machine) => machine.target_id).join("\n");
  useEffect(() => {
    void read(machines);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [targets, read]);

  const done = machines.length > 0 && machines.every((machine) => state.cursors[machine.target_id] === null);
  return { loaded: state.loaded, loading, error, done, retry: () => void read(machines) };
}
