import { SlidingSelection } from "../components/SlidingSelection";
import { Drawer, HeaderActions } from "../components/ui";
import {
  CheckCircle2,
  Fingerprint,
  Copy,
  KeyRound,
  Laptop,
  Link2,
  Pencil,
  Plus,
  RefreshCw,
  Save,
  Server,
  ShieldAlert,
  ShieldCheck,
  Smartphone,
  Trash2,
  WifiOff,
  X,
} from "lucide-react";
import { FormEvent, useEffect, useRef, useState } from "react";
import {
  type Account,
  activeRemoteID,
  setActiveMachineScope,
  api,
  DevicePairingCode,
  DiscoveredRemoteHost,
  FleetView,
  type HubBackupView,
  type HubFrontView,
  type HubReplicationInfo,
  notifyRemoteHostsChanged,
  type PairedDevice,
  RemoteConnectionError,
  RemoteHost,
} from "../api";
import { useI18n } from "../i18n";
import { PhoneAppLink } from "../pwa/PhoneAppLink";
import { PhoneDevices } from "./PhoneDevices";
import { accountLabel } from "../signIn";
import { DeleteRemoteHostDialog } from "./DeleteRemoteHostDialog";
import {
  fleetOnlyMachines,
  isRemoteUpdateAvailable,
  linkPresence,
  remoteUpdateCandidates,
  type RemoteHostSnapshot,
} from "./remoteHostModel";
import { confirmAction } from "../components/ConfirmDialog";
import { canSetUpFromThisComputer, listLocalSSHHosts, setUpSSHHostFromThisComputer } from "../api/desktop";
import { hubElsewhere as isHubElsewhere, localMachineLabel } from "../machineLabel";
import { HubTopology } from "./HubTopology";
import { buildHubTopology } from "./hubTopologyModel";

type RemoteForm = {
  id?: string;
  name: string;
  host: string;
  port: number;
  user: string;
  key_path: string;
  remote_addr: string;
  api_token: string;
  api_token_set?: boolean;
  clear_api_token: boolean;
};

const emptyForm = (): RemoteForm => ({
  name: "",
  host: "",
  port: 22,
  user: "",
  key_path: "",
  remote_addr: "127.0.0.1:8765",
  api_token: "",
  clear_api_token: false,
});

// The paired device behind a machine entry: the entry itself when the
// machine links to this hub, or its link path when the machine is listed
// under another entry, such as SSH.
function pairedDeviceID(host: RemoteHost): string | undefined {
  if (host.kind === "link") return host.id;
  return host.paths?.find((path) => (path.via === "link" || path.via === "passive") && path.host_id)?.host_id;
}

// Devices lists every machine this one reaches and connects new ones: a
// phone through the hub link it scans, a server over SSH or by pairing.
export function RemoteHostsPanel({ addRequest = 0 }: { addRequest?: number }) {
  const { t } = useI18n();
  const [hosts, setHosts] = useState<RemoteHost[]>([]);
  const [discoveredHosts, setDiscoveredHosts] = useState<DiscoveredRemoteHost[]>([]);
  const [form, setForm] = useState<RemoteForm | null>(null);
  const [replacementHost, setReplacementHost] = useState<RemoteHost | null>(null);
  const [importAddr, setImportAddr] = useState("");
  const [hostDialogOpen, setHostDialogOpen] = useState(false);
  const [loading, setLoading] = useState(true);
  const [discoveryLoading, setDiscoveryLoading] = useState(false);
  const [syncingSSHConfig, setSyncingSSHConfig] = useState(false);
  const [discoveryError, setDiscoveryError] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [deleteCandidate, setDeleteCandidate] = useState<RemoteHost | null>(null);
  const [phoneOpen, setPhoneOpen] = useState(false);
  // Paired devices and the accounts that may own them, known only to an
  // administrator where accounts are on.
  const [owners, setOwners] = useState<{ devices: PairedDevice[]; accounts: Account[] } | null>(null);
  const [assigningID, setAssigningID] = useState("");
  const [pairingOpen, setPairingOpen] = useState(false);
  const [pairingName, setPairingName] = useState("");
  const [pairing, setPairing] = useState<DevicePairingCode | null>(null);
  const [pairingBusy, setPairingBusy] = useState(false);
  const [pairingError, setPairingError] = useState("");
  const [passiveInvite, setPassiveInvite] = useState("");
  const [passiveBusy, setPassiveBusy] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const deleteInFlight = useRef(false);
  const [updatingID, setUpdatingID] = useState("");
  const [updatingAll, setUpdatingAll] = useState(false);
  const [importingName, setImportingName] = useState("");
  const [localVersion, setLocalVersion] = useState("");
  // This machine, listed first: its name and its part as a hub ("hub",
  // "standby", or "" when it does not serve as one).
  const [localMachine, setLocalMachine] = useState<{ name: string; role: "" | "hub" | "standby" } | null>(null);
  // The full answer of /hub/replication, which the Hub diagram reads.
  const [replication, setReplication] = useState<HubReplicationInfo | null>(null);
  // The machines as a list, or as a diagram of how messages move between
  // the primary Hub, its standby and the machines reporting to it.
  const [view, setView] = useState<"list" | "diagram">("list");
  // The Console is not on the hub's machine (Online mode, or the hosted page
  // in a browser): SSH discovery reads the hub machine's ~/.ssh/config and
  // the hub connects with that machine's keys, not this computer's.
  const hubElsewhere = isHubElsewhere();
  // The desktop app on a server-hosted hub can also set a host up from this
  // computer's ~/.ssh/config, with this computer's keys: it installs or
  // checks AgentMux there once and pairs it, and the host then connects to
  // the hub by itself.
  const localSetupAvailable = canSetUpFromThisComputer();
  const [discoverySource, setDiscoverySource] = useState<"hub" | "local">("hub");
  const [localHosts, setLocalHosts] = useState<DiscoveredRemoteHost[]>([]);
  const [localLoading, setLocalLoading] = useState(false);
  const [localError, setLocalError] = useState("");
  const [pendingLocalFingerprints, setPendingLocalFingerprints] = useState<Record<string, string>>({});
  // Machines that belong to another hub, by alias: that hub's address.
  const [localOtherHubs, setLocalOtherHubs] = useState<Record<string, string>>({});
  // Hosts this computer could not reach, by alias: the address it tried.
  const [localUnreachable, setLocalUnreachable] = useState<Record<string, string>>({});
  // A pairing code per alias, kept while the person confirms its host key
  // or whether to move it from another hub.
  const localPairings = useRef<Record<string, DevicePairingCode>>({});
  // Host keys confirmed in this dialog, by alias, so a later step (moving
  // the machine, trying again) does not ask for the same key twice.
  const confirmedLocalKeys = useRef<Record<string, string>>({});
  // This machine's part in a backup Hub pair (server/hub_backup.go).
  const [backup, setBackup] = useState<HubBackupView | null>(null);
  const [backupBusy, setBackupBusy] = useState("");
  // The server's front door (server/hub_front.go): one of its machines as
  // the primary Hub behind it. Only an administrator of the server sees it.
  const [front, setFront] = useState<HubFrontView | null>(null);
  const [frontBusy, setFrontBusy] = useState("");
  const frontRole = (name: "server" | "machine") =>
    front?.configured && front.door ? (front.door.active === name ? "primary" : "standby") : "";
  const hubMachineName = localMachine?.name || t("remote.hubMachine");
  const [snapshots, setSnapshots] = useState<Record<string, RemoteHostSnapshot>>({});
  // The hub's view of which machines are connected, or null before it is
  // known or where this machine has none.
  const [fleet, setFleet] = useState<FleetView | null>(null);
  const [pendingFingerprints, setPendingFingerprints] = useState<Record<string, string>>({});
  const [pendingImportFingerprints, setPendingImportFingerprints] = useState<Record<string, string>>({});
  const hostsRequestVersion = useRef(0);
  const probeVersions = useRef<Record<string, number>>({});
  const handledAddRequest = useRef(0);

  const probeHost = async (host: RemoteHost): Promise<RemoteHostSnapshot> => {
    const probeVersion = (probeVersions.current[host.id] ?? 0) + 1;
    probeVersions.current[host.id] = probeVersion;
    setSnapshots((current) => ({
      ...current,
      [host.id]: { health: host.trusted ? "checking" : "unverified" },
    }));
    try {
      const result = host.trusted
        ? await api.statusRemoteHost(host.id)
        : await api.testRemoteHost(host.id, false);
      const snapshot: RemoteHostSnapshot = {
        health: "healthy",
        version: result.status?.version,
      };
      if (probeVersions.current[host.id] === probeVersion) {
        setSnapshots((current) => ({ ...current, [host.id]: snapshot }));
        setPendingFingerprints((current) => {
          if (!current[host.id]) return current;
          const next = { ...current };
          delete next[host.id];
          return next;
        });
      }
      return snapshot;
    } catch (cause) {
      if (
        !host.trusted &&
        cause instanceof RemoteConnectionError &&
        cause.code === "host_key_untrusted" &&
        cause.fingerprint
      ) {
        const snapshot: RemoteHostSnapshot = { health: "unverified" };
        if (probeVersions.current[host.id] === probeVersion) {
          setSnapshots((current) => ({ ...current, [host.id]: snapshot }));
          setPendingFingerprints((current) => ({ ...current, [host.id]: cause.fingerprint! }));
        }
        return snapshot;
      }
      const snapshot: RemoteHostSnapshot = {
        health: host.trusted ? "error" : "unverified",
        error: cause instanceof Error ? cause.message : String(cause),
      };
      if (probeVersions.current[host.id] === probeVersion) {
        setSnapshots((current) => ({ ...current, [host.id]: snapshot }));
      }
      return snapshot;
    }
  };

  const inspectHosts = async (nextHosts: RemoteHost[]) => {
    setSnapshots((current) => ({
      ...current,
      ...Object.fromEntries(nextHosts.map((host) => [
        host.id,
        { health: host.trusted ? "checking" : "unverified" } satisfies RemoteHostSnapshot,
      ])),
    }));
    try {
      const status = await api.localStatus();
      setLocalVersion(status.version || "");
    } catch {
      setLocalVersion("");
    }
    await Promise.allSettled(nextHosts.map((host) => probeHost(host)));
  };

  const loadFleet = async () => {
    try {
      setFleet(await api.fleet());
    } catch {
      setFleet(null);
    }
  };

  const loadOwners = async () => {
    try {
      const session = await api.authSession();
      if (!session.admin || !session.accounts_enabled) {
        setOwners(null);
        return;
      }
      const [devices, accounts] = await Promise.all([api.pairedDevices(), api.accounts()]);
      setOwners({ devices, accounts });
    } catch {
      setOwners(null);
    }
  };

  const assignOwner = async (deviceID: string, accountID: string) => {
    setAssigningID(deviceID);
    setMessage("");
    setError("");
    try {
      await api.assignDeviceOwner(deviceID, accountID);
      await loadOwners();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setAssigningID("");
    }
  };

  const load = async (): Promise<RemoteHost[] | null> => {
    void loadFleet();
    void loadOwners();
    const version = ++hostsRequestVersion.current;
    setLoading(true);
    try {
      const next = await api.remoteHosts();
      if (version !== hostsRequestVersion.current) return null;
      setHosts(next);
      setSnapshots((current) => Object.fromEntries(
        next.map((host) => [host.id, current[host.id] ?? {
          health: host.trusted ? "checking" : "unverified",
        }]),
      ));
      void inspectHosts(next);
      setError("");
      return next;
    } catch (cause) {
      if (version !== hostsRequestVersion.current) return null;
      setError(cause instanceof Error ? cause.message : String(cause));
      return null;
    } finally {
      if (version === hostsRequestVersion.current) setLoading(false);
    }
  };

  const loadDiscovered = async () => {
    setDiscoveryLoading(true);
    try {
      setDiscoveredHosts(await api.discoveredRemoteHosts());
      setDiscoveryError("");
    } catch (cause) {
      setDiscoveryError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setDiscoveryLoading(false);
    }
  };

  const loadLocalHosts = async () => {
    setLocalLoading(true);
    try {
      setLocalHosts(await listLocalSSHHosts());
      setLocalError("");
    } catch (cause) {
      setLocalError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLocalLoading(false);
    }
  };

  const chooseDiscoverySource = (source: "hub" | "local") => {
    setDiscoverySource(source);
    setMessage("");
    setError("");
    if (source === "local") void loadLocalHosts();
  };

  // setUpFromHere sets a host in this computer's SSH config up for the hub:
  // a pairing code from the hub, then this computer reaches the host once,
  // checks it can reach the hub, installs or checks AgentMux and pairs it.
  const setUpFromHere = async (host: DiscoveredRemoteHost, confirmed?: string, replace = false) => {
    const alias = host.ssh_alias;
    const fingerprint = confirmed || confirmedLocalKeys.current[alias];
    const forget = (setter: typeof setPendingLocalFingerprints) => setter((current) => {
      if (!(alias in current)) return current;
      const next = { ...current };
      delete next[alias];
      return next;
    });
    setImportingName(`local:${alias}`);
    setMessage("");
    setError("");
    let finished = true;
    try {
      let pairing = localPairings.current[alias];
      if (!pairing || Date.parse(pairing.expires_at) - Date.now() < 60_000) {
        pairing = await api.createDevicePairingCode(host.name);
        localPairings.current[alias] = pairing;
      }
      const result = await setUpSSHHostFromThisComputer({
        ssh_alias: alias,
        host_key_fingerprint: fingerprint,
        join_token: pairing.join_token,
        name: host.name,
        replace: replace || undefined,
      });
      forget(setLocalUnreachable);
      if (result.unreachable) {
        finished = false;
        forget(setLocalOtherHubs);
        const address = result.unreachable;
        setLocalUnreachable((current) => ({ ...current, [alias]: address }));
        return;
      }
      if (result.confirm_host_key) {
        finished = false;
        delete confirmedLocalKeys.current[alias];
        forget(setLocalOtherHubs);
        setPendingLocalFingerprints((current) => ({ ...current, [alias]: result.host_key_fingerprint }));
        return;
      }
      // The machine answered with this key: it is trusted for this dialog.
      if (fingerprint || result.host_key_fingerprint) {
        confirmedLocalKeys.current[alias] = fingerprint || result.host_key_fingerprint;
      }
      forget(setPendingLocalFingerprints);
      if (result.other_hub_url) {
        finished = false;
        const otherHub = result.other_hub_url;
        setLocalOtherHubs((current) => ({ ...current, [alias]: otherHub }));
        return;
      }
      forget(setLocalOtherHubs);
      const name = result.name || host.name;
      setMessage(result.already_joined
        ? t("remote.setUpAlreadyJoined", { name })
        : result.installed
          ? t("remote.setUpInstalled", { name })
          : t("remote.setUpJoined", { name }));
      const next = await load();
      if (next) notifyRemoteHostsChanged(next);
    } catch (cause) {
      // Whatever was being confirmed on the row no longer applies.
      forget(setPendingLocalFingerprints);
      forget(setLocalOtherHubs);
      forget(setLocalUnreachable);
      setError(t("remote.importFailed", {
        name: host.name,
        error: cause instanceof Error ? cause.message : String(cause),
      }));
    } finally {
      if (finished) delete localPairings.current[alias];
      setImportingName("");
    }
  };

  // moveFromOtherHub has a machine of another hub leave it and join this
  // one, after the person confirms.
  const moveFromOtherHub = async (host: DiscoveredRemoteHost) => {
    const otherHub = localOtherHubs[host.ssh_alias] ?? "";
    if (!(await confirmAction(t("remote.moveHubConfirm", { name: host.name, hub: otherHub }), {
      title: t("remote.moveHub"), confirmLabel: t("remote.moveHub"), danger: true,
    }))) return;
    await setUpFromHere(host, undefined, true);
  };

  const syncSSHConfig = async () => {
    setSyncingSSHConfig(true);
    setMessage("");
    setError("");
    try {
      const result = await api.syncRemoteHostsFromSSHConfig();
      const next = await load();
      if (next) notifyRemoteHostsChanged(next);
      setMessage(t("remote.syncResult", {
        updated: result.updated,
        unchanged: result.unchanged,
        skipped: result.unmatched + result.ambiguous,
      }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSyncingSSHConfig(false);
    }
  };

  const loadBackup = async () => {
    try {
      setBackup(await api.hubBackup());
    } catch {
      setBackup(null);
    }
  };

  // The SSH entry a machine is reached through, which a backup Hub needs.
  const sshEntryID = (host: RemoteHost) =>
    host.kind === "link" ? host.paths?.find((path) => path.via === "ssh")?.host_id ?? "" : host.id;

  const startBackup = async (host: RemoteHost) => {
    const id = sshEntryID(host);
    if (!id || backupBusy) return;
    if (!(await confirmAction(t("remote.backup.useConfirm", { name: host.name }), {
      title: t("remote.backup.useTitle"), confirmLabel: t("remote.backup.use"),
    }))) return;
    setBackupBusy(id);
    setMessage("");
    setError("");
    try {
      setBackup(await api.startHubBackup(id));
      setMessage(t("remote.backup.started", { name: host.name }));
      void loadFleet();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBackupBusy("");
    }
  };

  const stopBackup = async () => {
    const name = backup?.host_name ?? "";
    if (backupBusy || !(await confirmAction(t("remote.backup.stopConfirm", { name }), {
      title: t("remote.backup.stop"), confirmLabel: t("remote.backup.stop"), danger: true,
    }))) return;
    setBackupBusy("stop");
    setMessage("");
    setError("");
    try {
      const result = await api.stopHubBackup();
      setMessage(result.warning || t("remote.backup.stopped"));
      await loadBackup();
      void loadFleet();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBackupBusy("");
    }
  };

  const loadReplication = async () => {
    try {
      const info = await api.hubReplication();
      setReplication(info);
      setLocalMachine({
        name: info.name || (hubElsewhere ? "" : localMachineLabel(t)),
        role: info.enabled && info.status?.role === "standby" ? "standby" : info.hub || info.enabled ? "hub" : "",
      });
    } catch {
      setReplication(null);
      setLocalMachine(null);
    }
  };

  const loadFront = async () => {
    try {
      setFront(await api.hubFront());
    } catch {
      setFront(null);
    }
  };

  // frontMachineName names a machine for the front door's messages.
  const frontMachineName = (id: string) =>
    id === "server" ? t("remote.hubCardName") : hosts.find((host) => host.id === id)?.name ?? (front?.machine_id === id ? front.machine_name : undefined) ?? id;

  // makePrimary makes a machine, or the server ("server"), the primary Hub.
  // The first time it sets the pair up.
  const makePrimary = async (id: string) => {
    if (frontBusy) return;
    const name = frontMachineName(id);
    const setUp = !front?.configured;
    const confirmed = id === "server"
      ? await confirmAction(t("remote.front.serverPrimaryConfirm", { name: front?.machine_name ?? "" }), {
        title: t("remote.front.serverPrimary"), confirmLabel: t("remote.front.serverPrimary"),
      })
      : await confirmAction(t("remote.front.makePrimaryConfirm", { name }), {
        title: t("remote.front.makePrimaryTitle", { name }), confirmLabel: t("remote.front.makePrimary"),
      });
    if (!confirmed) return;
    setFrontBusy(id);
    setMessage("");
    setError("");
    try {
      setFront(await api.setHubPrimary(id));
      setMessage(t(setUp ? "remote.front.setupStarted" : "remote.front.switchStarted", { name }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setFrontBusy("");
    }
  };

  const stopFront = async () => {
    const name = front?.machine_name ?? "";
    if (frontBusy || !(await confirmAction(t("remote.front.stopConfirm", { name }), {
      title: t("remote.front.stopTitle", { name }), confirmLabel: t("remote.front.stop"), danger: true,
    }))) return;
    setFrontBusy("stop");
    setMessage("");
    setError("");
    try {
      const result = await api.stopHubFront();
      setFront(result.front);
      setMessage(result.warning || t("remote.front.stopped"));
      void loadFleet();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setFrontBusy("");
    }
  };

  useEffect(() => {
    const timer = window.setInterval(() => {
      void loadFleet();
      void loadBackup();
      void loadFront();
      if (view === "diagram") void loadReplication();
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [view]);

  // While a switch runs, or the machine is still copying, follow it closely.
  const frontSettling = Boolean(front?.configured && front.door
    && (front.door.switching || front.door.active !== front.door.preferred));
  useEffect(() => {
    if (!frontSettling) return;
    const timer = window.setInterval(() => void loadFront(), 2_000);
    return () => window.clearInterval(timer);
  }, [frontSettling]);

  useEffect(() => {
    void load();
    void loadBackup();
    void loadReplication();
    void loadFront();
  }, []);

  useEffect(() => {
    if (!hostDialogOpen) return;
    const previousOverflow = document.body.style.overflow;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !importingName) {
        setHostDialogOpen(false);
        setForm(null);
        setReplacementHost(null);
      }
    };
    document.body.style.overflow = "hidden";
    window.addEventListener("keydown", closeOnEscape);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", closeOnEscape);
    };
  }, [hostDialogOpen, importingName]);

  const importDiscovered = async (host: DiscoveredRemoteHost, trustOnFirstUse = false) => {
    setImportingName(host.name);
    setMessage("");
    setError("");
    try {
      const result = await api.importRemoteHost(host, trustOnFirstUse, {
        remoteAddr: importAddr.trim() || undefined,
        existingID: replacementHost?.id,
      });
      setPendingImportFingerprints((current) => {
        const next = { ...current };
        delete next[host.name];
        return next;
      });
      if (replacementHost) {
        closeHostDialog();
        setMessage(t("remote.routeChanged", { name: result.host.name }));
      } else {
        setMessage(result.installed ? t("remote.importInstalled") : t("remote.importSucceeded"));
      }
      const next = await load();
      if (next) notifyRemoteHostsChanged(next);
    } catch (cause) {
      if (
        cause instanceof RemoteConnectionError &&
        cause.code === "host_key_untrusted" &&
        cause.fingerprint
      ) {
        setPendingImportFingerprints((current) => ({ ...current, [host.name]: cause.fingerprint! }));
      } else {
        setError(t("remote.importFailed", {
          name: host.name,
          error: cause instanceof Error ? cause.message : String(cause),
        }));
      }
    } finally {
      setImportingName("");
    }
  };

  const configuredHost = (candidate: DiscoveredRemoteHost) =>
    hosts.find(
      (host) =>
        host.host.toLowerCase() === candidate.host.toLowerCase() &&
        host.port === candidate.port &&
        host.user === candidate.user,
    );

  const edit = (host: RemoteHost) => {
    setReplacementHost(null);
    setForm({
      id: host.id,
      name: host.name,
      host: host.host,
      port: host.port,
      user: host.user,
      key_path: host.key_path ?? "",
      remote_addr: host.remote_addr || "127.0.0.1:8765",
      api_token: "",
      api_token_set: host.api_token_set,
      clear_api_token: false,
    });
    setHostDialogOpen(true);
    setMessage("");
    setError("");
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!form) return;
    setMessage("");
    setError("");
    try {
      const saved = await api.upsertRemoteHost(form);
      setSnapshots((current) => ({
        ...current,
        [saved.id]: { health: saved.trusted ? "checking" : "unverified" },
      }));
      setMessage(t("remote.savedChecking"));
      setForm(null);
      setHostDialogOpen(false);
      const next = await load();
      if (next) notifyRemoteHostsChanged(next);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const verifyHost = async (host: RemoteHost) => {
    const probeVersion = (probeVersions.current[host.id] ?? 0) + 1;
    probeVersions.current[host.id] = probeVersion;
    setSnapshots((current) => ({ ...current, [host.id]: { health: "checking" } }));
    setMessage("");
    setError("");
    try {
      const result = await api.testRemoteHost(host.id, true);
      setSnapshots((current) => ({
        ...current,
        [host.id]: { health: "healthy", version: result.status?.version },
      }));
      setPendingFingerprints((current) => {
        const next = { ...current };
        delete next[host.id];
        return next;
      });
      setMessage(result.installed ? t("remote.importInstalled") : t("remote.connectionReady"));
      const next = await load();
      if (next) notifyRemoteHostsChanged(next);
    } catch (cause) {
      const detail = cause instanceof Error ? cause.message : String(cause);
      setSnapshots((current) => ({ ...current, [host.id]: { health: "error", error: detail } }));
      setError(detail);
    }
  };

  const remove = async (host: RemoteHost) => {
    if (deleteInFlight.current) return;
    deleteInFlight.current = true;
    setDeleting(true);
    setDeleteError("");
    setMessage("");
    setError("");
    try {
      await api.deleteRemoteHost(host.id);
      if (!hosts.some((item) => item.id === host.id)) {
        // One path of a machine listed under another entry: the machine
        // stays, with one path fewer.
        setDeleteCandidate(null);
        setMessage(t("remote.pathRemoved"));
        void load();
        return;
      }
      // A list or health request started before deletion must not restore the host.
      ++hostsRequestVersion.current;
      probeVersions.current[host.id] = (probeVersions.current[host.id] ?? 0) + 1;
      const next = hosts.filter((item) => item.id !== host.id);
      setHosts(next);
      setLoading(false);
      setDeleteCandidate(null);
      setMessage(t("remote.deleted"));
      if (activeRemoteID() === host.id) setActiveMachineScope("all");
      notifyRemoteHostsChanged(next);
    } catch (cause) {
      setDeleteError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      deleteInFlight.current = false;
      setDeleting(false);
    }
  };

  const performUpdate = async (host: RemoteHost): Promise<string | null> => {
    setUpdatingID(host.id);
    setSnapshots((current) => ({
      ...current,
      [host.id]: { ...current[host.id], health: "checking" },
    }));
    try {
      const result = await api.updateRemoteHost(host.id);
      setSnapshots((current) => ({
        ...current,
        [host.id]: {
          health: "healthy",
          version: result.version || result.status?.version,
        },
      }));
      return null;
    } catch (cause) {
      const detail = cause instanceof Error ? cause.message : String(cause);
      setSnapshots((current) => ({
        ...current,
        [host.id]: { health: "error", error: detail },
      }));
      return detail;
    } finally {
      setUpdatingID("");
    }
  };

  const updateRemote = async (host: RemoteHost) => {
    setMessage("");
    setError("");
    const failure = await performUpdate(host);
    if (failure) {
      setError(failure);
      return;
    }
    setMessage(t("remote.updateMachineSucceeded", { name: host.name }));
    await inspectHosts(hosts);
  };

  const closeHostDialog = () => {
    setHostDialogOpen(false);
    setForm(null);
    setReplacementHost(null);
  };

  const openImportDialog = (existing: RemoteHost | null = null) => {
    setForm(null);
    setReplacementHost(existing);
    setImportAddr(existing?.remote_addr ?? "");
    setPendingImportFingerprints({});
    setPendingLocalFingerprints({});
    setDiscoverySource("hub");
    setMessage("");
    setError("");
    setHostDialogOpen(true);
    void loadDiscovered();
  };

  useEffect(() => {
    if (addRequest <= 0 || handledAddRequest.current === addRequest) return;
    handledAddRequest.current = addRequest;
    openImportDialog();
  }, [addRequest]);

  // Only adding a new machine can come from this computer; changing an SSH
  // route stays on the hub.
  const offerLocalSource = hubElsewhere && localSetupAvailable && !replacementHost;
  const showingLocal = offerLocalSource && discoverySource === "local";

  const updateCandidates = remoteUpdateCandidates(hosts, snapshots, localVersion);
  const editedHost = hosts.find((host) => host.id === form?.id);
  const checkingHosts = hosts.some((host) => snapshots[host.id]?.health === "checking");
  const updateCheckUnavailable = hosts.some((host) =>
    !host.trusted || snapshots[host.id]?.health === "error" || !snapshots[host.id]?.version,
  );

  const updateAll = async () => {
    const candidates = remoteUpdateCandidates(hosts, snapshots, localVersion);
    if (candidates.length === 0) return;
    const names = candidates.map((host) => host.name).join("\n");
    if (!(await confirmAction(t("remote.updateAllConfirm", { count: candidates.length, names })))) return;

    setUpdatingAll(true);
    setMessage("");
    setError("");
    const failures: string[] = [];
    let succeeded = 0;
    for (const host of candidates) {
      const failure = await performUpdate(host);
      if (failure) failures.push(host.name);
      else succeeded += 1;
    }
    await inspectHosts(hosts);
    if (failures.length > 0) {
      setError(t("remote.updateAllPartial", {
        succeeded,
        failed: failures.length,
        names: failures.join(", "),
      }));
    } else {
      setMessage(t("remote.updateAllSucceeded", { count: succeeded }));
    }
    setUpdatingAll(false);
  };

  const createPairingCode = async () => {
    setPairingBusy(true);
    setPairingError("");
    try {
      setPairing(await api.createDevicePairingCode(pairingName.trim()));
    } catch (cause) {
      setPairingError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setPairingBusy(false);
    }
  };

  // A machine that listens: this hub dials it, from the invite it printed.
  const addPassiveDevice = async () => {
    setPassiveBusy(true);
    setPairingError("");
    try {
      const added = await api.addPassiveDevice(passiveInvite.trim(), pairingName.trim());
      setMessage(added.online
        ? t("remote.passiveAdded", { name: added.device.name })
        : t("remote.passiveAddedOffline", { name: added.device.name, error: added.passive.last_error || "…" }));
      setPassiveInvite("");
      setPairingOpen(false);
      setPairingName("");
      await load();
    } catch (cause) {
      setPairingError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setPassiveBusy(false);
    }
  };

  const closePairing = () => {
    setPairingOpen(false);
    setPairing(null);
    setPairingName("");
    setPassiveInvite("");
    setPairingError("");
    // The machine may have joined while the command was on screen.
    void load();
  };

  return (
    <div className="page-stack remote-hosts-page">
      {deleteCandidate && (
        <DeleteRemoteHostDialog
          host={deleteCandidate}
          busy={deleting}
          error={deleteError}
          onClose={() => setDeleteCandidate(null)}
          onConfirm={() => void remove(deleteCandidate)}
        />
      )}
      {hostDialogOpen && (
        <button
          aria-label={t("common.close")}
          className="remote-host-dialog-backdrop"
          disabled={Boolean(importingName)}
          onClick={closeHostDialog}
          type="button"
        />
      )}

      {hostDialogOpen && (
        <section
          aria-labelledby="remote-host-dialog-title"
          aria-modal="true"
          className={`surface remote-host-dialog${form ? "" : " remote-discovery-dialog"}`}
          role="dialog"
        >
          <div className="surface-header">
            <div>
              <h2 id="remote-host-dialog-title">
                {replacementHost ? t("remote.changeSSHRoute") : t(form?.id ? "remote.edit" : "remote.add")}
              </h2>
              <p className="subtle-copy">
                {replacementHost
                  ? t("remote.changeSSHRouteHint", { name: replacementHost.name })
                  : t(form ? "remote.formHint" : "remote.discoveredHint")}
              </p>
            </div>
            <div className="remote-discovery-summary">
              {!form && <>
                <span className="pill">{showingLocal ? localHosts.length : discoveredHosts.length}</span>
                <button className="ghost-action" type="button"
                  disabled={(showingLocal ? localLoading : discoveryLoading) || Boolean(importingName)}
                  onClick={() => void (showingLocal ? loadLocalHosts() : loadDiscovered())}>
                  <RefreshCw size={14} className={(showingLocal ? localLoading : discoveryLoading) ? "spin" : ""} />
                  {t("common.refresh")}
                </button>
              </>}
              <button className="ghost-action" type="button" disabled={Boolean(importingName)}
                onClick={closeHostDialog} aria-label={t("common.close")}>
                <X size={15} />
                {t("common.close")}
              </button>
            </div>
          </div>
          {!form?.id && !replacementHost && (
            <SlidingSelection className="segmented remote-host-dialog-tabs" selected={form ? "manual" : "discovered"}
              role="tablist" aria-label={t("remote.add")}>
              <button type="button" role="tab" className={form ? "" : "active"} aria-selected={!form}
                tabIndex={form ? -1 : 0} onClick={() => setForm(null)}>
                {t("remote.discovered")}
              </button>
              <button type="button" role="tab" className={form ? "active" : ""} aria-selected={Boolean(form)}
                disabled={Boolean(importingName)} tabIndex={form ? 0 : -1}
                onClick={() => setForm((current) => current ?? emptyForm())}>
                {t("remote.manualAdd")}
              </button>
            </SlidingSelection>
          )}
          {form ? (
            <>
            {error && <div className="remote-feedback error">{error}</div>}
            <form className="surface-body remote-host-form" onSubmit={save}>
              <div className="field-grid">
                <label className="field">
                  <span>{t("common.name")}</span>
                  <input
                    required
                    value={form.name}
                    placeholder={t("remote.namePlaceholder")}
                    onChange={(event) => setForm({ ...form, name: event.target.value })}
                  />
                </label>
                <label className="field">
                  <span>{t("remote.sshHost")}</span>
                  <input
                    required
                    value={form.host}
                    placeholder="192.168.1.20"
                    onChange={(event) => setForm({ ...form, host: event.target.value })}
                  />
                </label>
                <label className="field">
                  <span>{t("remote.sshPort")}</span>
                  <input
                    required
                    type="number"
                    min={1}
                    max={65535}
                    value={form.port}
                    onChange={(event) => setForm({ ...form, port: Number(event.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>{t("remote.sshUser")}</span>
                  <input
                    value={form.user}
                    placeholder={t("remote.currentUser")}
                    onChange={(event) => setForm({ ...form, user: event.target.value })}
                  />
                </label>
                <label className="field">
                  <span>{t("remote.keyPath")}</span>
                  <input
                    value={form.key_path}
                    placeholder="~/.ssh/id_ed25519"
                    onChange={(event) => setForm({ ...form, key_path: event.target.value })}
                  />
                  <small>{t("remote.keyPathHint")}</small>
                </label>
                <label className="field">
                  <span>{t("remote.remoteAddr")}</span>
                  <input
                    required
                    value={form.remote_addr}
                    placeholder="127.0.0.1:8765"
                    onChange={(event) => setForm({ ...form, remote_addr: event.target.value })}
                  />
                  <small>{t("remote.remoteAddrHint")}</small>
                </label>
                <label className="field remote-token-field">
                  <span>{t("remote.apiToken")}</span>
                  <input
                    type="password"
                    autoComplete="off"
                    value={form.api_token}
                    placeholder={form.api_token_set ? t("remote.tokenSaved") : t("remote.tokenOptional")}
                    onChange={(event) => setForm({ ...form, api_token: event.target.value })}
                  />
                  <small>{t("remote.apiTokenHint")}</small>
                </label>
              </div>
              {form.api_token_set && (
                <label className="switch-row remote-clear-token">
                  <span>{t("remote.clearToken")}</span>
                  <input
                    type="checkbox"
                    checked={form.clear_api_token}
                    onChange={(event) => setForm({ ...form, clear_api_token: event.target.checked })}
                  />
                </label>
              )}
              <div className="remote-form-actions">
                {editedHost?.trusted && (
                  <button className="ghost-action" type="button" onClick={() => openImportDialog(editedHost)}>
                    {t("remote.changeSSHRoute")}
                  </button>
                )}
                <button className="action" type="submit">
                  <Save size={15} />
                  {t("common.save")}
                </button>
              </div>
            </form>
            </>
          ) : (
            <>
            {offerLocalSource && (
              <SlidingSelection className="segmented remote-discovery-source" selected={discoverySource}
                role="radiogroup" aria-label={t("remote.sourceLabel")}>
                <button type="button" role="radio" className={discoverySource === "hub" ? "active" : ""}
                  aria-checked={discoverySource === "hub"} disabled={Boolean(importingName)}
                  onClick={() => chooseDiscoverySource("hub")}>
                  <Server size={14} />
                  {t("remote.sourceHub", { name: hubMachineName })}
                </button>
                <button type="button" role="radio" className={discoverySource === "local" ? "active" : ""}
                  aria-checked={discoverySource === "local"} disabled={Boolean(importingName)}
                  onClick={() => chooseDiscoverySource("local")}>
                  <Laptop size={14} />
                  {t("remote.sourceLocal")}
                </button>
              </SlidingSelection>
            )}
            {showingLocal ? (
              <LocalSetupList
                hosts={localHosts}
                loading={localLoading}
                loadError={localError}
                message={message}
                error={error}
                busy={importingName}
                pendingFingerprints={pendingLocalFingerprints}
                otherHubs={localOtherHubs}
                unreachable={localUnreachable}
                onSetUp={(host, fingerprint) => void setUpFromHere(host, fingerprint)}
                onMove={(host) => void moveFromOtherHub(host)}
              />
            ) : (
            <>
            <div className="surface-body remote-host-form">
              <label className="field">
                <span>{t("remote.remoteAddr")}</span>
                <input
                  value={importAddr}
                  placeholder="127.0.0.1:8765"
                  disabled={Boolean(importingName)}
                  onChange={(event) => {
                    setImportAddr(event.target.value);
                    setPendingImportFingerprints({});
                  }}
                />
                <small>{t("remote.remoteAddrHint")}</small>
              </label>
            </div>
            {(message || error) && (
              <div className={`remote-feedback ${error ? "error" : "success"}`}>
                {error || message}
              </div>
            )}
            {hubElsewhere && (
              <div className="remote-proxy-note remote-hub-elsewhere-note" role="note">
                <Server size={17} />
                <div>
                  <strong>{t("remote.sshConfigOnHub", { name: hubMachineName })}</strong>
                  <span>{t(offerLocalSource ? "remote.sshConfigOnHubLocalHint" : "remote.sshConfigOnHubHint")}</span>
                  <button className="ghost-action" type="button" disabled={Boolean(importingName)}
                    onClick={() => { closeHostDialog(); setPairingOpen(true); }}>
                    <Link2 size={14} />
                    {t("remote.linkAdd")}
                  </button>
                </div>
              </div>
            )}
            {!discoveryLoading && discoveredHosts.some((host) => host.proxy_jump || host.proxy_command) && (
              <div className="remote-proxy-note">
                <ShieldAlert size={17} />
                <div>
                  <strong>{t("remote.proxyRequired")}</strong>
                  <span>{t("remote.proxySupported")}</span>
                </div>
              </div>
            )}
            <div className="remote-host-list remote-discovered-list">
              {discoveryLoading && <div className="empty-state">{t("common.loading")}</div>}
              {!discoveryLoading && discoveryError && (
                <div className="remote-discovery-error">
                  <ShieldAlert size={17} />
                  <span>{t("remote.discoveryError")}: {discoveryError}</span>
                </div>
              )}
              {!discoveryLoading && !discoveryError && discoveredHosts.length === 0 && (
                <div className="empty-state remote-discovery-empty">
                  <KeyRound size={25} />
                  <strong>{t("remote.noneDiscovered")}</strong>
                  <span>{hubElsewhere
                    ? t("remote.noneDiscoveredOnHubHint", { name: hubMachineName })
                    : t("remote.noneDiscoveredHint")}</span>
                </div>
              )}
              {!discoveryLoading && !discoveryError && discoveredHosts.map((host) => {
                const configured = replacementHost ? undefined : configuredHost(host);
                const requiresProxy = Boolean(host.proxy_jump || host.proxy_command);
                const pendingFingerprint = pendingImportFingerprints[host.name];
                const importing = importingName === host.name;
                return (
                  <article key={host.name} className="remote-host-card remote-discovered-card">
                    <div className="remote-host-icon">
                      <KeyRound size={19} />
                    </div>
                    <div className="remote-host-main">
                      <header>
                        <div>
                          <strong>{host.name}</strong>
                          <span>{host.user}@{host.host}:{host.port}</span>
                        </div>
                        <span className={`status-badge ${requiresProxy ? "warning" : "neutral"}`}>
                          {requiresProxy ? <ShieldAlert size={13} /> : <CheckCircle2 size={13} />}
                          {requiresProxy ? t("remote.proxyRequired") : t("remote.readyToImport")}
                        </span>
                      </header>
                      <div className="remote-host-facts">
                        <span><KeyRound size={13} />{host.key_path || t("remote.agentOrDefaultKey")}</span>
                        <span>{host.source}</span>
                        {host.proxy_jump && <span>ProxyJump: {host.proxy_jump}</span>}
                        {host.proxy_command && <span>ProxyCommand</span>}
                      </div>
                      {pendingFingerprint && (
                        <div className="host-key-confirmation">
                          <Fingerprint size={18} />
                          <div>
                            <strong>{t("remote.confirmFingerprint")}</strong>
                            <code>{pendingFingerprint}</code>
                            <span>{t("remote.confirmFingerprintHint")}</span>
                          </div>
                          <button className="action" disabled={Boolean(importingName)} onClick={() => void importDiscovered(host, true)}>
                            {t("remote.trustInstallAndConnect")}
                          </button>
                        </div>
                      )}
                    </div>
                    <div className="remote-host-actions">
                      <button
                        className={configured?.trusted ? "ghost-action" : "action"}
                        type="button"
                        disabled={Boolean(configured?.trusted) || Boolean(importingName)}
                        onClick={() => void importDiscovered(host)}
                      >
                        {configured?.trusted ? <CheckCircle2 size={14} /> : <Plus size={14} />}
                        {importing
                          ? t("remote.importing")
                          : replacementHost
                            ? t("remote.useSSHRoute")
                            : configured?.trusted
                            ? t("remote.imported")
                            : configured
                              ? t("remote.finishImport")
                              : t("remote.import")}
                      </button>
                    </div>
                  </article>
                );
              })}
            </div>
            </>
            )}
            </>
          )}
        </section>
      )}

      <section className="surface remote-machines-surface">
        <div className="surface-header remote-machines-header">
          <div className="remote-machines-heading">
            <h2>{t("remote.title")}</h2>
            <span className="pill">{hosts.length + (localMachine ? 1 : 0)}</span>
            <SlidingSelection className="segmented remote-view-toggle" selected={view} role="tablist" aria-label={t("remote.view")}>
              {(["list", "diagram"] as const).map((option) => (
                <button key={option} type="button" role="tab" className={view === option ? "active" : ""}
                  aria-selected={view === option} tabIndex={view === option ? 0 : -1}
                  onClick={() => {
                    setView(option);
                    if (option === "diagram") void loadReplication();
                  }}>
                  {t(`remote.view.${option}`)}
                </button>
              ))}
            </SlidingSelection>
          </div>
          <HeaderActions>
            <button className="ghost-action" type="button" aria-expanded={phoneOpen} onClick={() => setPhoneOpen((open) => !open)}>
              <Smartphone size={15} />
              {t("remote.connectPhone")}
            </button>
            <button className="action" type="button" onClick={() => openImportDialog()}>
              <Server size={15} />
              {t("remote.connectServer")}
            </button>
          </HeaderActions>
          <div className="remote-machines-toolbar">
            <button className="ghost-action" type="button" onClick={() => setPairingOpen(true)} title={t("remote.linkHint")}>
              <Link2 size={14} />
              {t("remote.linkAdd")}
            </button>
            <button
              className="ghost-action"
              type="button"
              disabled={loading || syncingSSHConfig || updatingAll || hosts.length === 0}
              onClick={() => void syncSSHConfig()}
              title={t("remote.syncSSHConfigHint")}
            >
              <RefreshCw size={14} className={syncingSSHConfig ? "spin" : ""} />
              {syncingSSHConfig ? t("remote.syncingSSHConfig") : t("remote.syncSSHConfig")}
            </button>
            <button
              className="ghost-action"
              type="button"
              disabled={loading || syncingSSHConfig || updatingAll || checkingHosts || updateCandidates.length === 0}
              onClick={() => void updateAll()}
              title={
                checkingHosts
                  ? t("remote.checkingUpdates")
                  : updateCandidates.length === 0
                    ? t(updateCheckUnavailable ? "remote.updateCheckUnavailable" : "remote.allUpToDate")
                    : t("remote.updateAll")
              }
            >
              <RefreshCw size={14} className={updatingAll ? "spin" : ""} />
              {updatingAll ? t("remote.updatingAll") : t("remote.updateAll")}
            </button>
          </div>
        </div>
        {(message || error) && (
          <div className={`remote-feedback ${error ? "error" : "success"}`} role="status">
            {error || message}
          </div>
        )}
        <Drawer open={phoneOpen} onClose={() => setPhoneOpen(false)} className="agent-drawer" title={t("remote.connectPhone")}>
          <PhoneAppLink inline onClose={() => setPhoneOpen(false)} />
        </Drawer>
        <Drawer open={pairingOpen} onClose={closePairing} className="agent-drawer" title={t("remote.linkAdd")} subtitle={t("remote.linkHint")}>
          <div className="remote-pairing" role="group" aria-label={t("remote.linkAdd")}>
            <header>
              <div>
                <strong>{t("remote.linkAdd")}</strong>
                <span>{t("remote.linkHint")}</span>
              </div>
              <button className="ghost-action" type="button" onClick={closePairing}>
                <X size={15} />
                {t("common.close")}
              </button>
            </header>
            {!pairing && (
              <div className="remote-pairing-form">
                <input
                  aria-label={t("remote.linkName")}
                  placeholder={t("remote.linkName")}
                  value={pairingName}
                  maxLength={120}
                  onChange={(event) => setPairingName(event.target.value)}
                />
                <button className="action" type="button" disabled={pairingBusy} onClick={() => void createPairingCode()}>
                  {pairingBusy ? t("common.loading") : t("remote.linkCreate")}
                </button>
              </div>
            )}
            {pairing && (
              <div className="remote-pairing-result">
                <span>{t("remote.linkRun", { time: new Date(pairing.expires_at).toLocaleTimeString() })}</span>
                <div className="remote-pairing-command">
                  <code>{pairing.command}</code>
                  <button className="ghost-action" type="button" onClick={() => void navigator.clipboard?.writeText(pairing.command)}>
                    <Copy size={14} />
                    {t("remote.linkCopy")}
                  </button>
                </div>
                <span>{t("remote.linkDials", { url: pairing.hub_url })}</span>
                {pairing.warning && <span className="remote-pairing-warning">{pairing.warning}</span>}
              </div>
            )}
            {!pairing && (
              <div className="remote-pairing-passive">
                <strong>{t("remote.passiveTitle")}</strong>
                <span>{t("remote.passiveHint")}</span>
                <div className="remote-pairing-form">
                  <input
                    aria-label={t("remote.passiveInvite")}
                    placeholder={t("remote.passiveInvite")}
                    value={passiveInvite}
                    onChange={(event) => setPassiveInvite(event.target.value)}
                  />
                  <button
                    className="action"
                    type="button"
                    disabled={passiveBusy || !passiveInvite.trim().startsWith("amxi_")}
                    onClick={() => void addPassiveDevice()}
                  >
                    {passiveBusy ? t("common.loading") : t("remote.passiveAdd")}
                  </button>
                </div>
              </div>
            )}
            {pairingError && <div className="remote-feedback error" role="alert">{pairingError}</div>}
          </div>
        </Drawer>
        {view === "diagram" && (
          <HubTopology
            hubElsewhere={hubElsewhere}
            topology={buildHubTopology({
              replication, backup, hosts, fleet,
              localName: hubElsewhere ? t("remote.hubCardName") : localMachine?.name || localMachineLabel(t),
              hubName: t("remote.hubMachine"),
              front, serverName: t("remote.hubCardName"),
            })}
            actions={front ? {
              makePrimary: (id) => void makePrimary(id),
              canSetUp: front.available && !front.configured
                ? (node) => node.via === "link" && node.online !== false
                : undefined,
              busy: frontBusy,
            } : undefined}
          />
        )}
        <div className="remote-host-list" hidden={view === "diagram"}>
          {loading && <div className="empty-state">{t("common.loading")}</div>}
          {localMachine && (
            <article className="remote-host-card local-machine-card">
              <div className="remote-host-icon">
                <Laptop size={19} />
              </div>
              <div className="remote-host-main">
                <header>
                  <div>
                    {/* Where the Console is not on the hub's machine, this card
                        is the hub server, not this computer: name it as the
                        hub and keep its host name in the subtitle. */}
                    <strong>{hubElsewhere ? t("remote.hubCardName") : localMachine.name}</strong>
                    <span>
                      {front?.configured && front.public_url
                        ? hostOf(front.public_url)
                        : hubElsewhere ? localMachine.name : t("remote.localSubtitle")}
                      {localVersion && `${hubElsewhere && !localMachine.name ? "" : " · "}v${localVersion.replace(/^v/, "")}`}
                    </span>
                  </div>
                  <span className="remote-host-badges">
                    {frontRole("server") ? (
                      <FrontBadge role={frontRole("server")} switching={front?.door?.switching === "server"} />
                    ) : hubElsewhere ? (
                      <span className="status-badge" title={t(localMachine.role === "standby" ? "remote.serverStandbyHint" : "remote.serverHubHint")}>
                        <Server size={13} />
                        {t(localMachine.role === "standby" ? "remote.hubRoleStandby" : "remote.hubRoleHub")}
                      </span>
                    ) : localMachine.role && (
                      <span className="status-badge" title={t(localMachine.role === "hub" ? "remote.localHubHint" : "remote.localStandbyHint")}>
                        <Server size={13} />
                        {t(localMachine.role === "hub" ? "remote.localHub" : "remote.localStandby")}
                      </span>
                    )}
                    <span className="status-badge success">
                      <CheckCircle2 size={13} />
                      {t("remote.healthHealthy")}
                    </span>
                  </span>
                </header>
                {backup?.mode && <BackupLine backup={backup} />}
                {front?.configured && front.door && (
                  <p className="remote-backup-line" role="status">
                    <ShieldCheck size={13} />
                    {t("remote.front.line", {
                      primary: front.door.active === "machine" ? front.machine_name ?? "" : t("remote.hubCardName"),
                      url: front.public_url ? hostOf(front.public_url) : "",
                    })}
                  </p>
                )}
              </div>
              <div className="remote-host-actions">
                {frontRole("server") === "standby" && (
                  <button className="ghost-action" type="button" disabled={Boolean(frontBusy) || Boolean(front?.door?.switching)}
                    onClick={() => void makePrimary("server")}>
                    <Server size={14} />
                    {frontBusy === "server" ? t("hubTopology.switching") : t("remote.front.serverPrimary")}
                  </button>
                )}
                {front?.configured && (
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(frontBusy)}
                    onClick={() => void stopFront()}>
                    <X size={14} />
                    {frontBusy === "stop" ? t("remote.backup.stopping") : t("remote.front.stop")}
                  </button>
                )}
                {backup?.mode === "follow" && (
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(backupBusy)}
                    onClick={() => void stopBackup()}>
                    <X size={14} />
                    {backupBusy === "stop" ? t("remote.backup.stopping") : t("remote.backup.stop")}
                  </button>
                )}
              </div>
            </article>
          )}
          {fleet?.stale && (
            <div className="remote-feedback error" role="status" title={fleet.error}>
              {t("remote.fleetStale", { time: new Date(fleet.fetched_at).toLocaleString() })}
            </div>
          )}
          {!loading && hosts.length === 0 && fleetOnlyMachines(hosts, fleet).length === 0 && (
            <div className="empty-state">
              <Laptop size={28} />
              <strong>{t("remote.empty")}</strong>
              <span>{t("remote.emptyHint")}</span>
            </div>
          )}
          {hosts.map((host) => {
            const pendingFingerprint = pendingFingerprints[host.id];
            const probed: RemoteHostSnapshot = snapshots[host.id] ?? {
              health: host.trusted ? "checking" : "unverified",
            };
            const linked = host.kind === "link";
            const presence = linkPresence(host, fleet);
            // A machine connected to no hub is offline whatever a probe says;
            // one the hub sees connected is healthy even where this machine
            // cannot reach it itself.
            const snapshot: RemoteHostSnapshot = presence && !presence.online
              ? {
                health: "offline",
                error: presence.lastSeenAt ? t("remote.lastSeen", { time: new Date(presence.lastSeenAt).toLocaleString() }) : undefined,
              }
              : presence?.viaHub && probed.health !== "healthy"
                ? { health: "healthy", version: presence.version }
                : probed;
            const updateAvailable = !linked && isRemoteUpdateAvailable(snapshot.version, localVersion);
            // An offline machine keeps showing the last version it reported.
            const displayVersion = snapshot.version || presence?.version || host.version;
            const checking = snapshot.health === "checking";
            const active = activeRemoteID() === host.id;
            const deviceID = pairedDeviceID(host);
            const device = deviceID ? owners?.devices.find((item) => item.id === deviceID) : undefined;
            const healthTone = snapshot.health === "healthy"
              ? "success"
              : snapshot.health === "error"
                ? "danger"
                : "warning";
            const healthLabel = snapshot.health === "healthy"
              ? t("remote.healthHealthy")
              : snapshot.health === "error"
                ? t("remote.healthError")
                : snapshot.health === "offline"
                  ? t("remote.healthOffline")
                  : snapshot.health === "unverified"
                    ? t("remote.healthUnverified")
                    : t("remote.healthChecking");
            return (
              <article key={host.id} className={`remote-host-card${active ? " active" : ""}`}>
                <div className="remote-host-icon">
                  <Server size={19} />
                </div>
                <div className="remote-host-main">
                  <header>
                    <div>
                      <strong>{host.name}</strong>
                      <span>
                        {linked
                          ? t(host.link_mode === "passive" ? "remote.linkPassiveSubtitle" : presence?.viaHub ? "remote.linkSubtitleViaHub" : "remote.linkSubtitle")
                          : `${host.user}@${host.host}:${host.port}`}
                        {displayVersion && ` · v${displayVersion.replace(/^v/, "")}`}
                        {linked && host.reported_at && ` · ${t("remote.linkReported", { time: new Date(host.reported_at).toLocaleString() })}`}
                      </span>
                      {!linked && host.ssh_alias && host.ssh_alias !== host.name && (
                        <span>{t("remote.sshAlias", { alias: host.ssh_alias })}</span>
                      )}
                    </div>
                    <span className="remote-host-badges">
                      {front?.configured && host.id === front.machine_id && (
                        <FrontBadge role={frontRole("machine")} switching={front.door?.switching === "machine"} />
                      )}
                      {host.hub_role && !(front?.configured && host.id === front.machine_id) && (
                        <span className="status-badge" title={t(host.hub_role === "hub" ? "remote.hubRoleHubHint" : "remote.hubRoleStandbyHint")}>
                          <Server size={13} />
                          {t(host.hub_role === "hub" ? "remote.hubRoleHub" : "remote.hubRoleStandby")}
                        </span>
                      )}
                      {backup?.mode === "follow" && backup.host_id && backup.host_id === sshEntryID(host) && (
                        <span className="status-badge success" title={t("remote.backup.badgeHint")}>
                          <ShieldCheck size={13} />
                          {t("remote.backup.badge")}
                        </span>
                      )}
                      <span className={`status-badge ${healthTone}`} title={snapshot.error}>
                        {snapshot.health === "checking"
                          ? <RefreshCw size={13} className="spin" />
                          : snapshot.health === "healthy"
                            ? <CheckCircle2 size={13} />
                            : snapshot.health === "offline"
                              ? <WifiOff size={13} />
                              : <ShieldAlert size={13} />}
                        {healthLabel}
                      </span>
                    </span>
                  </header>
                  {host.paths && host.paths.length > 1 && (
                    <ul className="remote-host-paths" aria-label={t("remote.paths")}>
                      {host.paths.map((path) => (
                        <li
                          key={`${path.via}:${path.host_id ?? ""}`}
                          className={`status-badge ${path.ok ? "success" : "danger"}${path.active ? " active" : ""}`}
                          title={path.error || path.name}
                        >
                          {path.ok ? <CheckCircle2 size={13} /> : <ShieldAlert size={13} />}
                          {t(`remote.path.${path.via}`)}
                          {typeof path.rtt_ms === "number" && path.rtt_ms > 0 && ` · ${t("remote.pathRTT", { ms: path.rtt_ms })}`}
                          {path.active && ` · ${t("remote.pathActive")}`}
                          {path.host_id && path.host_id !== host.id && path.via !== "relay" && (
                            <button
                              aria-label={t("remote.pathRemove", { path: t(`remote.path.${path.via}`) })}
                              className="icon-button"
                              disabled={deleting}
                              onClick={() => {
                                setDeleteError("");
                                setDeleteCandidate({
                                  ...host, id: path.host_id ?? "", name: path.name || host.name,
                                  kind: path.via === "ssh" ? "ssh" : "link", paths: undefined,
                                });
                              }}
                              type="button"
                            >
                              <Trash2 size={12} />
                            </button>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                  {pendingFingerprint && (
                    <div className="host-key-confirmation">
                      <Fingerprint size={18} />
                      <div>
                        <strong>{t("remote.confirmFingerprint")}</strong>
                        <code>{pendingFingerprint}</code>
                        <span>{t("remote.confirmFingerprintHint")}</span>
                      </div>
                      <button className="action" onClick={() => void verifyHost(host)}>
                        {t("remote.trustAndConnect")}
                      </button>
                    </div>
                  )}
                </div>
                <div className="remote-host-actions">
                  {device && owners && (
                    <select
                      className="remote-host-owner"
                      aria-label={t("accounts.assignDevice", { name: host.name })}
                      title={t("accounts.deviceOwner")}
                      value={device.owner_account_id ?? ""}
                      disabled={assigningID === device.id}
                      onChange={(event) => void assignOwner(device.id, event.target.value)}
                    >
                      <option value="">{t("accounts.ownerAdmins")}</option>
                      {device.owner_account_id && !owners.accounts.some((account) => account.id === device.owner_account_id) && (
                        <option value={device.owner_account_id}>{device.owner_account_name || device.owner_account_id}</option>
                      )}
                      {owners.accounts.filter((account) => account.status !== "pending").map((account) => (
                        <option key={account.id} value={account.id}>
                          {accountLabel(account)}{account.status === "disabled" ? ` (${t("accounts.disabled")})` : ""}
                        </option>
                      ))}
                    </select>
                  )}
                  <button
                    className="ghost-action"
                    disabled={!host.trusted || checking || updatingID === host.id || updatingAll}
                    onClick={() => void (updateAvailable ? updateRemote(host) : inspectHosts([host]))}
                    title={host.trusted ? undefined : t("remote.healthUnverified")}
                  >
                    <RefreshCw size={14} className={updatingID === host.id ? "spin" : ""} />
                    {updatingID === host.id
                      ? t("remote.updating")
                      : checking
                        ? t("remote.checkingUpdates")
                        : updateAvailable
                          ? t("remote.update")
                          : t("remote.checkUpdates")}
                  </button>
                  {front && canMakePrimary(front, host, presence?.online ?? host.online) && (
                    <button className="ghost-action" type="button" disabled={Boolean(frontBusy) || Boolean(front.door?.switching)}
                      title={t("remote.front.primaryHint")}
                      onClick={() => void makePrimary(host.id)}>
                      <Server size={14} />
                      {frontBusy === host.id ? t(front.configured ? "hubTopology.switching" : "hubTopology.settingUp") : t("remote.front.makePrimary")}
                    </button>
                  )}
                  {backup?.available && !backup.mode && !hubElsewhere && host.trusted && sshEntryID(host) && (
                    <button className="ghost-action" type="button" disabled={Boolean(backupBusy)}
                      title={t("remote.backup.useHint", { name: host.name })}
                      onClick={() => void startBackup(host)}>
                      <ShieldCheck size={14} />
                      {backupBusy === sshEntryID(host) ? t("remote.backup.starting") : t("remote.backup.use")}
                    </button>
                  )}
                  {!linked && (
                    <button className="ghost-action" onClick={() => edit(host)}>
                      <Pencil size={14} />
                      {t("common.edit")}
                    </button>
                  )}
                  <button
                    className="ghost-action danger-action"
                    type="button"
                    disabled={deleting || updatingID === host.id || updatingAll}
                    onClick={() => {
                      setDeleteError("");
                      setDeleteCandidate(host);
                    }}
                  >
                    <Trash2 size={14} />
                    {t("common.delete")}
                  </button>
                </div>
              </article>
            );
          })}
          {front?.configured && front.machine_id && !hosts.some((host) => host.id === front.machine_id) && (
            <article className="remote-host-card">
              <div className="remote-host-icon">
                <Server size={19} />
              </div>
              <div className="remote-host-main">
                <header>
                  <div>
                    <strong>{front.machine_name}</strong>
                    <span>{front.connected ? t("remote.linkSubtitle") : t("remote.front.notConnected", { name: front.machine_name ?? "" })}</span>
                  </div>
                  <span className="remote-host-badges">
                    <FrontBadge role={frontRole("machine")} switching={front.door?.switching === "machine"} />
                    <span className={`status-badge ${front.connected ? "success" : "warning"}`}>
                      {front.connected ? <CheckCircle2 size={13} /> : <WifiOff size={13} />}
                      {t(front.connected ? "remote.healthHealthy" : "remote.healthOffline")}
                    </span>
                  </span>
                </header>
              </div>
              <div className="remote-host-actions">
                {frontRole("machine") === "standby" && (
                  <button className="ghost-action" type="button" disabled={Boolean(frontBusy) || Boolean(front.door?.switching)}
                    onClick={() => void makePrimary(front.machine_id!)}>
                    <Server size={14} />
                    {t("remote.front.makePrimary")}
                  </button>
                )}
              </div>
            </article>
          )}
          {fleetOnlyMachines(hosts, fleet).filter((machine) => !(front?.configured && machine.id === front.machine_id)).map((machine) => (
            <article key={machine.id} className="remote-host-card">
              <div className="remote-host-icon">
                <Server size={19} />
              </div>
              <div className="remote-host-main">
                <header>
                  <div>
                    <strong>{machine.name}</strong>
                    <span>
                      {t("remote.fleetViaHub")}
                      {machine.version && ` · v${machine.version.replace(/^v/, "")}`}
                      {!machine.online && machine.last_seen_at && ` · ${t("remote.lastSeen", { time: new Date(machine.last_seen_at).toLocaleString() })}`}
                    </span>
                  </div>
                  <span className="remote-host-badges">
                    {machine.hub_role && (
                      <span className="status-badge" title={t(machine.hub_role === "hub" ? "remote.hubRoleHubHint" : "remote.hubRoleStandbyHint")}>
                        <Server size={13} />
                        {t(machine.hub_role === "hub" ? "remote.hubRoleHub" : "remote.hubRoleStandby")}
                      </span>
                    )}
                    <span className={`status-badge ${machine.online ? "success" : "warning"}`}>
                      {machine.online ? <CheckCircle2 size={13} /> : <WifiOff size={13} />}
                      {t(machine.online ? "remote.healthHealthy" : "remote.healthOffline")}
                    </span>
                  </span>
                </header>
              </div>
              <div className="remote-host-actions" />
            </article>
          ))}
        </div>
        <PhoneDevices watching={phoneOpen} />
      </section>
    </div>
  );
}

// LocalSetupList lists the hosts in this computer's ~/.ssh/config, which the
// desktop app sets up for a hub on a server: once, from here, ending in a
// pairing after which the host connects to the hub by itself.
function LocalSetupList({
  hosts, loading, loadError, message, error, busy, pendingFingerprints, otherHubs, unreachable, onSetUp, onMove,
}: {
  hosts: DiscoveredRemoteHost[];
  loading: boolean;
  loadError: string;
  message: string;
  error: string;
  busy: string;
  pendingFingerprints: Record<string, string>;
  otherHubs: Record<string, string>;
  unreachable: Record<string, string>;
  onSetUp: (host: DiscoveredRemoteHost, fingerprint?: string) => void;
  onMove: (host: DiscoveredRemoteHost) => void;
}) {
  const { t } = useI18n();
  return (
    <>
      <div className="remote-proxy-note remote-local-source-note" role="note">
        <Laptop size={17} />
        <div>
          <strong>{t("remote.localSource")}</strong>
          <span>{t("remote.localSourceHint")}</span>
        </div>
      </div>
      {(message || error) && (
        <div className={`remote-feedback ${error ? "error" : "success"}`} role={error ? "alert" : "status"}>
          {error || message}
        </div>
      )}
      <div className="remote-host-list remote-discovered-list remote-local-list">
        {loading && <div className="empty-state">{t("common.loading")}</div>}
        {!loading && loadError && (
          <div className="remote-discovery-error">
            <ShieldAlert size={17} />
            <span>{t("remote.discoveryError")}: {loadError}</span>
          </div>
        )}
        {!loading && !loadError && hosts.length === 0 && (
          <div className="empty-state remote-discovery-empty">
            <KeyRound size={25} />
            <strong>{t("remote.noneDiscovered")}</strong>
            <span>{t("remote.noneDiscoveredHereHint")}</span>
          </div>
        )}
        {!loading && !loadError && hosts.map((host) => {
          const settingUp = busy === `local:${host.ssh_alias}`;
          const fingerprint = pendingFingerprints[host.ssh_alias];
          const otherHub = otherHubs[host.ssh_alias];
          const unreachableAddress = unreachable[host.ssh_alias];
          return (
            <article key={host.ssh_alias} className="remote-host-card remote-discovered-card remote-local-card">
              <div className="remote-host-icon">
                <Laptop size={19} />
              </div>
              <div className="remote-host-main">
                <header>
                  <div>
                    <strong>{host.name}</strong>
                    <span>{host.user}@{host.host}:{host.port}</span>
                  </div>
                  <span className="status-badge neutral">
                    <Laptop size={13} />
                    {t("remote.viaThisComputer")}
                  </span>
                </header>
                <div className="remote-host-facts">
                  <span><KeyRound size={13} />{host.key_path || t("remote.agentOrDefaultKey")}</span>
                  <span>{host.source}</span>
                  {host.proxy_jump && <span>ProxyJump: {host.proxy_jump}</span>}
                  {host.proxy_command && <span>ProxyCommand</span>}
                </div>
                {fingerprint && (
                  <div className="host-key-confirmation">
                    <Fingerprint size={18} />
                    <div>
                      <strong>{t("remote.confirmFingerprint")}</strong>
                      <code>{fingerprint}</code>
                      <span>{t("remote.confirmFingerprintHint")}</span>
                    </div>
                    <button className="action" type="button" disabled={Boolean(busy)} onClick={() => onSetUp(host, fingerprint)}>
                      {t("remote.trustAndSetUp")}
                    </button>
                  </div>
                )}
                {unreachableAddress && (
                  <div className="host-key-confirmation remote-unreachable" role="alert">
                    <ShieldAlert size={18} />
                    <div>
                      <strong>{t("remote.unreachable", { name: host.name })}</strong>
                      <code>{unreachableAddress}</code>
                      <span>{t("remote.unreachableHint", { alias: host.ssh_alias })}</span>
                    </div>
                  </div>
                )}
                {otherHub && (
                  <div className="host-key-confirmation remote-other-hub" role="alert">
                    <ShieldAlert size={18} />
                    <div>
                      <strong>{t("remote.otherHub", { name: host.name })}</strong>
                      <code>{otherHub}</code>
                      <span>{t("remote.otherHubHint")}</span>
                    </div>
                    <button className="action" type="button" disabled={Boolean(busy)} onClick={() => onMove(host)}>
                      {t("remote.moveHub")}
                    </button>
                  </div>
                )}
              </div>
              <div className="remote-host-actions">
                <button className="action" type="button" disabled={Boolean(busy)} onClick={() => onSetUp(host)}>
                  <Link2 size={14} />
                  {settingUp ? t("remote.settingUp") : t("remote.setUpHere")}
                </button>
              </div>
            </article>
          );
        })}
      </div>
    </>
  );
}

// BackupLine says how this machine's backup Hub pair stands.
function BackupLine({ backup }: { backup: HubBackupView }) {
  const { t } = useI18n();
  const name = backup.host_name ?? "";
  if (backup.mode === "lead") {
    const names = (backup.followers ?? []).map((follower) => follower.name || follower.device_id).join(", ");
    return (
      <p className="remote-backup-line">
        <ShieldCheck size={13} />
        {t("remote.backup.lead", { names: names || "—" })}
      </p>
    );
  }
  if (backup.status?.isolated) {
    return (
      <p className="remote-backup-line warning" role="status">
        <WifiOff size={13} />
        {t("remote.backup.isolated", { name })}
      </p>
    );
  }
  const synced = backup.linked && backup.status?.role === "standby" && Boolean(backup.status.follower?.last_sync);
  return (
    <p className={`remote-backup-line${synced ? " success" : ""}`} role="status"
      title={backup.status?.follower?.last_error}>
      {synced ? <CheckCircle2 size={13} /> : <RefreshCw size={13} className="spin" />}
      {t(synced ? "remote.backup.following" : "remote.backup.connecting", { name })}
    </p>
  );
}

// hostOf is the host part of an address, for showing.
function hostOf(address: string): string {
  try {
    return new URL(address).host;
  } catch {
    return address;
  }
}

// canMakePrimary says whether a machine row offers "Make primary": a linked
// machine that is online, while the server can front one, or the machine the
// server fronts while it is the standby.
export function canMakePrimary(front: HubFrontView, host: RemoteHost, online: boolean | undefined): boolean {
  if (front.configured) {
    return host.id === front.machine_id && front.door?.active !== "machine";
  }
  return front.available && host.kind === "link" && host.link_mode !== "passive" && online !== false;
}

// FrontBadge is a Hub's role in a front door pair.
function FrontBadge({ role, switching }: { role: "" | "primary" | "standby"; switching: boolean }) {
  const { t } = useI18n();
  if (!role) return null;
  return (
    <span className={`status-badge${role === "primary" ? " success" : ""}`}
      title={t(role === "primary" ? "remote.front.primaryHint" : "remote.front.standbyHint")}>
      {switching ? <RefreshCw size={13} className="spin" /> : <Server size={13} />}
      {t(role === "primary" ? "remote.front.primary" : "remote.front.standby")}
    </span>
  );
}
