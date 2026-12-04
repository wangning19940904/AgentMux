import { expect, it } from "vitest";
import { DOWNLOADS, visitorPlatform } from "./downloads";

const device = (userAgent: string, maxTouchPoints = 0) => ({ userAgent, maxTouchPoints });

it("tells the visitor's platform apart, including an iPad asking for the desktop page", () => {
  expect(visitorPlatform(device("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15"))).toBe("mac");
  expect(visitorPlatform(device("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15", 5))).toBe("ios");
  expect(visitorPlatform(device("Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) Mobile/15E148"))).toBe("ios");
  expect(visitorPlatform(device("Mozilla/5.0 (Linux; Android 15; 24031PN0DC) Chrome/131.0 Mobile Safari/537.36", 5))).toBe("android");
  expect(visitorPlatform(device("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0"))).toBe("other");
});

it("links macOS to the latest release and Android to the release that carries its APK", () => {
  expect(DOWNLOADS.macArm64).toMatch(/\/releases\/latest\/download\/agentmux-desktop_darwin_arm64\.zip$/);
  expect(DOWNLOADS.macAmd64).toMatch(/\/releases\/latest\/download\/agentmux-desktop_darwin_amd64\.zip$/);
  expect(DOWNLOADS.android).toMatch(/\/releases\/download\/v\d+\.\d+\.\d+\/agentmux-android-[\d.]+\.apk$/);
});
