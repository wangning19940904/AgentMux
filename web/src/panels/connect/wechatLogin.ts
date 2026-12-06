import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../api";
import type { Channel, WeChatSetupPollResponse } from "../../api";
import { sleep } from "./connectShared";

const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);

export type WeChatLoginPhase =
  | "idle"
  | "loading"
  | "scanning"
  | "scanned"
  | "need_pin"
  | "saving"
  | "completed"
  | "expired"
  | "already_bound"
  | "error";

export type WeChatLogin = {
  phase: WeChatLoginPhase;
  qrUrl: string;
  error: string;
  // pinRejected is set when WeChat asked for the PIN again after one was sent.
  pinRejected: boolean;
  start: () => void;
  submitPin: (pin: string) => void;
  reset: () => void;
};

// The plugin this mirrors fetches a fresh QR code up to three times before
// giving up on an expired login.
const MAX_QR_REFRESHES = 3;

// useWeChatLogin runs WeChat's QR login: the person who will own the bot scans
// with WeChat and confirms, sometimes typing a PIN shown on the phone, and
// onCompleted receives the bot credentials. Polling stops on unmount.
export function useWeChatLogin(onCompleted: (result: WeChatSetupPollResponse) => Promise<void>, fallbackError: string): WeChatLogin {
  const [state, setState] = useState<{ phase: WeChatLoginPhase; qrUrl: string; error: string; pinRejected: boolean }>({
    phase: "idle", qrUrl: "", error: "", pinRejected: false,
  });
  const run = useRef({ id: 0, qrcode: "", pollBase: "", pin: "", refreshes: 0 });
  const completed = useRef(onCompleted);
  completed.current = onCompleted;

  useEffect(() => () => { run.current.id += 1; }, []);

  const poll = useCallback(async (id: number) => {
    const live = () => run.current.id === id;
    const fail = (error: string) => setState((current) => ({ ...current, phase: "error", error: error || fallbackError }));
    try {
      while (live()) {
        const sentPin = run.current.pin;
        const res = await api.pollWeChatSetup(run.current.qrcode, run.current.pollBase, sentPin);
        if (!live()) return;
        if (res.poll_base_url) run.current.pollBase = res.poll_base_url;
        switch (res.status) {
          case "completed":
            setState((current) => ({ ...current, phase: "saving", error: "" }));
            await completed.current(res);
            if (live()) setState((current) => ({ ...current, phase: "completed", error: "" }));
            return;
          case "scanned":
            // A scan after a PIN means the PIN was accepted.
            run.current.pin = "";
            setState((current) => ({ ...current, phase: "scanned", pinRejected: false }));
            break;
          case "need_verify_code":
            run.current.pin = "";
            setState((current) => ({ ...current, phase: "need_pin", pinRejected: sentPin !== "" }));
            return; // resumes when submitPin is called
          case "verify_code_blocked":
          case "expired":
            if (run.current.refreshes >= MAX_QR_REFRESHES) {
              setState((current) => ({ ...current, phase: "expired" }));
              return;
            }
            await refresh(id);
            break;
          case "already_bound":
            setState((current) => ({ ...current, phase: "already_bound" }));
            return;
          case "error":
            fail(res.error ?? "");
            return;
        }
        await sleep(1000);
      }
    } catch (error) {
      if (live()) fail(errorText(error));
    }
  }, [fallbackError]);

  const refresh = async (id: number) => {
    const qr = await api.beginWeChatSetup();
    if (run.current.id !== id) return;
    run.current = { ...run.current, qrcode: qr.qrcode, pollBase: "", pin: "", refreshes: run.current.refreshes + 1 };
    setState({ phase: "scanning", qrUrl: qr.qr_url, error: "", pinRejected: false });
  };

  const start = useCallback(() => {
    const id = run.current.id + 1;
    run.current = { id, qrcode: "", pollBase: "", pin: "", refreshes: 0 };
    setState({ phase: "loading", qrUrl: "", error: "", pinRejected: false });
    void (async () => {
      try {
        await refresh(id);
        if (run.current.id === id) await poll(id);
      } catch (error) {
        if (run.current.id === id) setState({ phase: "error", qrUrl: "", error: errorText(error), pinRejected: false });
      }
    })();
  }, [poll]);

  const submitPin = useCallback((pin: string) => {
    const digits = pin.trim();
    if (!digits) return;
    run.current.pin = digits;
    setState((current) => ({ ...current, phase: "scanned" }));
    void poll(run.current.id);
  }, [poll]);

  const reset = useCallback(() => {
    run.current.id += 1;
    setState({ phase: "idle", qrUrl: "", error: "", pinRejected: false });
  }, []);

  return { ...state, start, submitPin, reset };
}

// completeWeChatDraft stores a finished login on the channel being edited.
export function completeWeChatDraft(draft: Partial<Channel>, res: WeChatSetupPollResponse): Partial<Channel> {
  return {
    ...draft,
    name: (draft.name ?? "").trim() || "WeChat Bot",
    type: "wechat",
    enabled: draft.enabled ?? true,
    config: {
      ...(draft.config ?? {}),
      bot_token: res.bot_token ?? "",
      base_url: res.base_url ?? "",
      account_id: res.account_id ?? "",
      owner_user_id: res.owner_user_id ?? "",
    },
  };
}
