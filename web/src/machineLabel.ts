import { isHostedDesktop } from "./api/desktop";
import { isHostedPage } from "./hosted/hostedRoute";

// hubElsewhere: the Console is not on the hub's machine (Online mode in the
// desktop app, or the hosted page in a browser). The server it talks to,
// target "local", is then the hub server, not this computer.
export function hubElsewhere(): boolean {
  return isHostedDesktop() || isHostedPage();
}

// localMachineLabel names target "local": "This machine" where the Console
// runs on it, "AgentMux Hub" where it is a server elsewhere.
export function localMachineLabel(t: (key: string) => string): string {
  return t(hubElsewhere() ? "remote.hubCardName" : "remote.localMachine");
}
