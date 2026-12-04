import { useCallback, useEffect, useState } from "react";

// A hub that hosts its Console for people elsewhere ([hub] console = true)
// marks the page it serves on <html> (server/web.go). Such a page greets
// people who are not signed in with its own homepage and sign-in page; the
// Console itself is the same as anywhere else.
export function isHostedPage(root: HTMLElement = document.documentElement): boolean {
  return root.dataset.hosted === "true";
}

// The pages a hosted Console shows before sign-in. The Console's own routes
// live in the hash, so these paths never collide with them.
export type HostedRoute = "home" | "sign-in" | "sign-up";

const PATHS: Record<HostedRoute, string> = { home: "/", "sign-in": "/sign-in", "sign-up": "/sign-up" };

export function hostedRoute(pathname: string): HostedRoute {
  const path = pathname.replace(/\/+$/, "") || "/";
  if (path === PATHS["sign-in"]) return "sign-in";
  if (path === PATHS["sign-up"]) return "sign-up";
  return "home";
}

export function hostedPath(route: HostedRoute): string {
  return PATHS[route];
}

// useHostedRoute follows the address bar: navigate pushes a new entry, so
// the browser's back button returns to the homepage.
export function useHostedRoute(): [HostedRoute, (next: HostedRoute) => void] {
  const [route, setRoute] = useState<HostedRoute>(() => hostedRoute(window.location.pathname));

  useEffect(() => {
    const onPop = () => setRoute(hostedRoute(window.location.pathname));
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const navigate = useCallback((next: HostedRoute) => {
    if (hostedRoute(window.location.pathname) !== next) {
      window.history.pushState(window.history.state, "", hostedPath(next));
    }
    setRoute(next);
    window.scrollTo({ top: 0 });
  }, []);

  return [route, navigate];
}

// leaveHostedPath puts a signed-in Console back at "/", so a reload of
// /sign-in after signing in does not keep that address.
export function leaveHostedPath() {
  if (hostedRoute(window.location.pathname) === "home") return;
  window.history.replaceState(window.history.state, "", "/" + window.location.search + window.location.hash);
}
