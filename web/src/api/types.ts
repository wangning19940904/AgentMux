// Shared response/request types for the console REST layer.
import type { PhoneCall } from "./phoneCalls";

export interface UsageTotals {
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cost_usd: number;
  records: number;
  sessions: number;
  estimated_tokens: number;
  estimated_records: number;
}

export interface UsageBucket {
  key: string;
  totals: UsageTotals;
  by_model?: ModelStat[];
  by_runtime?: RuntimeStat[];
}

export interface ModelStat {
  model: string;
  tokens: number;
  cost_usd: number;
  estimated_tokens?: number;
}

export interface SourceStat {
  source: string;
  tokens: number;
  cost_usd: number;
  estimated_tokens?: number;
}

export interface AgentStat {
  agent: string;
  tokens: number;
  cost_usd: number;
  records?: number;
  sessions?: number;
}

export interface RuntimeStat {
  runtime: string;
  tokens: number;
  cost_usd: number;
  estimated_tokens?: number;
}

export interface UsageReport {
  period: string;
  from?: string;
  to?: string;
  timezone?: string;
  totals: UsageTotals;
  buckets: UsageBucket[];
  by_model: ModelStat[];
  by_source: SourceStat[];
  by_agent?: AgentStat[];
  by_runtime?: RuntimeStat[];
  warnings?: string[];
  by_machine?: Array<{ target_id: string; target_name: string; totals: UsageTotals; buckets?: UsageBucket[] }>;
  // The values of each filterable dimension found in the time range, before
  // the dimension filters apply.
  facets?: UsageFacets;
}

export interface UsageFacetValue {
  value: string;
  tokens: number;
}

export interface UsageFacets {
  models: UsageFacetValue[];
  runtimes: UsageFacetValue[];
  agents: UsageFacetValue[];
}

// Restricts a usage report to the listed values of each dimension; an empty
// list leaves the dimension unrestricted.
export interface UsageReportFilter {
  models?: string[];
  runtimes?: string[];
  agents?: string[];
}

// A machine a usage report can be read from.
export interface UsageTarget {
  id: string;
  name: string;
}

export interface CursorHookStatus {
  status: string;
  hooks_path: string;
  helper_path: string;
  actions?: string[];
}

export interface CursorUsageSourceStatus extends TargetMetadata {
  source: "cursor";
  connected: boolean;
  syncing: boolean;
  scope: "agent";
  backfill_days: number;
  allow_estimates: boolean;
  hook: CursorHookStatus;
  local_database: string;
  local_status: string;
  cloud_status: string;
  backfill_complete: boolean;
  backfill_page?: number;
  last_sync_at?: string;
  last_error?: string;
  local_records: number;
  cloud_matched_events: number;
  cloud_ignored_events: number;
  estimated_tokens: number;
  total_tokens: number;
}

export interface CursorUsageActionResult extends TargetMetadata {
  ok: boolean;
  action: string;
  message: string;
  started?: boolean;
  status: CursorUsageSourceStatus;
}

export interface UsageDisplaySettings {
  currency: "cny" | "usd";
  cny_rate: number;
}

// Where the desktop app's AgentMux runs (desktop/hosting.go).
export type DesktopHostingMode = "" | "local" | "hosted";

export interface DesktopHostingStatus {
  mode: DesktopHostingMode;
  // hosted_url: the central server hosted mode uses.
  hosted_url: string;
  // local_running: AgentMux is running on this machine.
  local_running: boolean;
  error?: string;
}

export interface LaunchAtLoginStatus {
  supported: boolean;
  enabled: boolean;
}

export interface DesktopUpdateStatus {
  supported: boolean;
  current_version: string;
  latest_version?: string;
  update_available: boolean;
  release_url?: string;
  published_at?: string;
  restarting?: boolean;
}

export type KeepAwakeMode = "display" | "system";

export type KeepAwakeActivityState = "waiting" | "active" | "blocked" | "error";

export interface KeepAwakeStatus {
  supported: boolean;
  enabled: boolean;
  mode: KeepAwakeMode;
  simulate_activity: boolean;
  activity_state?: KeepAwakeActivityState;
  activity_error?: string;
  last_activity_at?: string;
  /** Zero means "until turned off". */
  duration_minutes: number;
  remaining_seconds: number;
  ends_at?: string;
}

export interface KeepAwakeRequest {
  enabled: boolean;
  duration_minutes?: number;
  mode?: KeepAwakeMode;
  simulate_activity?: boolean;
}

export interface SystemDirectoryEntry {
  name: string;
  path: string;
}

export interface SystemDirectoryListing {
  path: string;
  parent_path?: string;
  entries: SystemDirectoryEntry[];
}

export interface Status {
  ok: boolean;
  version: string;
}

export interface RemoteHost {
  id: string;
  name: string;
  host: string;
  port: number;
  user: string;
  key_path?: string;
  ssh_alias?: string;
  remote_addr: string;
  api_token?: string;
  api_token_set?: boolean;
  host_key_fingerprint?: string;
  trusted?: boolean;
  clear_api_token?: boolean;
  // "link" is a machine that connects to this hub itself; the hub knows
  // whether it is connected without probing it.
  kind?: "ssh" | "link";
  online?: boolean;
  version?: string;
  last_seen_at?: string;
  // When the machine last sent the hub its data.
  reported_at?: string;
  // "hub" for the machine serving as the hub, "standby" for one ready to take
  // over from it.
  hub_role?: "hub" | "standby";
  // The computer this entry reaches. Entries that reach the same computer
  // are listed once, as the first of them, with every way of reaching it.
  machine_uid?: string;
  paths?: MachinePath[];
  // "passive" for a linked machine this hub dials because it listens.
  link_mode?: "passive";
}

// One way of reaching a machine: this machine itself, SSH, the machine's own
// link to this hub, or the relay of the hub this machine is linked to.
export interface MachinePath {
  via: "local" | "ssh" | "link" | "passive" | "relay";
  // The entry the path uses; empty for this machine itself.
  host_id?: string;
  name?: string;
  ok: boolean;
  rtt_ms?: number;
  active: boolean;
  error?: string;
}

export interface DevicePairingCode {
  code: string;
  expires_at: string;
  hub_url: string;
  fingerprint?: string;
  join_token: string;
  command: string;
  warning?: string;
}

// A machine that listens, added from its invite (passive link).
export interface PassiveDeviceAdded {
  device: { id: string; name: string };
  replaced: boolean;
  online: boolean;
  passive: { addrs: string[]; fingerprint: string; state?: string; last_error?: string };
}

export type MachineScope = "all" | "local" | string;

export interface MachineTarget {
  id: string;
  name: string;
  kind: "local" | "ssh" | "link";
  trusted: boolean;
  online: boolean;
  version?: string;
  error?: string;
}

export interface HostInfo {
  hostname: string;
  os: string;
  platform: string;
  platform_id?: string;
  kernel?: string;
  arch: string;
  cpu_cores: number;
  boot_time?: number;
}

export interface LoadAverage {
  one: number;
  five: number;
  fifteen: number;
}

export interface DiskUsage {
  mount: string;
  fs_type?: string;
  total: number;
  used: number;
  free: number;
  percent: number;
}

export interface MetricPoint {
  /** Unix time in milliseconds. */
  t: number;
  cpu?: number;
  mem?: number;
  load?: number;
  rx?: number;
  tx?: number;
}

export interface SessionActivity {
  needs_input: number;
  working: number;
  idle: number;
}

/** GET /api/v1/system/metrics on one machine. */
export interface SystemMetrics {
  supported: boolean;
  host: HostInfo;
  collected_at: string;
  interval_seconds: number;
  cpu?: { percent?: number; load?: LoadAverage };
  memory?: { total: number; used: number; percent: number; swap_total?: number; swap_used?: number };
  disks: DiskUsage[];
  network?: { rx_bytes_per_sec: number; tx_bytes_per_sec: number };
  history: MetricPoint[];
  warnings?: string[];
  agentmux_version: string;
  sessions?: SessionActivity;
}

export interface TargetMetadata {
  target_id?: string;
  target_name?: string;
}

export interface FleetOperation {
  key: string;
  method?: "GET" | "POST" | "PUT" | "DELETE" | "PATCH";
  path: string;
  body?: unknown;
}

export interface FleetOperationResult<T = unknown> {
  key: string;
  status: number;
  ok: boolean;
  data?: T;
  error?: string;
  duration_ms: number;
  // Set when the target is offline and data is what it last reported to
  // the hub rather than a live answer.
  reported_at?: string;
}

export interface FleetTargetResult<T = unknown> {
  target: MachineTarget;
  responses: FleetOperationResult<T>[];
}

export interface FleetBatchResult<T = unknown> {
  targets: FleetTargetResult<T>[];
}

export interface FleetSyncPathMapping {
  from: string;
  to: string;
}

export interface FleetSyncResourceResult {
  type: string;
  key: string;
  name: string;
  action: "add" | "exists" | "conflict" | "blocked" | string;
  reason?: string;
  credentials_missing?: boolean;
}

export interface FleetSyncInspection {
  home_dir?: string;
  resources: FleetSyncResourceResult[];
  warnings?: string[];
}

export interface FleetSyncPreview {
  plan_id: string;
  expires_at: string;
  source: MachineTarget;
  destinations: Array<{ target: MachineTarget; inspection: FleetSyncInspection; path_mappings?: FleetSyncPathMapping[]; error?: string }>;
}

export interface FleetSyncApplyResult {
  plan_id: string;
  targets: Array<{ target: MachineTarget; inspection: FleetSyncInspection; error?: string }>;
}

export interface DiscoveredRemoteHost {
  name: string;
  host: string;
  port: number;
  user: string;
  key_path?: string;
  ssh_alias: string;
  source: string;
  proxy_jump?: string;
  proxy_command?: boolean;
}

// Setting up a host from this computer's ~/.ssh/config in hosted mode: the
// desktop app reaches it with this computer's keys once, installs or checks
// AgentMux there and pairs it with the hub, which it then dials itself.
export interface LocalSSHSetupRequest {
  ssh_alias: string;
  host_key_fingerprint?: string;
  join_token: string;
  name?: string;
  // replace: move a machine that belongs to another hub to this one.
  replace?: boolean;
}

export interface LocalSSHSetupResult {
  name: string;
  host_key_fingerprint: string;
  installed: boolean;
  version?: string;
  hub_url: string;
  device_id?: string;
  already_joined?: boolean;
  // confirm_host_key: nothing was done; confirm host_key_fingerprint first.
  confirm_host_key?: boolean;
  // other_hub_url: nothing was changed; the machine belongs to this other
  // hub. Asking again with replace moves it here.
  other_hub_url?: string;
  // unreachable: nothing was done; this computer could not reach the
  // machine's SSH address (host:port), which this is.
  unreachable?: string;
}

export interface RemoteSSHConfigSyncResult {
  hosts: RemoteHost[];
  updated: number;
  unchanged: number;
  unmatched: number;
  ambiguous: number;
}

export interface RemoteTestResult {
  ok: boolean;
  name: string;
  latency_ms: number;
  host_key_fingerprint: string;
  status?: Status;
  installed?: boolean;
}

export interface RemoteImportResult extends RemoteTestResult {
  host: RemoteHost;
}

export interface RemoteUpdateResult extends RemoteTestResult {
  previous_version?: string;
  version?: string;
  platform: string;
  arch: string;
  sha256: string;
  data_path: string;
  database_url?: string;
  backup_path?: string;
}

export class RemoteConnectionError extends Error {
  code?: string;
  fingerprint?: string;

  constructor(message: string, code?: string, fingerprint?: string) {
    super(message);
    this.name = "RemoteConnectionError";
    this.code = code;
    this.fingerprint = fingerprint;
  }
}

export interface AgentChannelBinding {
  id: string;
  type: string;
  name?: string;
  chat_id?: string;
  status?: string;
  config?: Record<string, string>;
}

export interface AgentSchedule {
  id: string;
  name: string;
  cron: string;
  prompt: string;
  enabled: boolean;
}

export interface AgentInstance {
  id: string;
  name: string;
  runtime_id: string;
  desktop_thread_id?: string;
  work_dir?: string;
  workspace_mode?: "shared" | "worktree";
  worktree_base_ref?: string;
  session_backend?: "structured" | "tmux";
  system_prompt?: string;
  default_model?: string;
  default_reasoning_effort?: string;
  default_service_tier?: string;
  default_approval_mode?: string;
  private_chat_mode?: "chat" | "thread" | "group" | "";
  group_chat_mode?: "chat-topic" | "new-topic" | "chat" | "";
  memory_scope?: string;
  env?: Record<string, string>;
  channel_bindings?: AgentChannelBinding[];
  schedules?: AgentSchedule[];
  mcp_servers?: string[];
  skills?: string[];
  clis?: string[];
  enabled: boolean;
  source?: string;
  created_at?: string;
  updated_at?: string;
  target_id?: string;
  target_name?: string;
}

export interface Channel {
  id: string;
  name: string;
  type: string;
  agent_id?: string;
  agent_name?: string;
  default_message_prompt?: string;
  bot_name?: string;
  bot_avatar_url?: string;
  bot_avatar_proxy_url?: string;
  bot_open_id?: string;
  config?: Record<string, string>;
  enabled: boolean;
  state?: string;
  connected?: boolean;
  error?: string;
  started_at?: string;
  connected_at?: string;
  last_checked_at?: string;
  last_heartbeat_at?: string;
  last_event_at?: string;
  last_inbound_at?: string;
  control_capability?: { state: string; error?: string; steer: boolean; interrupt: boolean; threads: boolean; interactions: boolean };
  codex_control_capability?: {
    state: string;
    error?: string;
    experimental_api: boolean;
    threads: boolean;
    steer: boolean;
    interrupt: boolean;
    interactions: boolean;
    deep_link: boolean;
  };
  created_at?: string;
  updated_at?: string;
  target_id?: string;
  target_name?: string;
}

export type AccountRole = "admin" | "member";

// AccountIdentity is the signed-in person a request carries.
export interface AccountIdentity {
  id: string;
  login: string;
  display_name?: string;
  role: AccountRole;
}

// AccountStatus: a pending account is a registration waiting for an
// administrator's approval.
export type AccountStatus = "active" | "disabled" | "pending";

// Account is one person who signs in to the Console.
export interface Account extends AccountIdentity {
  status: AccountStatus;
  has_password: boolean;
  // email: where reset links go once email_verified; google_linked: a
  // Google account signs in to this one. Older daemons leave them out.
  email?: string;
  email_verified?: boolean;
  google_linked?: boolean;
  created_at: string;
  updated_at: string;
  last_sign_in_at?: string;
}

// AccountData counts what an account owns, for the choice to keep it or
// delete it with the account.
export interface AccountData {
  devices: number;
  pairing_codes: number;
  network_cards: number;
  messages: number;
}

// AuthSession says who the Console is and whether it must sign in first.
export interface AuthSession {
  accounts_enabled: boolean;
  setup_available: boolean;
  sign_in_required: boolean;
  authenticated: boolean;
  admin: boolean;
  account?: AccountIdentity;
  sign_in_methods: string[];
  // registration_open: a person without an account can ask for one.
  registration_open?: boolean;
  // accounts_authority: "primary" when this hub follows a primary hub that
  // keeps the accounts (every change is made there), "local" otherwise.
  // Older daemons leave it out.
  accounts_authority?: "local" | "primary";
  // pending_registrations: registrations waiting for approval
  // (administrators only).
  pending_registrations?: number;
  // google_start_url: where a browser goes to sign in with Google, when this
  // AgentMux offers it. password_reset: a forgotten password can be reset
  // by an emailed link.
  google_start_url?: string;
  password_reset?: boolean;
  // device: this machine's own sign-in, reported to the machine itself (its
  // desktop app) only. Older daemons leave it out.
  device?: DeviceAccount;
}

// DeviceAccount is the one account a machine is signed in to. It lives at
// the account authority, so it is the same account on every machine.
export interface DeviceAccount {
  signed_in: boolean;
  account?: AccountIdentity;
  // authority: "local" (this machine keeps the accounts), "primary" (a
  // standby hub; its primary keeps them) or "hub" (a node; its hub keeps
  // them).
  authority: "local" | "primary" | "hub";
  // setup_allowed: the first administrator may be created from here.
  setup_allowed: boolean;
  // saved_accounts: accounts that signed this machine in before, kept on
  // this machine (names only, never a password). Older daemons leave it out.
  saved_accounts?: SavedAccount[];
  // hub_accounts: on a node, the accounts its hub's machines are signed in
  // as, the only ones it may use while linked. hub_unreachable: the node
  // could not ask its hub just now.
  hub_accounts?: HubAccount[];
  hub_unreachable?: boolean;
  // How the account authority lets this machine sign in besides a password.
  google_start_url?: string;
  password_reset?: boolean;
}

// HubAccount is an account a hub machine is signed in as.
export interface HubAccount {
  account: AccountIdentity;
  machine?: string;
}

// DeviceApproval is a machine's request to sign in with an account, waiting
// for a hub signed in as that account to approve it.
export interface DeviceApproval {
  id: string;
  login: string;
  machine: string;
  state: "pending" | "approved" | "denied";
  created_at: string;
  expires_at: string;
}

// SavedAccount is an account the sign-in screen offers again.
export interface SavedAccount {
  login: string;
  display_name?: string;
  last_signed_in_at?: string;
}

// LoginState is what the first sign-in step learns about a login name.
export type LoginState = "registered" | "pending" | "unregistered";

// IdentifyResult answers POST /api/v1/auth/identify.
export interface IdentifyResult {
  login: string;
  state: LoginState;
  // setup_required: no account exists anywhere yet.
  setup_required: boolean;
  registration_open: boolean;
  // email: the person typed an address; for an unregistered one, login is
  // a suggested login name for the new account.
  email?: string;
}

// OwnAccount answers GET /api/v1/auth/account: the signed-in person's
// account as its settings show it.
export interface OwnAccount {
  account: Account;
  google_start_url?: string;
  mail_enabled?: boolean;
}

// PhoneDevice is a phone app signed in to an account, as
// /api/v1/devices/phones lists it. Each is one account session.
export interface PhoneDevice {
  id: string;
  platform: "android" | "ios";
  // name is the phone's model, when the app reports it.
  name?: string;
  os?: string;
  app_version?: string;
  account_id: string;
  account_name?: string;
  signed_in_at: string;
  last_seen_at?: string;
  remote_addr?: string;
  // active: the phone used its session in the last ten minutes.
  active: boolean;
  current?: boolean;
}

// PairedDevice is a machine paired with this hub, as /api/v1/devices lists
// it. Administrators see every device with the account that owns it; a
// member sees their own. A device without an owner belongs to administrators.
export interface PairedDevice {
  id: string;
  name: string;
  hostname?: string;
  os?: string;
  arch?: string;
  version?: string;
  created_at: string;
  last_seen_at?: string;
  owner_account_id?: string;
  owner_account_name?: string;
  online: boolean;
  reported_at?: string;
}

export interface ChannelTask {
  queue_position?: number;
  can_steer?: boolean;
  target_task_id?: string;
  control_card_id?: string;
  id: string;
  channel_id: string;
  conversation_id?: string;
  conversation_key: string;
  chat_id: string;
  user_id: string;
  controller_id: string;
  native_thread_id?: string;
  turn_id?: string;
  status: string;
  error?: string;
  delivery_key?: string;
  delivery_status?: string;
  delivery_attempts?: number;
  delivery_error?: string;
  delivered_at?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
}

export interface ChannelConversation {
  id: string;
  scope: string;
  conversation_key: string;
  chat_id: string;
  chat_type?: string;
  agent_id?: string;
  work_dir?: string;
  native_session_id?: string;
  thread_title?: string;
  title?: string;
  message_count: number;
  active_task?: ChannelTask;
  queued_tasks: number;
  controller_id?: string;
}

export interface ChannelInteraction {
  id: string;
  task_id: string;
  channel_id: string;
  conversation_id?: string;
  conversation_key: string;
  controller_id: string;
  nonce: string;
  status: string;
  request: {
    id: string;
    kind: string;
    title?: string;
    description?: string;
    command?: string;
    cwd?: string;
    reason?: string;
    high_risk?: boolean;
    questions?: Array<{
      id: string;
      header?: string;
      question: string;
      secret?: boolean;
      options?: Array<{ label: string; description?: string }>;
    }>;
  };
  created_at: string;
  expires_at?: string;
}

export type MeetingResponseMode = "stream_text" | "final_text" | "text_voice" | "voice";

export interface MeetingChannel {
  channel_id: string;
  channel_name: string;
  platform: string;
  bot_name?: string;
  agent_name?: string;
  response_mode: MeetingResponseMode;
  state: string;
  connected: boolean;
  error?: string;
  target_id?: string;
  target_name?: string;
}

export interface MeetingInvitation {
  id: string;
  nonce: string;
  channel_id: string;
  channel_name: string;
  platform: string;
  meeting_id?: string;
  meeting_number: string;
  topic: string;
  inviter_name: string;
  state: string;
  last_error?: string;
  greeting_sent?: boolean;
  greeting_warning?: string;
  created_at: string;
  expires_at: string;
  target_id?: string;
  target_name?: string;
}

export interface MeetingJoinResult {
  channel_id: string;
  channel_name: string;
  platform: string;
  meeting_id: string;
  meeting_number: string;
  greeting_sent: boolean;
  greeting_warning?: string;
}

export interface MeetingActor {
  id?: string;
  name?: string;
  participant_type?: string;
  role?: string;
}

export interface MeetingTimelineItem {
  id: string;
  meeting_id: string;
  kind: "chat" | "reaction" | "transcript" | "participant_joined" | "participant_left" | "share_started" | "share_ended" | "bot" | string;
  event_time: string;
  actor?: MeetingActor;
  text?: string;
  message_type?: number;
  share_title?: string;
  share_url?: string;
  visibility?: string;
  turn_id?: string;
}

export interface ActiveMeeting {
  id: string;
  meeting_number?: string;
  topic?: string;
  status: string;
  channel_id: string;
  channel_name: string;
  platform: string;
  bot_name?: string;
  agent_name?: string;
  response_mode: MeetingResponseMode;
  joined_at?: string;
  started_at?: string;
  ended_at?: string;
  last_activity_at?: string;
  participant_count?: number;
  target_id?: string;
  target_name?: string;
}

export interface MeetingTurn {
  id: string;
  meeting_id: string;
  question: string;
  source: string;
  status: string;
  error?: string;
  created_at: string;
  started_at?: string;
  ended_at?: string;
}

export interface MeetingDetail {
  meeting: ActiveMeeting;
  items: MeetingTimelineItem[];
  turns: MeetingTurn[];
  target_id?: string;
  target_name?: string;
}

export interface MeetingStreamEvent {
  type?: "meeting.changed" | "meeting.activity" | "meeting.turn" | "call.changed" | string;
  channel_id?: string;
  meeting_id?: string;
  meeting?: ActiveMeeting;
  // Set on call.changed: a phone call of this Console's machine.
  call?: PhoneCall;
  items?: MeetingTimelineItem[];
  turn?: MeetingTurn;
  created_at?: string;
  target_id?: string;
  target_name?: string;
}

export interface MeetingOverview {
  channels: MeetingChannel[];
  invitations: MeetingInvitation[];
  meetings: ActiveMeeting[];
  warnings?: string[];
}

export interface WeChatSetupBeginResponse {
  qrcode: string;
  qr_url: string;
}

export interface WeChatSetupPollResponse {
  status: "pending" | "scanned" | "need_verify_code" | "verify_code_blocked" | "expired" | "already_bound" | "completed" | "error";
  poll_base_url?: string;
  bot_token?: string;
  base_url?: string;
  account_id?: string;
  owner_user_id?: string;
  error?: string;
}

export interface FeishuSetupBeginResponse {
  device_code: string;
  qr_url: string;
  interval: number;
  expires_in: number;
}

export interface FeishuSetupPollResponse {
  status: "pending" | "completed" | "denied" | "expired" | "error";
  base_url?: string;
  app_id?: string;
  app_secret?: string;
  platform?: "feishu" | "lark";
  owner_open_id?: string;
  slow_down?: boolean;
  error?: string;
}

export interface FeishuAutomationBeginResponse {
  session_id: string;
  qr_payload: string;
  expires_in: number;
}

export interface FeishuAutomationPollResponse {
  status: "pending" | "scanned" | "completed" | "expired";
}

export interface FeishuAutomationResult {
  ok: boolean;
  app_id: string;
  scope_count: number;
  missing_scopes: string[];
  events: string[];
  callbacks: string[];
  published: boolean;
  version_id?: string;
}

export interface Trigger {
  id: string;
  name: string;
  kind: string;
  agent_id?: string;
  agent_name?: string;
  channel_id?: string;
  channel_name?: string;
  chat_id?: string;
  cron_expr?: string;
  prompt?: string;
  event?: string;
  action_type?: string;
  action_target?: string;
  token?: string;
  session_mode?: string;
  enabled: boolean;
  hook_path?: string;
  last_run?: string;
  last_status?: string;
  last_error?: string;
  created_at?: string;
  updated_at?: string;
  target_id?: string;
  target_name?: string;
}

// History search: memory entries and past turns, by keywords
// (docs/architecture/history-search.md).
export interface HistoryMatch {
  id: string;
  kind: "memory" | "summary" | "turn_input" | "turn_answer" | string;
  agent_id?: string;
  memory_scope?: string;
  channel_id?: string;
  chat_id?: string;
  conversation_key?: string;
  user_name?: string;
  time: string;
  snippet: string;
  score: number;
  matched_queries: number[];
  in_time_range?: boolean;
}

export interface HistorySearchRequest {
  agent_id?: string;
  queries: string[];
  around?: { from: string; to: string };
  limit?: number;
}

export interface HistorySearchResult {
  memory: HistoryMatch[];
  originals: HistoryMatch[];
  notes?: string[];
}

export interface MemoryEntry {
  id: string;
  scope: string;
  content: string;
  tags?: string[];
  meta?: Record<string, string>;
  created_at: string;
  updated_at: string;
  target_id?: string;
  target_name?: string;
}

export interface Skill {
  name: string;
  path: string;
  description: string;
  tags?: string[];
  enabled: boolean;
  source?: string;
  target_id?: string;
  target_name?: string;
}

export interface MCPServer {
  name: string;
  transport: string;
  command?: string;
  args?: string[];
  url?: string;
  env?: Record<string, string>;
  enabled: boolean;
  target_id?: string;
  target_name?: string;
}

export interface GuardPolicy {
  id: string;
  tool: string;
  action?: string;
  decision: string;
  priority: number;
  target_id?: string;
  target_name?: string;
}

export interface FrameworkSpec {
  kind: string;
  display: string;
  company?: string;
  kind_type: "cli" | "sdk";
  language?: string;
  packages?: string[];
  bin?: string;
  install_supported: boolean;
  install_requires_npm: boolean;
  update_supported: boolean;
  uninstall_supported?: boolean;
  env_required?: string[];
  supported: boolean;
  note?: string;
  internal_only?: boolean;
  install_platforms?: string[];
}

export interface Framework {
  spec: FrameworkSpec;
  installed: boolean;
  version?: string;
  detail?: string;
  registered: boolean;
  target_id?: string;
  target_name?: string;
  // What install/update will run on that machine after its install settings.
  commands?: { install?: FrameworkCommandPlan; update?: FrameworkCommandPlan };
}

export interface FrameworkCommandPlan {
  command: string;
  // A custom command from the machine's install settings; it must be
  // confirmed (by echoing `command`) before the server runs it.
  custom?: boolean;
  registry?: string;
}

export interface FrameworkInstallOverride {
  registry?: string;
  install_command?: string;
  update_command?: string;
}

export interface FrameworkInstallSettings {
  default_registry?: string;
  frameworks?: Record<string, FrameworkInstallOverride>;
}

export interface FrameworkInstallDefaults {
  kind: string;
  display: string;
  install_command?: string;
  update_command?: string;
  registry_applies: boolean;
}

export interface FrameworkInstallSettingsResponse {
  settings: FrameworkInstallSettings;
  frameworks: FrameworkInstallDefaults[];
}

export interface FrameworkPrereqs {
  node: boolean;
  node_path?: string;
  npm: boolean;
  npm_path?: string;
}

export interface FrameworksResponse {
  prereqs: FrameworkPrereqs;
  frameworks: Framework[];
  warnings?: string[];
}

export interface RuntimeOption {
  value: string;
  label?: string;
}

export interface RuntimeSettings {
  model?: string;
  reasoning_effort?: string;
  service_tier?: string;
  approval_mode?: string;
}

export interface RuntimeSettingsCapabilities {
  models?: RuntimeOption[];
  reasoning_efforts?: RuntimeOption[];
  service_tiers?: RuntimeOption[];
  approval_modes?: RuntimeOption[];
  model_capabilities?: Record<string, {
    reasoning_efforts?: RuntimeOption[];
    service_tiers?: RuntimeOption[];
    variants?: RuntimeSettings[];
  }>;
}

export interface FrameworkRuntimeSettings {
  kind: string;
  defaults: RuntimeSettings;
  capabilities: RuntimeSettingsCapabilities;
}

export type FrameworkSmokeErrorKind =
  | "not_installed"
  | "unauthenticated"
  | "model_not_found"
  | "usage_limit"
  | "rate_limited"
  | "network"
  | "timeout"
  | "unexpected_reply"
  | "cli_outdated"
  | "unknown";

// FrameworkSmokeResult is one "reply ok" test of a framework with a model.
export interface FrameworkSmokeResult {
  kind: string;
  model?: string;
  resolved_model?: string;
  ok: boolean;
  latency_ms: number;
  reply?: string;
  error_kind?: FrameworkSmokeErrorKind;
  error_detail?: string;
  checked_at: string;
}

export type FrameworkHealthStateName = "ok" | "failing" | "usage_limit" | "unknown";
export type FrameworkHealthSource = "test" | "periodic" | "recheck" | "run";

// FrameworkHealthRecord is the health of one framework on one machine.
export interface FrameworkHealthRecord {
  kind: string;
  state: FrameworkHealthStateName;
  reason?: string;
  error_kind?: FrameworkSmokeErrorKind;
  source?: FrameworkHealthSource;
  model?: string;
  checked_at?: string;
  probed_at?: string;
  resets_at?: string;
  consecutive_failures?: number;
  last_ok_at?: string;
}

// FrameworkHealthSettings controls a machine's periodic framework checks.
export interface FrameworkHealthSettings {
  enabled: boolean;
  interval_minutes: number;
}

export interface FrameworkHealthResponse {
  results: FrameworkSmokeResult[];
  // Absent on machines that predate health records.
  records?: FrameworkHealthRecord[];
  checks?: FrameworkHealthSettings;
}

export interface FrameworkTestRequest {
  kind?: string;
  model?: string;
  reasoning_effort?: string;
  service_tier?: string;
  agent_id?: string;
  timeout_seconds?: number;
}

export interface FrameworkAuthStatus extends TargetMetadata {
  kind: string;
  state: "authenticated" | "unauthenticated" | "unknown";
  installed: boolean;
  login_supported: boolean;
  logout_supported?: boolean;
  detail?: string;
  auto_refresh_supported?: boolean;
  expires_at?: string;
  account?: FrameworkAuthAccount;
}

// Who a framework CLI is signed in as. Present only while authenticated, and
// absent when the CLI does not expose its identity (or on older daemons).
export interface FrameworkAuthAccount {
  email?: string;
  user_id?: string;
  name?: string;
  organization?: string;
  plan?: string;
  method?: string;
  region?: string;
}

export interface FrameworkLoginResult {
  kind: string;
  session_id: string;
  login_url: string;
  verification_code?: string;
  input_required?: boolean;
}

export interface FrameworkLoginSessionStatus {
  session_id: string;
  active: boolean;
  state: "starting" | "waiting" | "succeeded" | "failed" | "cancelled" | "unknown";
  error?: string;
}

export interface FrameworkInstallResult {
  kind: string;
  action: "install" | "update" | "uninstall";
  ok: boolean;
  command?: string;
  log?: string;
  version?: string;
  error?: string;
  // Set when the action succeeded with a problem worth reading, such as a
  // package manager that exited non-zero after upgrading the CLI.
  warning?: string;
}

// A framework install, update or uninstall running in the background on one
// machine (GET/POST /api/v1/frameworks/operations).
export interface FrameworkOperationJob {
  id: string;
  kind: string;
  action: "install" | "update" | "uninstall";
  state: "running" | "succeeded" | "failed";
  progress: { phase: string; detail?: string; percent: number };
  log?: string;
  result?: FrameworkInstallResult;
  started_at: string;
  updated_at: string;
  finished_at?: string;
}

export interface FrameworkUpdateCheck {
  kind: string;
  display?: string;
  installed: boolean;
  current_version?: string;
  latest_version?: string;
  update_available: boolean;
  checked_at?: string;
  error?: string;
  /** The CLI does not run, but its update command can reinstall it in place. */
  repairable?: boolean;
  /** The application that ships and updates this copy, e.g. "ChatGPT.app". */
  managed_by?: string;
}

export interface CLIManagedTool {
  spec: {
    id: string;
    name: string;
    bin: string;
    package: string;
    registry?: string;
	    note?: string;
	    login_supported?: boolean;
	    uninstall_supported: boolean;
	    internal_only?: boolean;
    linked_skills?: CLILinkedSkillSpec[];
  };
  installed: boolean;
  path?: string;
  version?: string;
  detail?: string;
  linked_skills?: CLILinkedSkillStatus[];
  target_id?: string;
  target_name?: string;
}

export interface CLILinkedSkillSpec {
  id: string;
  name: string;
  source?: string;
  match_cli_version?: boolean;
  version_policy_label?: string;
  note?: string;
}

export interface CLILinkedSkillStatus {
  spec: CLILinkedSkillSpec;
  installed: boolean;
  in_sync: boolean;
  path?: string;
  version?: string;
  detail?: string;
}

export interface CLILinkedSkillResult {
  id: string;
  ok: boolean;
  command?: string;
  log?: string;
  path?: string;
  version?: string;
  error?: string;
}

export interface CLIInstallResult {
  id: string;
  action: "install" | "update" | "uninstall" | "sync-skills";
  ok: boolean;
  command?: string;
  log?: string;
  version?: string;
  linked_skills?: CLILinkedSkillResult[];
  error?: string;
}

export interface CLIUpdateCheck {
  id: string;
  installed: boolean;
  current_version?: string;
  latest_version?: string;
  update_available: boolean;
  checked_at?: string;
  error?: string;
}

export interface BundleComponentSpec {
  kind: "cli" | "framework";
  id: string;
  name: string;
}

export interface ToolBundle {
  spec: {
    id: string;
    name: string;
    note?: string;
    internal_only?: boolean;
    install_platforms?: string[];
    components: BundleComponentSpec[];
  };
  installed: boolean;
  ready_components: number;
  total_components: number;
  components: Array<{
    spec: BundleComponentSpec;
    installed: boolean;
    ready: boolean;
    version?: string;
    detail?: string;
  }>;
  detail?: string;
  target_id?: string;
  target_name?: string;
}

export interface BundleComponentResult {
  kind: "cli" | "framework";
  id: string;
  ok: boolean;
  skipped?: boolean;
  version?: string;
  command?: string;
  log?: string;
  error?: string;
}

export interface BundleInstallResult {
  id: string;
  ok: boolean;
  components?: BundleComponentResult[];
  error?: string;
}

export interface CLIAuthStatus {
  id: string;
  state: "authenticated" | "unauthenticated" | "setup_required" | "unknown";
  installed: boolean;
  login_supported: boolean;
  detail?: string;
}

export interface CLIAuthSession {
  id: string;
  session_id: string;
  phase: "checking" | "setup" | "login" | string;
  state: "starting" | "waiting" | "succeeded" | "failed" | "cancelled";
  login_url?: string;
  verification_code?: string;
  error?: string;
  started_at?: string;
  updated_at?: string;
}

export interface OperationProgress {
  phase: string;
  detail?: string;
  percent: number;
  started_at?: number;
  // The command's output so far, when the operation reports it.
  log?: string;
}

export interface TTSVoice {
	id: string;
	name: string;
	notes?: string;
}

export interface TTSModel {
	id: string;
	name: string;
	description: string;
	languages: string[];
	parameters?: string;
	download_bytes: number;
	license: string;
	engine: string;
	recommended?: boolean;
	voices: TTSVoice[];
	installed: boolean;
	downloading?: boolean;
}

export interface TTSRuntimeStatus {
	version: string;
	supported: boolean;
	installed: boolean;
	download_bytes?: number;
	platform: string;
}

export interface TTSCatalogStatus {
	models: TTSModel[];
	runtime: TTSRuntimeStatus;
}

export interface MarketplaceSkill {
  name: string;
  description: string;
  category?: string;
  source: string;
  repo: string;
  path: string;
  url?: string;
  trusted: boolean;
  installed: boolean;
}

export interface WorkspaceInitResult {
  work_dir: string;
  base_work_dir?: string;
  workspace_mode?: string;
  worktree_branch?: string;
  created?: string[];
  updated?: string[];
  warnings?: string[];
  runtime_id?: string;
  agent_id?: string;
}

export interface ToolsResponse {
  cli: CLIManagedTool[];
  bundles: ToolBundle[];
  frameworks: Framework[];
  skills: Skill[];
  mcp: MCPServer[];
  marketplace: MarketplaceSkill[];
  warnings?: string[];
}

export interface AgentSession {
  provider_id: string;
  surface: string;
  session_id: string;
  native_session_id?: string;
  source_kind?: string;
  originator?: string;
  title?: string;
  summary?: string;
  project_dir?: string;
  created_at?: string;
  last_active_at?: string;
  source_path?: string;
  resume_command?: string;
  file_backed: boolean;
  message_count: number;
  messages_partial?: boolean;
  available: boolean;
  status_message?: string;
  origin?: "local" | "channel" | string;
  agent_id?: string;
  agent_name?: string;
  channel_id?: string;
  channel_name?: string;
  channel_type?: string;
  conversation_id?: string;
  conversation_key?: string;
  chat_id?: string;
  chat_type?: string;
  can_chat?: boolean;
	run_status?: string;
	can_stop?: boolean;
	active_task_id?: string;
  terminal_backend?: string;
  terminal_available?: boolean;
  terminal_attach_command?: string;
  target_id?: string;
  target_name?: string;
}

export interface TerminalSessionView {
  info: {
    backend: string;
    session_id: string;
    attach_command?: string;
    available: boolean;
  };
  snapshot: string;
}

export interface ChannelFeedback {
  id: string;
  task_id: string;
  channel_id: string;
  conversation_id?: string;
  user_id: string;
  semantic: "positive" | "progress" | "negative";
  reason?: string;
  comment?: string;
  created_at: string;
  updated_at: string;
  target_id?: string;
  target_name?: string;
}

export interface FeedbackReport {
  items: ChannelFeedback[];
  counts: Record<"positive" | "progress" | "negative", number>;
  total: number;
}

export interface OrchestrationTask {
	id: string;
	orchestration_id?: string;
	agent_id: string;
  input: string;
  depends_on?: string[];
  status: string;
  output?: string;
  error?: string;
  invocation_id?: string;
  conversation_id?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
}

// "channel" is a channel bound to the agent's brain. The daemon derives it from
// the binding on every read and never stores it.
export type SuperAgentSourceKind = "feishu_message" | "feishu_doc" | "slack_message" | "email" | "github_webhook" | "callback" | "channel";

export interface SuperAgentWorker {
  id: string;
  label?: string;
  host_id?: string;
  agent_id: string;
  capabilities?: string;
  // Overrides the tier derived from the worker's framework and model.
  cost_tier?: CostTier;
}

export type CostTier = "low" | "medium" | "high";

// A machine an agent may launch workers on, besides the one it lives on.
// SuperAgentMachine is a working directory for an agent's workers besides
// this machine's default one. An empty host_id is this machine. id names it on
// the router's roster; the server assigns it.
export interface SuperAgentMachine {
  id?: string;
  host_id: string;
  dir?: string;
  capabilities?: string;
}

export interface SuperAgentMachineStatus {
  host_id: string;
  name?: string;
  available: boolean;
  runtimes?: string[];
  tools?: Record<string, string[]>;
  detail?: string;
}

export interface SuperAgentSource {
  id: string;
  kind: SuperAgentSourceKind;
  name?: string;
  enabled: boolean;
  allowed_actors: string[];
  config: Record<string, string>;
}

// Who a GitHub token signs in as. Scopes are a classic or OAuth token's; a
// fine-grained token has permissions instead and lists none.
export interface GitHubAccount {
  login: string;
  name?: string;
  avatar_url?: string;
  scopes: string[];
  classic: boolean;
  // Repositories the account can reach, most recently pushed first.
  repos?: GitHubRepo[];
  repos_truncated?: boolean;
}

export interface GitHubRepo {
  full_name: string;
  private: boolean;
  can_push: boolean;
}

// Who is signed in to the GitHub CLI on this computer, and the repositories
// they administer. Only the local Console can read it.
export interface GitHubOperator {
  installed: boolean;
  login?: string;
  repos: string[];
  error?: string;
}

// The agent account's sign-in, run by the GitHub CLI in a profile of its own.
// token is present once, on the first poll after it succeeds.
export interface GitHubAgentLogin extends CLIAuthSession {
  token?: string;
}

// A token to check: the one the form holds, or, when it shows a saved token
// redacted, the stored token of this Super Agent's trigger.
export interface GitHubAccountRequest {
  token: string;
  api_base?: string;
  super_agent_id?: string;
  source_id?: string;
}

// Where GitHub deliveries reach this daemon from this machine, and whether its
// API asks for credentials.
export interface SuperAgentGitHubSetup {
  local_url: string;
  api_protected: boolean;
}

// One model setting for auto workers of a framework. Empty model, effort or
// service tier keep what the framework's plain worker uses; use tells the
// router what work it is for.
export interface SuperAgentWorkerProfile {
  id: string;
  runtime_id: string;
  model?: string;
  reasoning_effort?: string;
  service_tier?: string;
  use?: string;
  cost_tier?: "" | "low" | "medium" | "high";
}

// An agent. AgentMux has one kind: router_agent_id is its brain, the Agent
// instance whose framework, model and approval mode answer. An agent made as
// one shares its id with its brain.
export interface SuperAgent extends TargetMetadata {
  id: string;
  name: string;
  description?: string;
  // "preset:<id>" for a built-in portrait or an image data: URL. Empty shows
  // the portrait of the bot the agent answers through.
  avatar?: string;
  router_runtime?: string;
  router_agent_id: string;
  router_prompt?: string;
  // The operator's own text for built-in prompt parts, by part id.
  prompts?: Record<string, SuperAgentPrompt>;
  max_concurrency: number;
  workers: SuperAgentWorker[];
  auto_workers?: boolean;
  worker_runtimes?: string[];
  auto_worker_dir?: string;
  auto_worker_approval_mode?: string;
  worker_machines?: SuperAgentMachine[];
  // The operator's model settings for auto workers of a framework. Each adds
  // roster entries auto:<framework>/<id>, so the router matches the model and
  // effort to the work.
  worker_profiles?: SuperAgentWorkerProfile[];
  // A framework whose fresh worker reviews each finished turn of a local
  // worker in a git worktree; empty is off.
  review_runtime?: string;
  // What AgentMux does with the signals it derives from running Tickets:
  // observe (empty) records them, act also wakes the brain, off does neither.
  supervision?: "" | "observe" | "act" | "off";
  // How a Feishu request shows the work it started: text (empty) or card edit
  // the agent's reply in place beside a status reaction, reaction keeps only
  // the reaction, off shows neither.
  progress?: "" | "text" | "card" | "reaction" | "off";
  // When work needs the requester's approval before it starts: off (empty),
  // always, or above a cost tier.
  plan_approval?: "" | "off" | "always" | "above_low" | "above_medium";
  // Lets a Ticket's worker start helpers on other workers of the roster.
  dispatch?: boolean;
  // Publishes the agent over A2A at its card's address (core.SuperAgent.A2A).
  a2a?: boolean;
  // People whose turns teach memory without a "from:" tag, in the
  // triggers' identities. Console requests are always the owner's.
  memory_owners?: string[];
  // Whether the brain is shown the shared library's memory topics: on
  // (empty) or off. The library's instructions and skills are not affected.
  shared_memory?: "" | "off";
  // How the brain's memory forgets: a topic unopened and unchanged for
  // cool_after_days (30) moves to memory/cold/; a cold one is deleted after
  // delete_after_days, never when that is 0 or unset.
  memory_forgetting?: { disabled?: boolean; cool_after_days?: number; delete_after_days?: number };
  // A short report of the day, written by the brain once a day.
  daily_report?: SuperAgentDailyReport;
  // Rules for messages the agent sends without a person asking in that turn.
  delivery?: SuperAgentDelivery;
  sources: SuperAgentSource[];
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
}

// When an agent writes its daily report and where it goes. at is "HH:MM"
// (09:00 when empty), timezone an IANA zone (the daemon's when empty), to a
// place such as chat:<id> or person:<login> (empty keeps it in the activity).
// always sends one on a day with nothing to say.
export interface SuperAgentDailyReport {
  enabled: boolean;
  at?: string;
  timezone?: string;
  to?: string;
  always?: boolean;
}

// An agent's rules for messages it sends on its own: Ticket reports,
// follow-ups, supervision and replies to events nobody addressed to it.
// Replies to a person's message always go at once. Each rule is off when unset.
export interface SuperAgentDelivery {
  // "HH:MM" in time_zone; a start after the end crosses midnight.
  quiet_start?: string;
  quiet_end?: string;
  // IANA name; empty is the machine's own zone.
  time_zone?: string;
  // Messages per chat or recipient per day; 0 is no cap.
  daily_cap?: number;
  // Hold a message until its chat has been quiet this long.
  quiet_chat_minutes?: number;
  // What happens to messages quiet hours or the cap held: queue (empty) sends
  // them when the window opens, digest folds them into one message per chat.
  held?: "" | "queue" | "digest";
  // One message per day about one item in one state.
  once_per_day?: boolean;
}

export interface SuperAgentHeldMessage {
  id: string;
  recipient: string;
  source_id: string;
  text: string;
  reason: "quiet_hours" | "daily_cap" | "chat_active" | "behind_held";
  item?: string;
  ticket_id?: string;
  trigger_id?: string;
  held_at: string;
  until?: string;
  attempts?: number;
  last_error?: string;
}

export interface SuperAgentDroppedMessage {
  recipient: string;
  text: string;
  reason: string;
  ticket_id?: string;
  at: string;
}

// An operator's text for one built-in prompt part. base is the version of the
// default it was written against.
export interface SuperAgentPrompt {
  text: string;
  base?: string;
}

// One built-in piece of what an agent's router, chat brain or workers are told.
// text is the default; an agent may carry its own text for an editable part,
// and that text must keep the placeholders listed.
export interface SuperAgentPromptPart {
  id: string;
  role: "router" | "chat" | "worker";
  editable: boolean;
  placeholders?: string[];
  text: string;
  version: string;
}

// A router agent is made only to route: the host runs it read-only and gives it
// no tools but the MCP servers listed here.
export interface SuperAgentRouter {
  id: string;
  name: string;
  runtime_id: string;
  // Empty values are the framework's defaults. A service tier such as
  // "priority" is the framework's fast mode.
  model?: string;
  reasoning_effort?: string;
  service_tier?: string;
  // What the router may do without asking. Empty keeps a saved router's mode
  // and gives a new one its framework's default.
  approval_mode?: string;
  mcp_servers: string[];
  used_by?: { id: string; name: string }[];
  created_at?: string;
  updated_at?: string;
}

export interface SuperAgentRouterFramework {
  runtime_id: string;
  can_route: boolean;
  mcp_servers: boolean;
  // The approval modes its routers may run in; empty when AgentMux does not
  // know the framework's modes.
  approval_modes?: string[];
  default_approval_mode?: string;
  reason?: string;
}

export interface SuperAgentRouterList {
  routers: SuperAgentRouter[];
  frameworks: SuperAgentRouterFramework[];
  mcp_servers: string[];
}

export interface SuperAgentSetupResult {
  conversation_id: string;
  reply: string;
  draft: SuperAgent;
  missing_secrets: { source_id: string; key: string }[];
  problems: string[];
}

export interface SuperAgentTrigger {
  id: string;
  source_id?: string;
  source_kind: string;
  // The conversation the event belongs to, such as feishu:<channel>:<chat>:<root>.
  thread_key?: string;
  // Set for events AgentMux raised itself: ticket_update, timer, supervision, plan.
  kind?: string;
  // Where replies go; Feishu and channel events name their chat.
  reply?: { channel_id?: string; chat_id?: string; message_id?: string } & Record<string, unknown>;
  // What the agent said back to the thread about this event.
  answer?: string;
  actor?: string;
  actor_name?: string;
  // The sender's portrait URL, when the platform has one.
  actor_avatar?: string;
  title?: string;
  text: string;
  disposition: string;
  reason?: string;
  ticket_id?: string;
  received_at: string;
  updated_at?: string;
}

export interface SuperAgentTicket {
  id: string;
  source_id?: string;
  source_kind?: string;
  thread_key?: string;
  trigger_id?: string;
  // The event whose work the ticket belongs to: its own trigger, or the
  // request of the ticket whose news started it.
  request_id?: string;
  reply?: { channel_id?: string; chat_id?: string; message_id?: string } & Record<string, unknown>;
  title: string;
  actor?: string;
  instructions?: string;
  worker: SuperAgentWorker;
  status: "queued" | "running" | "ready" | "failed" | "stopped";
  output?: string;
  error?: string;
  reply_error?: string;
  // Set from the end of a turn until the brain has taken its report.
  unreported?: boolean;
  // What the brain said done means, and how long it expected a turn to take.
  done_when?: string[];
  expect_minutes?: number;
  // What supervision noticed; one without cleared_at still holds.
  signals?: SuperAgentTicketSignal[];
  // The brain's verdicts, oldest first, and how often it sent the work back.
  reviews?: SuperAgentTicketReview[];
  rework_rounds?: number;
  // The latest independent review of the Ticket's work.
  auto_review?: SuperAgentAutoReview;
  // Set when AgentMux ran the Ticket somewhere other than where the brain
  // named (machine_policy flexible).
  placement?: SuperAgentTicketPlacement;
  // The directory the worker writes in; held_since is set while the Ticket
  // holds it. An isolated worker has its own copy and holds nothing.
  workspace?: { host_id?: string; dir?: string; isolated?: boolean; held_since?: string };
  // Sub-tasks its worker handed to other workers, oldest first.
  helpers?: SuperAgentHelper[];
  // Tickets it waits for, and the one whose last commit its worktree starts from.
  depends_on?: string[];
  base_ticket?: string;
  // Set on each attempt of a race: several tickets at the same work, of
  // which the brain keeps one.
  race?: SuperAgentTicketRace;
  created_at?: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
}

// Tickets the brain proposed together, waiting for the requester's approval.
export interface SuperAgentPlan {
  id: string;
  super_agent_id: string;
  title: string;
  summary?: string;
  requester?: string;
  requester_name?: string;
  thread_key: string;
  tickets: SuperAgentPlanItem[];
  tier: CostTier;
  status: "pending" | "approved" | "declined" | "expired";
  decided_by?: string;
  note?: string;
  ticket_ids?: string[];
  created_at: string;
  decided_at?: string;
  // The Feishu card that asks for a decision, when AgentMux sent one.
  card?: { channel_id: string; chat_id: string; message_id: string };
  // The brain's reply to the event, shown at the top of the card.
  reply?: string;
}

export interface SuperAgentPlanItem {
  ref?: string;
  title: string;
  worker_id: string;
  instructions?: string;
  done_when?: string[];
  depends_on?: string[];
  machine_policy?: string;
  // Set when the item is a race; worker_id is then empty.
  attempts?: { worker_id: string; approach?: string }[];
  tier: CostTier;
  where: string;
  placed_worker_id?: string;
}

// One daily report of an agent: the brain's account of a day in parts, and
// what people decided about its lessons.
export interface SuperAgentReport {
  id: string;
  super_agent_id: string;
  trigger_id?: string;
  title: string;
  from: string;
  to: string;
  zone?: string;
  created_at: string;
  // Set until the brain has written the report; only recorded tasks are there.
  pending?: boolean;
  summary?: string;
  tasks?: SuperAgentReportTask[];
  lessons?: SuperAgentReportLesson[];
  needs_attention?: SuperAgentReportAttention[];
  other?: string[];
  // The report as plain text; the whole report when it has no parts.
  text?: string;
  // The brain could not write the report: text is what AgentMux recorded.
  facts?: boolean;
  sent_to?: string;
  send_error?: string;
  card?: { channel_id: string; chat_id: string; message_id: string };
}

export interface SuperAgentReportTask {
  title: string;
  status: "done" | "in_progress" | "waiting" | "failed" | "stopped";
  detail?: string;
  next?: string;
  ticket_ids?: string[];
  // Added by AgentMux from its records because the brain left the Ticket out.
  recorded?: boolean;
}

export interface SuperAgentReportLesson {
  id: string;
  kind?: "rule" | "procedure" | "preference" | "fact" | "lesson";
  // The rule itself in a sentence; when it applies, what to do, and why.
  title: string;
  when?: string;
  detail?: string;
  why?: string;
  source?: string;
  file?: string;
  // proposed: in nobody's memory yet; saved: already in the brain's memory.
  status: "proposed" | "saved" | "confirmed" | "rejected";
  decided_by?: string;
  decided_at?: string;
}

export interface SuperAgentReportAttention {
  title: string;
  who?: string;
  detail?: string;
  action?: string;
  ticket_ids?: string[];
}

// A requester's remembered approval: their work up to tier starts without a plan.
export interface SuperAgentTrust {
  requester: string;
  requester_name?: string;
  tier: CostTier;
  approved_by?: string;
  at: string;
}

// A directory a running Ticket holds, on a machine this agent's workers use.
export interface SuperAgentWorkspaceClaim {
  ticket_id: string;
  title: string;
  agent_id: string;
  host_id?: string;
  machine: string;
  dir: string;
  since: string;
}

export interface SuperAgentTicketPlacement {
  policy: string;
  requested_worker_id: string;
  worker_id: string;
  host_id?: string;
  machine?: string;
  reason: string;
  at: string;
}

// The health record of one framework on one machine of an agent's roster;
// an empty host_id is this machine.
export interface SuperAgentRuntimeHealth {
  host_id?: string;
  runtime: string;
  state: "ok" | "failing" | "usage_limit" | "unknown";
  reason?: string;
  resets_at?: string;
}

export interface SuperAgentHelper {
  id: string;
  worker_id: string;
  title?: string;
  instructions: string;
  status: "running" | "done" | "failed" | "stopped";
  // The helper's final answer, once done.
  result?: string;
  error?: string;
  created_at: string;
  finished_at?: string;
}

export interface SuperAgentTicketSignal {
  kind: "stalled" | "orphaned";
  detail: string;
  since: string;
  at: string;
  woke_at?: string;
  cleared_at?: string;
}

export interface SuperAgentTicketReview {
  verdict: "accepted" | "rework" | "needs_user";
  checks?: Array<{ criterion: string; met: boolean; evidence?: string }>;
  note?: string;
  round?: number;
  // Why AgentMux did not carry the review out, such as a rework past the limit.
  refused?: string;
  at: string;
  // A person's review from the Console, with notes on lines of the change.
  by?: string;
  notes?: SuperAgentReviewNote[];
}

// A person's note on one line of a Ticket's change; side "old" numbers a
// removed line in the old version.
export interface SuperAgentReviewNote {
  file: string;
  line: number;
  side?: "new" | "old";
  code?: string;
  text: string;
}

// A Ticket's change as the Console shows it.
export interface SuperAgentTicketDiff {
  ticket_id: string;
  base?: string;
  head?: string;
  truncated?: boolean;
  unavailable?: string;
  files: Array<{
    path: string;
    status: "modified" | "added" | "deleted" | "renamed";
    binary?: boolean;
    hunks: Array<{ header: string; lines: Array<{ kind: "context" | "add" | "del"; old?: number; new?: number; text: string }> }>;
  }>;
}

// A ticket's place in a race. The fields up to comparison are the race's and
// the same on every attempt; outcome, reason and archive are the attempt's.
export interface SuperAgentTicketRace {
  id: string;
  title: string;
  attempt: number;
  of: number;
  approach?: string;
  attempts: string[];
  base_commit?: string;
  deadline: string;
  state: "racing" | "judging" | "needs_user" | "decided";
  judging_at?: string;
  judged_because?: "all_finished" | "deadline";
  winner?: string;
  decided_at?: string;
  comparison?: SuperAgentAutoReview;
  outcome?: "won" | "lost";
  reason?: string;
  // Where a losing attempt's unpushed work was saved.
  archive?: string;
}

export interface SuperAgentAutoReview {
  runtime: string;
  findings?: string;
  // The reviewer's own counts; -1 when it gave none.
  count: number;
  blocking: number;
  error?: string;
  at: string;
}

export interface FeishuChat {
  chat_id: string;
  name: string;
  description?: string;
  external?: boolean;
  // Set for the authorizing person's groups: whether the bot is in it too.
  bot_in?: boolean;
}

export interface FeishuUser {
  open_id: string;
  name?: string;
  email?: string;
  department?: string;
  chat_ids?: string[];
}

export interface FeishuChatList {
  items: FeishuChat[];
  truncated?: boolean;
}

export interface FeishuUserList {
  items: FeishuUser[];
  truncated?: boolean;
  warnings?: string[];
}

// FeishuScopeRequest is how to request a scope Feishu said the channel's app
// lacks. Any one of the scopes is enough.
export interface FeishuScopeRequest {
  scopes: string[];
  apply_url: string;
  // "user" when the scope is missing for the authorizing person, who then
  // authorizes again once the app has it.
  token_type?: string;
}

// FeishuUserAuth is who authorized a Feishu channel's app as themselves.
// Missing names scopes their authorization lacks; apply_url enables them.
export interface FeishuUserAuth {
  open_id: string;
  name?: string;
  scopes?: string[];
  missing?: string[];
  apply_url?: string;
}

export interface FeishuUserAuthStart {
  session_id: string;
  verification_url: string;
  user_code?: string;
  expires_in: number;
  interval: number;
}

export interface FeishuUserAuthPoll {
  status: "pending" | "slow_down" | "completed" | "denied" | "expired";
  user?: FeishuUserAuth;
}

// FeishuScopeStatus is what a Feishu channel's app still needs, for itself
// (tenant) and for the people who authorize it (user). Missing scopes are not
// requested yet and apply_url requests them; pending ones wait for an admin.
export interface FeishuScopeGap {
  missing?: string[];
  pending?: string[];
  apply_url?: string;
}

export interface FeishuScopeStatus {
  tenant: FeishuScopeGap;
  user: FeishuScopeGap;
}

export interface FeishuAddBotResult {
  added: boolean;
  // The group's owner or an admin must approve new members first.
  pending?: boolean;
}

export interface SlackChat {
  chat_id: string;
  name: string;
  description?: string;
  is_private?: boolean;
  bot_in?: boolean;
}

export interface SlackUser {
  user_id: string;
  name?: string;
  display_name?: string;
  email?: string;
  avatar?: string;
  chat_ids?: string[];
}

export interface SlackChatList {
  items: SlackChat[];
  truncated?: boolean;
}

export interface SlackUserList {
  items: SlackUser[];
  truncated?: boolean;
  warnings?: string[];
}

export interface SlackScopeStatus {
  granted?: string[];
  missing?: string[];
  bot_name?: string;
  team?: string;
}

export interface SlackVerifyResult {
  ok: boolean;
  bot_ok: boolean;
  socket_ok: boolean;
  bot_name?: string;
  bot_user_id?: string;
  team?: string;
  team_url?: string;
  granted_scopes?: string[];
  missing_scopes?: string[];
  bot_error?: string;
  socket_error?: string;
}

// SuperAgentTimer is a wake-up an agent set for itself on a thread. A
// follow-up is done once it has fired.
export interface SuperAgentTimer {
  id: string;
  kind: string;
  status: "active" | "done" | "cancelled";
  thread_key: string;
  ticket_id?: string;
  // A short name for the follow-up; one set before titles has none.
  title?: string;
  note: string;
  due_at: string;
  fired_at?: string;
  created_at?: string;
  updated_at?: string;
}

// SuperAgentWork is what every agent on one machine is doing: the events
// still with a router, the Tickets in hand and lately finished, and the
// follow-ups the routers set for themselves.
export interface SuperAgentWork {
  routing: SuperAgentRoutingItem[];
  tickets: SuperAgentWorkTicket[];
  timers: SuperAgentWorkTimer[];
  // Absent from a machine on a build that does not send them yet.
  events?: SuperAgentWorkEvent[];
}

// SuperAgentTaskRow is one finished task in one line: the Tickets that
// belong together, keyed by the id of the first.
export interface SuperAgentTaskRow {
  key: string;
  title: string;
  requester?: string;
  super_agent_id: string;
  super_agent_name: string;
  started_at: string;
  ended_at: string;
  tally: { total: number; running: number; queued: number; done: number; failed: number; stopped: number };
}

// SuperAgentTaskPage is a page of one machine's finished tasks, newest
// first, and how many match the query in all.
export interface SuperAgentTaskPage {
  tasks: SuperAgentTaskRow[];
  total: number;
}

// An event a router delivered to a Ticket that was already there: a later
// message for its worker, or the result of the Ticket from_ticket_id names.
export interface SuperAgentWorkEvent {
  id: string;
  super_agent_id: string;
  source_kind: string;
  kind?: string;
  thread_key: string;
  actor_name?: string;
  text: string;
  ticket_id: string;
  from_ticket_id?: string;
  received_at: string;
}

// An event a router has yet to decide on; routing is true while the router
// reads it, otherwise it waits its turn on its thread.
export interface SuperAgentRoutingItem {
  id: string;
  super_agent_id: string;
  super_agent_name: string;
  source_kind: string;
  kind?: string;
  thread_key: string;
  actor?: string;
  actor_name?: string;
  title?: string;
  text: string;
  ticket_id?: string;
  routing: boolean;
  received_at: string;
}

export interface SuperAgentWorkTicket extends SuperAgentTicket {
  super_agent_id: string;
  super_agent_name: string;
  // Where the worker runs; empty is the agent's own machine.
  machine_name?: string;
  pending_inputs?: number;
  // The message the Ticket came from and who sent it, where still known.
  request?: string;
  requester_name?: string;
  // Set when an event from AgentMux started the Ticket: the event's kind,
  // the Ticket it was about and the follow-up that came due.
  origin_kind?: string;
  origin_ticket_id?: string;
  origin_timer_id?: string;
}

export interface SuperAgentWorkTimer extends SuperAgentTimer {
  super_agent_id: string;
  super_agent_name: string;
  ticket_title?: string;
  // The Ticket the router was handling when it set a follow-up that names none.
  from_ticket_id?: string;
}

// One machine's answer for the work page: its work, or why it has none.
export interface MachineWork extends TargetMetadata {
  work?: SuperAgentWork;
  error?: string;
}

// An earlier version of one of an agent's memory files, kept outside its home.
export interface SuperAgentMemoryVersion {
  id: string;
  file: string;
  at: string;
  cause: string;
  size: number;
  content?: string;
}

// One topic of an agent's memory: hot (in memory/, its line shown with every
// event) or cold (in memory/cold/), and how the brain has used it.
export interface SuperAgentMemoryTopic {
  file: string;
  line?: string;
  cold: boolean;
  kept?: boolean;
  bytes: number;
  used_at?: string;
  reads: number;
  cold_since?: string;
  cools_at?: string;
  deleted_at?: string;
}

// An agent's memory by tier. forgetting: unused topics go cold now; reason
// says why they do not.
export interface SuperAgentMemoryTiers {
  topics: SuperAgentMemoryTopic[];
  forgetting: boolean;
  reason?: string;
  cool_after_days: number;
  delete_after_days: number;
}

// An agent's PERSONA.md. seed: still what AgentMux wrote, not shown to the
// agent; summary: its first paragraph, the card description's default.
export interface SuperAgentPersona {
  text: string;
  seed: boolean;
  summary?: string;
}

// One thing waiting on the signed-in person, from the "Needs you" list.
export interface NeedsYouItem {
  kind: "plan" | "questions" | "ask" | "decision" | "paused_thread" | "contact_request";
  id: string;
  title: string;
  detail?: string;
  waiting: string;
  where?: string;
  since: string;
  action: "approve" | "answer" | "reply" | "extend" | "accept";
  agent_id?: string;
  agent_name?: string;
  ticket_id?: string;
  // The Ticket a decision belongs to: its state, what its worker was asked
  // and which worker did it.
  ticket_status?: string;
  ticket_ask?: string;
  worker?: string;
  // Where it waits, as a kind (feishu, slack, chat, github, email, console)
  // and a name, for wording it in the viewer's language.
  place_kind?: string;
  place_name?: string;
}

// One question the brain put to people, with options; answer and choice
// (from 1) once someone answered.
export interface SuperAgentQuestion {
  question: string;
  options?: string[];
  answer?: string;
  choice?: number;
  answered_by?: string;
  answered_at?: string;
}

// A post with questions that waits for answers.
export interface SuperAgentQuestionAsk {
  id: string;
  place: string;
  on_behalf_of: string;
  text: string;
  questions: SuperAgentQuestion[];
  asked_at: string;
}

export interface SuperAgentActivity {
  tickets: SuperAgentTicket[];
  triggers: SuperAgentTrigger[];
  workers: Array<{ worker_id: string; available: boolean; detail?: string; runtime_id?: string }>;
  machines?: SuperAgentMachineStatus[];
  // Each roster framework's health, per machine.
  runtime_health?: SuperAgentRuntimeHealth[];
  // Directories Tickets hold now: this agent's first, then other agents' on
  // the same machines.
  workspace_claims?: SuperAgentWorkspaceClaim[];
  // Each roster entry's cost tier by roster id, the agent's plans (newest
  // first) and its remembered approvals.
  cost_tiers?: Record<string, CostTier>;
  plans?: SuperAgentPlan[];
  trust?: SuperAgentTrust[];
  // Posts with questions still waiting for answers.
  questions?: SuperAgentQuestionAsk[];
  sources: Record<string, { last_event_at?: string; last_error?: string; last_error_at?: string; warning?: string }>;
  // Timers still set come first, then those that fired or were cancelled
  // lately. timer_warning says when the daily limit is holding due ones back.
  timers?: SuperAgentTimer[];
  timer_warning?: string;
  // What the delivery rules hold back, dropped and counted today.
  delivery?: { held: SuperAgentHeldMessage[]; dropped?: SuperAgentDroppedMessage[]; sent_today?: Record<string, number> };
}

export interface Orchestration {
  id: string;
  name: string;
  status: string;
  max_concurrency: number;
  error?: string;
  tasks?: OrchestrationTask[];
  created_at: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
  target_id?: string;
  target_name?: string;
}

export interface SessionMessage {
  role: string;
  kind?: string;
  content: string;
  timestamp?: string;
  tool_name?: string;
  tool_call_id?: string;
  tool_input?: string;
  tool_output?: string;
  tool_status?: string;
}

export interface ObservationError {
  code?: string;
  message?: string;
  retryable?: boolean;
}

export interface ObservationModel {
  provider?: string;
  requested?: string;
  resolved?: string;
  protocol?: string;
  request_id?: string;
  attempt?: number;
  reasoning_effort?: string;
  service_tier?: string;
  finish_reason?: string;
  ttft_ms?: number;
  duration_ms?: number;
}

export interface ObservationTool {
  name?: string;
  call_id?: string;
  category?: string;
  duration_ms?: number;
  input_bytes?: number;
  output_bytes?: number;
}

export interface ObservationUsage {
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
  reasoning_tokens?: number;
  tool_tokens?: number;
  total_tokens?: number;
  cost_usd?: number;
  cumulative?: boolean;
}

export interface ObservationPayloadRef {
  id: string;
  storage?: string;
  content_type?: string;
  key_id?: string;
  original_bytes?: number;
  stored_bytes?: number;
  redacted?: boolean;
  expires_at?: string;
  source_path?: string;
  source_offset?: number;
  source_length?: number;
  source_identity?: string;
  source_sha256?: string;
  source_runtime?: string;
  source_class?: string;
  source_content_sha256?: string;
  content_sha256?: string;
}

export interface ObservationTrace {
  trace_id: string;
  root_span_id?: string;
  name?: string;
  started_at: string;
  ended_at?: string;
  agent_id?: string;
  agent_name?: string;
  runtime_id?: string;
  conversation_id?: string;
  session_id?: string;
  turn_id?: string;
  source?: string;
  provenance?: string[];
  quality?: string;
  status?: string;
  error?: ObservationError;
  model?: ObservationModel;
  usage?: ObservationUsage;
  span_count?: number;
  event_count?: number;
  attributes?: Record<string, unknown>;
  created_at?: string;
  updated_at?: string;
  target_id?: string;
  target_name?: string;
}

export interface ObservationSpan {
  span_id: string;
  trace_id: string;
  parent_span_id?: string;
  kind: string;
  name?: string;
  sequence?: number;
  started_at: string;
  ended_at?: string;
  duration_ms?: number;
  agent_id?: string;
  runtime_id?: string;
  conversation_id?: string;
  session_id?: string;
  turn_id?: string;
  source?: string;
  provenance?: string[];
  quality?: string;
  status?: string;
  error?: ObservationError;
  model?: ObservationModel;
  tool?: ObservationTool;
  payload_id?: string;
  payload_ref?: ObservationPayloadRef;
  usage?: ObservationUsage;
  attributes?: Record<string, unknown>;
  content?: unknown;
  tool_input?: unknown;
  tool_output?: unknown;
}

export interface ObservationEvent {
  version?: string;
  event_id: string;
  sequence?: number;
  time: string;
  trace_id: string;
  span_id: string;
  parent_span_id?: string;
  kind: string;
  name?: string;
  lifecycle?: string;
  source?: string;
  provenance?: string[];
  quality?: string;
  status?: string;
  error?: ObservationError;
  model?: ObservationModel;
  tool?: ObservationTool;
  usage?: ObservationUsage;
  payload_ref?: ObservationPayloadRef;
  attributes?: Record<string, unknown>;
  content?: unknown;
}

export interface ObservationTraceDetail {
  trace: ObservationTrace;
  spans: ObservationSpan[];
  events: ObservationEvent[];
}

export interface ObservationCoverage {
  source: string;
  quality?: string;
  status?: string;
  events?: number;
  traces?: number;
  last_seen_at?: string;
  detail?: string;
}

export interface ObservationOverview {
  traces?: number;
  spans?: number;
  events?: number;
  model_requests?: number;
  tool_calls?: number;
  failed_traces?: number;
  partial_traces?: number;
  active_agents?: number;
  error_rate?: number;
  usage?: ObservationUsage;
  coverage?: ObservationCoverage[];
  recent_traces?: ObservationTrace[];
  warnings?: string[];
}

export interface ObservationInsight {
  id: string;
  rule_id: string;
  agent_id?: string;
  trace_id?: string;
  severity?: string;
  status: string;
  title: string;
  summary?: string;
  suggestion?: string;
  sample_size?: number;
  confidence?: number;
  estimated_token_savings?: number;
  estimated_cost_savings_usd?: number;
  related_trace_ids?: string[];
  only_suggestion?: boolean;
  created_at?: string;
  updated_at?: string;
  target_id?: string;
  target_name?: string;
}

export interface ObservationExporterSettings {
  name?: string;
  type?: string;
  endpoint?: string;
  enabled?: boolean;
  include_content?: boolean;
  status?: string;
  pending?: number;
  last_error?: string;
}

export interface ObservationSettings {
  enabled?: boolean;
  capture_content?: string;
  content_retention_days?: number;
  detail_retention_days?: number;
  backfill_days?: number;
  metadata_only?: boolean;
  key_status?: string;
  exporters?: ObservationExporterSettings[];
}

export interface ObservationIntegrationCoverage {
  enabled?: boolean;
  available?: boolean;
  status?: string;
  quality?: string;
  detail?: string;
  last_seen_at?: string;
}

export interface ObservationIntegration {
  host: string;
  name?: string;
  status?: string;
  installed?: boolean;
  version?: string;
  target_id?: string;
  target_name?: string;
  trust?: string;
  pending_trust?: boolean;
  plugin?: ObservationIntegrationCoverage;
  otel?: ObservationIntegrationCoverage;
  transcript?: ObservationIntegrationCoverage;
  proxy?: ObservationIntegrationCoverage;
  owners?: string[];
  owner?: string;
  drift?: boolean;
  conflicts?: string[];
  warnings?: string[];
  target_paths?: string[];
  install_id?: string;
  coverage?: Record<string, string>;
  findings?: ObservationIntegrationFinding[];
  updated_at?: string;
  metadata?: Record<string, unknown>;
}

export interface ObservationIntegrationFinding {
  code?: string;
  severity?: string;
  message: string;
  owner?: string;
  path?: string;
  blocking?: boolean;
}

export interface ObservationIntegrationAction {
  kind?: string;
  target?: string;
  command?: string[];
  reason?: string;
}

export interface ObservationIntegrationActionResult {
  ok?: boolean;
  host?: string;
  action?: string;
  status?: string;
  message?: string;
  pending_trust?: boolean;
  warnings?: string[];
  conflicts?: string[];
  changes?: string[];
  integration?: ObservationIntegration;
  preview?: unknown;
  changed?: boolean;
  blocked?: boolean;
  actions?: ObservationIntegrationAction[];
  findings?: ObservationIntegrationFinding[];
  preserved?: string[];
  record?: Record<string, unknown>;
}

export interface ObservationTraceFilters {
  agentID?: string;
  runtimeID?: string;
  sessionID?: string;
  status?: string;
  source?: string;
  limit?: number;
  offset?: number;
}

/** Durable callback envelope. The raw body, not reserialized JSON, is signed. */
export interface RelayEvent {
  schema_version: string;
  id: string;
  source: string;
  type: string;
  source_ref: string;
  source_event_id?: string;
  occurred_at: string;
  received_at: string;
  attributes: Record<string, string>;
  data: unknown;
}
export interface EventSubscriptionInput {
  id?: string;
  key: string;
  name: string;
  source: "agentmux" | "feishu" | "lark";
  source_refs: string[];
  event_types: string[];
  filters?: Record<string, string[]>;
  callback_url: string;
  paused?: boolean;
}
export interface EventSubscription extends EventSubscriptionInput {
  id: string;
  paused: boolean;
  created_at: string;
  updated_at: string;
  deleted?: boolean;
  pending: number;
  dead: number;
  last_success_at?: string;
  last_error?: string;
}
export interface EventSubscriptionResult {
  subscription: EventSubscription;
  signing_secret?: string;
}
export interface EventIngestionHealth {
  failures: number;
  last_error?: string;
  last_failure_at?: string;
  last_success_at?: string;
}
export interface EventSource {
  ref: string;
  name: string;
  sources: string[];
  event_types: string[];
  connected: boolean;
  state: string;
  platform_verified: boolean;
  ingestion: EventIngestionHealth;
}
export interface EventDeliveryAttempt {
  id: string;
  delivery_id: string;
  started_at: string;
  finished_at?: string;
  http_status: number;
  error?: string;
}
export interface EventDelivery {
  id: string;
  subscription_id: string;
  event_id: string;
  status:
    | "pending"
    | "retry"
    | "delivering"
    | "sent"
    | "dead"
    | "blocked"
    | "cancelled";
  attempts: number;
  next_attempt_at: string;
  first_attempt_at?: string;
  created_at: string;
  updated_at: string;
  last_error?: string;
  event?: RelayEvent;
  history?: EventDeliveryAttempt[];
}
export interface EventDeliveryPage {
  items: EventDelivery[];
  limit: number;
  offset: number;
  has_more: boolean;
}

// A machine of the fleet as the primary hub sees it: whether it is connected
// to the hub right now.
export interface FleetMachine {
  id: string;
  name: string;
  version?: string;
  online: boolean;
  last_seen_at?: string;
  reported_at?: string;
  hub_role?: "hub" | "standby";
}

// GET /api/v1/fleet. "hub" when this machine asked its hub, "local" when it
// is the hub holding the connections. Stale is the hub's last answer, kept
// while the hub cannot be reached.
export interface FleetView {
  source: "hub" | "local";
  fetched_at: string;
  stale?: boolean;
  error?: string;
  machines: FleetMachine[];
}

// Where a phone app reaches this hub, from GET /api/v1/hub/client-link.
export interface HubClientLink {
  hub_url: string;
  fingerprint?: string;
  // agentmux://hub?url=…&fp=…, shown as a QR code.
  link: string;
  // "private": only a phone on the hub's network or VPN can dial hub_url.
  reach: "public" | "private";
  warning?: string;
}

// Why the hub refused to make a phone link.
export type HubClientLinkRefusal = "disabled" | "loopback" | "insecure";

// HubBackupView is this machine's part in a backup Hub pair
// (server/hub_backup.go): "follow" keeps a copy of the Hub on an SSH server
// ("lead") and runs on its own while that server cannot be reached.
export interface HubBackupView {
  available: boolean;
  reason?: string;
  mode?: "lead" | "follow";
  host_id?: string;
  host_name?: string;
  since?: string;
  status?: HubControllerStatus;
  followers?: { device_id: string; name: string; applied_seq?: number; last_seen_at?: string }[];
  linked?: boolean;
}

// HubControllerStatus is a hub's replication controller (hubha.Status): its
// role, the lease epoch, how far its change log or its copy has got, and, on a
// standby, how its follower is doing. Mode is absent for two hubs behind a
// relay, "lead" or "follow" for a backup Hub pair.
export interface HubControllerStatus {
  role: "none" | "primary" | "standby" | "fenced";
  epoch?: number;
  applied_seq?: number;
  head_seq?: number;
  schema_version?: number;
  lease_until?: string;
  ready?: boolean;
  mode?: "lead" | "follow";
  isolated?: boolean;
  follower?: { running: boolean; applied_seq: number; primary_head: number; last_sync?: string; last_error?: string };
}

// The hub front door (GET /api/v1/hub/front, server/hub_front.go): this
// server stays the address everyone uses and passes the traffic on to the
// primary, one of its machines or itself. Backends are "server" and
// "machine".
export interface HubFrontBackend {
  name: "server" | "machine";
  ok: boolean;
  last_success?: string;
  last_error?: string;
  lease?: { role: "none" | "primary" | "standby" | "fenced"; epoch: number; applied_seq: number; head_seq: number; ready: boolean };
  caught_up: boolean;
}

export interface HubFrontDoor {
  epoch: number;
  active: "" | "server" | "machine";
  preferred: "" | "server" | "machine";
  granted_at?: string;
  failovers?: string[];
  forwarding: "" | "server" | "machine";
  switching?: "server" | "machine";
  return_paused?: boolean;
  last_switch_error?: string;
  backends: HubFrontBackend[];
}

export interface HubFrontView {
  available: boolean;
  reason?: string;
  configured: boolean;
  machine_id?: string;
  machine_name?: string;
  connected: boolean;
  public_url?: string;
  door?: HubFrontDoor;
  since?: string;
}

export interface HubReplicationInfo {
  enabled: boolean;
  // Whether this machine serves as a hub, and its name.
  hub?: boolean;
  name?: string;
  status?: HubControllerStatus;
  // On a primary, the standbys that asked for changes lately: device id to
  // the last change each applied.
  standbys?: Record<string, number>;
}
