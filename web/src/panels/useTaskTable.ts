import { useEffect, useRef, useState } from "react";
import { api, type SuperAgentTaskRow } from "../api";

// HistoryRow is a finished task in the table, with the machine it is on.
export type HistoryRow = SuperAgentTaskRow & { target_id: string; target_name: string };

type Machine = { target_id: string; target_name?: string };

// How long typing settles before the table asks again.
const QUERY_DELAY_MS = 300;

// useTaskTable asks each machine for the finished tasks one page of the
// table shows. One machine answers with that page itself. Across machines,
// each answers with its newest tasks up to the end of the page, and the
// newest of all of them make the page. agent, when set, is an agent key
// (machine::agent) and only that machine is asked. A change of refresh asks
// again, keeping the rows shown until the answer comes.
export function useTaskTable(machines: Machine[], page: number, size: number, query: string, agent: string, refresh: string) {
  const [rows, setRows] = useState<HistoryRow[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  // Machines on a build that cannot list finished tasks.
  const [unsupported, setUnsupported] = useState<string[]>([]);
  const [settled, setSettled] = useState(query);
  const requests = useRef(0);

  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(query.trim()), QUERY_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [query]);

  const [agentTarget, agentID] = agent ? [agent.slice(0, agent.indexOf("::")), agent.slice(agent.indexOf("::") + 2)] : ["", ""];
  const targets = machines.filter((machine) => !agentTarget || machine.target_id === agentTarget);
  const targetKey = targets.map((machine) => `${machine.target_id}\t${machine.target_name ?? ""}`).join("\n");

  useEffect(() => {
    if (targets.length === 0) return;
    const request = ++requests.current;
    const single = targets.length === 1;
    const offset = single ? (page - 1) * size : 0;
    const limit = single ? size : page * size;
    setLoading(true);
    void (async () => {
      const failures: string[] = [];
      const old: string[] = [];
      const answers = await Promise.all(targets.map(async (machine) => {
        try {
          const answer = await api.superAgentTaskPage(machine.target_id, { offset, limit, q: settled, agent: agentID || undefined });
          if (!answer) old.push(machine.target_name || machine.target_id);
          return { machine, answer };
        } catch (loadError) {
          failures.push(`${machine.target_name || machine.target_id}: ${loadError instanceof Error ? loadError.message : String(loadError)}`);
          return { machine, answer: null };
        }
      }));
      if (request !== requests.current) return;
      const merged = answers.flatMap(({ machine, answer }) => (answer?.tasks ?? []).map((row) => ({ ...row, target_id: machine.target_id, target_name: machine.target_name ?? "" })));
      merged.sort((a, b) => Date.parse(b.started_at) - Date.parse(a.started_at) || a.target_id.localeCompare(b.target_id) || a.key.localeCompare(b.key));
      setRows(single ? merged : merged.slice((page - 1) * size, page * size));
      setTotal(answers.reduce((sum, { answer }) => sum + (answer?.total ?? 0), 0));
      setUnsupported(old);
      setError(failures.join("; "));
      setLoading(false);
      setLoaded(true);
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [targetKey, page, size, settled, agentID, refresh]);

  return { rows, total, loading, loaded, error, unsupported };
}
