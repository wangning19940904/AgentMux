// Where the homepage's download buttons point.
//
// The macOS builds are published with every release by the release workflow,
// so their links follow the latest release. The Android app is built and
// attached by hand (RELEASING.md), so its link names the release that has it;
// a later release without an APK would otherwise turn "latest" into a 404.
const RELEASES = "https://github.com/wangning19940904/AgentMux/releases";

export const DOWNLOADS = {
  macArm64: `${RELEASES}/latest/download/agentmux-desktop_darwin_arm64.zip`,
  macAmd64: `${RELEASES}/latest/download/agentmux-desktop_darwin_amd64.zip`,
  android: `${RELEASES}/download/v0.1.15/agentmux-android-0.2.0.apk`,
  releases: RELEASES,
} as const;

export type VisitorPlatform = "mac" | "android" | "ios" | "other";

// visitorPlatform guesses the visitor's device so its card can say "this
// device". iPadOS asks for desktop pages and reports itself as a Mac, so a
// touch screen is what tells it apart.
export function visitorPlatform(nav: Pick<Navigator, "userAgent" | "maxTouchPoints"> = navigator): VisitorPlatform {
  const agent = nav.userAgent;
  if (/Android/i.test(agent)) return "android";
  if (/iPhone|iPad|iPod/i.test(agent)) return "ios";
  if (/Macintosh|Mac OS X/i.test(agent)) return (nav.maxTouchPoints ?? 0) > 1 ? "ios" : "mac";
  return "other";
}
