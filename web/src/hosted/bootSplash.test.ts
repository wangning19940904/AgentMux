// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { holdBootSplash, resetBootSplashForTest } from "./bootSplash";

beforeEach(() => {
  vi.useFakeTimers();
  resetBootSplashForTest();
  document.body.innerHTML = '<div id="boot-splash"></div>';
});

afterEach(() => {
  vi.useRealTimers();
  document.body.innerHTML = "";
});

const splash = () => document.getElementById("boot-splash");

it("stays up while anything holds it and fades out once nothing does", () => {
  const element = splash()!;
  const signInCheck = holdBootSplash();
  vi.advanceTimersByTime(1);
  expect(element.classList.contains("is-done")).toBe(false);

  // The sign-in check hands over to the Console in one commit: no fade between.
  signInCheck();
  const consoleIdentity = holdBootSplash();
  vi.advanceTimersByTime(1);
  expect(element.classList.contains("is-done")).toBe(false);

  consoleIdentity();
  consoleIdentity();
  vi.advanceTimersByTime(1);
  expect(element.classList.contains("is-done")).toBe(true);
  vi.advanceTimersByTime(500);
  expect(splash()).toBeNull();
});

it("never comes back once it has faded out", () => {
  holdBootSplash()();
  vi.runAllTimers();
  document.body.innerHTML = '<div id="boot-splash"></div>';
  const later = holdBootSplash();
  vi.runAllTimers();
  expect(splash()!.classList.contains("is-done")).toBe(false);
  later();
  vi.runAllTimers();
  expect(splash()!.classList.contains("is-done")).toBe(false);
});
