import { describe, expect, it } from "vitest";
import { defaultPhoneLanguage, maskPhone, phoneCallAnswered, phoneCallLive } from "./phoneCalls";
import type { PhoneCall } from "./phoneCalls";

function call(overrides: Partial<PhoneCall>): PhoneCall {
  return {
    id: "pc_1", provider: "callpilot", status: "ended", transcript: [], created_at: "2026-11-30T05:00:00Z", updated_at: "2026-11-30T05:00:00Z",
    request: { name: "王", target_phone: "+8613800001234", language: "zh", objective: "o", background: "b", strategy: "s", user_profile: "u", constraints: "c" },
    ...overrides,
  };
}

describe("phone call helpers", () => {
  it("masks the middle of long numbers only", () => {
    expect(maskPhone("+8613800001234")).toBe("+86 138****1234");
    expect(maskPhone("13800001234")).toBe("138****1234");
    expect(maskPhone("10086")).toBe("10086");
  });

  it("picks the call language from the country code", () => {
    expect(defaultPhoneLanguage("+1 202 555 0123")).toBe("en");
    expect(defaultPhoneLanguage("+86 138 0000 0000")).toBe("zh");
    expect(defaultPhoneLanguage("010-12345678")).toBe("zh");
  });

  it("tells live calls and answered calls apart", () => {
    expect(phoneCallLive(call({ status: "dialing" }))).toBe(true);
    expect(phoneCallLive(call({ status: "unknown" }))).toBe(false);
    expect(phoneCallAnswered(call({ transcript: [{ type: "text", role: "ai", content: "您好" }] }))).toBe(false);
    expect(phoneCallAnswered(call({ transcript: [{ type: "text", role: "remote", content: "喂" }] }))).toBe(true);
    expect(phoneCallAnswered(call({ transcript: null }))).toBe(false);
  });
});
