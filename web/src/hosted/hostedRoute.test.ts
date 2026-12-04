// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { hostedPath, hostedRoute, isHostedPage } from "./hostedRoute";

describe("hosted pages", () => {
  it("reads the hub's mark on <html>", () => {
    const root = document.createElement("html");
    expect(isHostedPage(root)).toBe(false);
    root.dataset.hosted = "true";
    expect(isHostedPage(root)).toBe(true);
  });

  it("maps paths to pages and back", () => {
    expect(hostedRoute("/")).toBe("home");
    expect(hostedRoute("/sign-in")).toBe("sign-in");
    expect(hostedRoute("/sign-in/")).toBe("sign-in");
    expect(hostedRoute("/sign-up")).toBe("sign-up");
    expect(hostedRoute("/anything-else")).toBe("home");
    for (const route of ["home", "sign-in", "sign-up"] as const) {
      expect(hostedRoute(hostedPath(route))).toBe(route);
    }
  });
});
