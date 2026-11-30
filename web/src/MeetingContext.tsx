import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { api, phoneCallApi, streamMeetingEvents } from "./api";
import type { MeetingOverview, MeetingStreamEvent, PhoneCall, PhoneCallProviderStatus } from "./api";

const EMPTY_OVERVIEW: MeetingOverview = { channels: [], invitations: [], meetings: [] };

type MeetingState = {
  overview: MeetingOverview;
  lastEvent: MeetingStreamEvent | null;
  refresh: (silent?: boolean) => Promise<void>;
  error: string;
  // Phone calls of this Console's machine, newest first, and the providers
  // that place them. Both stay empty where the endpoint is unavailable.
  calls: PhoneCall[];
  callProviders: PhoneCallProviderStatus[];
  callsError: string;
  refreshCalls: () => Promise<void>;
  upsertCall: (call: PhoneCall) => void;
};

const MeetingContext = createContext<MeetingState | null>(null);

function mergeCall(calls: PhoneCall[], call: PhoneCall) {
  const index = calls.findIndex((item) => item.id === call.id);
  if (index >= 0) {
    // Events can arrive out of order with a refresh; keep the newer one.
    if (new Date(calls[index].updated_at).getTime() > new Date(call.updated_at).getTime()) return calls;
    const next = calls.slice();
    next[index] = call;
    return next;
  }
  return [call, ...calls].sort((left, right) => new Date(right.created_at).getTime() - new Date(left.created_at).getTime());
}

// enabled is false where meetings are out of reach, such as for a member
// account, so nothing polls an endpoint that refuses the caller.
export function MeetingProvider({ children, enabled = true }: { children: ReactNode; enabled?: boolean }) {
  const [overview, setOverview] = useState<MeetingOverview>(EMPTY_OVERVIEW);
  const [lastEvent, setLastEvent] = useState<MeetingStreamEvent | null>(null);
  const [error, setError] = useState("");
  const [scopeVersion, setScopeVersion] = useState(0);
  const [calls, setCalls] = useState<PhoneCall[]>([]);
  const [callProviders, setCallProviders] = useState<PhoneCallProviderStatus[]>([]);
  const [callsError, setCallsError] = useState("");

  useEffect(() => {
    const changed = () => setScopeVersion((version) => version + 1);
    window.addEventListener("agentmux:machine-scope-changed", changed);
    return () => window.removeEventListener("agentmux:machine-scope-changed", changed);
  }, []);

  const refresh = useCallback(async (silent = true) => {
    try {
      const result = await api.meetingOverview();
      setOverview({ ...result, channels: result.channels ?? [], invitations: result.invitations ?? [], meetings: result.meetings ?? [] });
      if (!silent) setError("");
    } catch (reason) {
      if (!silent) setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, []);

  const refreshCalls = useCallback(async () => {
    try {
      const result = await phoneCallApi.overview();
      setCalls(result.calls ?? []);
      setCallProviders(result.providers ?? []);
      setCallsError("");
    } catch (reason) {
      setCallsError(reason instanceof Error ? reason.message : String(reason));
    }
  }, []);

  const upsertCall = useCallback((call: PhoneCall) => setCalls((current) => mergeCall(current, call)), []);

  useEffect(() => {
    if (!enabled) {
      setOverview(EMPTY_OVERVIEW);
      setCalls([]);
      setCallProviders([]);
      return;
    }
    let active = true;
    const controller = new AbortController();
    let reconnectTimer = 0;
    let reconnectDelay = 1_500;
    void refresh();
    void refreshCalls();
    const stream = async () => {
      while (active) {
        const connectedAt = Date.now();
        try {
          await streamMeetingEvents(controller.signal, (name, payload) => {
            if (!active) return;
            if (name === "call.changed") {
              if (payload.call) upsertCall(payload.call);
              return;
            }
            if (name !== "ready") setLastEvent({ ...payload, type: name });
            if (name === "meeting.changed") void refresh();
            // A reconnect may have missed call updates.
            if (name === "ready") void refreshCalls();
          });
        } catch {
          if (!active || controller.signal.aborted) return;
        }
        if (Date.now() - connectedAt >= 15_000) reconnectDelay = 1_500;
        await new Promise<void>((resolve) => { reconnectTimer = window.setTimeout(resolve, reconnectDelay); });
        reconnectDelay = Math.min(reconnectDelay * 2, 30_000);
      }
    };
    void stream();
    return () => { active = false; controller.abort(); window.clearTimeout(reconnectTimer); };
  }, [enabled, refresh, refreshCalls, upsertCall, scopeVersion]);

  const value = useMemo(
    () => ({ overview, lastEvent, refresh, error, calls, callProviders, callsError, refreshCalls, upsertCall }),
    [overview, lastEvent, refresh, error, calls, callProviders, callsError, refreshCalls, upsertCall],
  );
  return <MeetingContext.Provider value={value}>{children}</MeetingContext.Provider>;
}

export function useMeetings() {
  const state = useContext(MeetingContext);
  if (!state) throw new Error("useMeetings must be used inside MeetingProvider");
  return state;
}
