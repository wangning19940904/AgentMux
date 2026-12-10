// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { en } from "./i18n/en";
import { localMachineLabel } from "./machineLabel";

const t = (key: string) => en[key as keyof typeof en] ?? key;

describe("localMachineLabel", () => {
  afterEach(() => { delete document.documentElement.dataset.hosted; });

  it("calls target local this machine where the Console runs on it", () => {
    expect(localMachineLabel(t)).toBe("This machine");
  });

  it("calls it the hub where the Console is a server elsewhere", () => {
    document.documentElement.dataset.hosted = "true";
    expect(localMachineLabel(t)).toBe("AgentMux Hub");
  });
});
