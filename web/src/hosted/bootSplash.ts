import { useEffect } from "react";

// The hosted page's loading screen is painted by index.html itself (#boot-
// splash), so it covers the page from the first frame, before the script has
// loaded. It is one element from start to finish: React never re-renders it,
// it only says when to fade it out, so nothing jumps or restarts.
//
// Anything still loading holds the splash; it fades out once nothing does.
// The sign-in check holds it, then the Console holds it until it knows who
// is signed in, so the person sees the splash and then the finished page,
// not a half-loaded Console in between.

const SPLASH_ID = "boot-splash";
// Set while this browser is signed in to the hosted Console. index.html reads
// it to paint the splash in the Console's theme instead of the homepage's.
export const HOSTED_CONSOLE_KEY = "agentmux:hosted-console";

let holds = 0;
let pending = 0;
// Once faded out it stays gone: later loading (another page of the Console)
// shows its own placeholder, never the splash again.
let finished = false;

function splash(): HTMLElement | null {
  return typeof document === "undefined" ? null : document.getElementById(SPLASH_ID);
}

function settle() {
  pending = 0;
  if (finished || holds > 0) return;
  finished = true;
  const element = splash();
  if (!element) return;
  element.classList.add("is-done");
  // Out of the way once faded, for screen readers and the element inspector.
  window.setTimeout(() => element.remove(), 400);
}

// One holder hands over to the next within the same React commit (the sign-in
// check unmounts as the Console mounts), so decide on the next frame.
function schedule() {
  if (pending || typeof window === "undefined") return;
  pending = window.setTimeout(settle, 0);
}

export function holdBootSplash(): () => void {
  if (finished) return () => undefined;
  holds += 1;
  schedule();
  let released = false;
  return () => {
    if (released) return;
    released = true;
    holds -= 1;
    schedule();
  };
}

// useBootSplash holds the splash while active is true.
export function useBootSplash(active: boolean) {
  useEffect(() => (active ? holdBootSplash() : undefined), [active]);
}

// rememberHostedConsole notes whether this browser is signed in to the hosted
// Console, for the next page load's splash.
export function rememberHostedConsole(signedIn: boolean) {
  try {
    if (signedIn) localStorage.setItem(HOSTED_CONSOLE_KEY, "1");
    else localStorage.removeItem(HOSTED_CONSOLE_KEY);
  } catch {
    // Storage can be off (private mode); the splash then uses the dark look.
  }
}

// Only for tests: start over as on a fresh page load.
export function resetBootSplashForTest() {
  holds = 0;
  finished = false;
  if (pending) window.clearTimeout(pending);
  pending = 0;
}
