// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { hashSubview } from "./PageTabs";

const VIEWS = ["running", "sessions"] as const;

describe("page tab routes", () => {
  afterEach(() => {
    window.location.hash = "";
  });

  it("opens the first tab on the page's plain route", () => {
    window.location.hash = "#work";
    expect(hashSubview("work", VIEWS)).toBe("running");
    window.location.hash = "#work?agent=sa_1";
    expect(hashSubview("work", VIEWS)).toBe("running");
  });

  it("opens the tab named in the route", () => {
    window.location.hash = "#work/sessions";
    expect(hashSubview("work", VIEWS)).toBe("sessions");
    window.location.hash = "#work/sessions?agent=sa_1";
    expect(hashSubview("work", VIEWS)).toBe("sessions");
  });

  it("ignores unknown tabs and other pages' routes", () => {
    window.location.hash = "#work/unknown";
    expect(hashSubview("work", VIEWS)).toBe("running");
    window.location.hash = "#health/sessions";
    expect(hashSubview("work", VIEWS)).toBe("running");
  });
});
