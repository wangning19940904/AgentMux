import { SlidingSelection } from "../components/SlidingSelection";
import { Check, CheckCircle2, Copy, ExternalLink, Loader2, RefreshCw, ShieldCheck, Smartphone, Trash2, XCircle } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { api, openExternalURL } from "../api";
import type { Channel, FeishuSetupPollResponse, GitHubAccount, GitHubAccountRequest, GitHubAgentLogin, GitHubRepo, SuperAgentSource } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";
import { completeFeishuDraft, sleep } from "./connect/connectShared";
import { slackCreateAppURL } from "./connect/slackManifest";
import { useFeishuAutomation, useFeishuRegistration } from "./connect/feishuScan";
import { FeishuActorPicker, FeishuChatPicker, FeishuScopeCheck, FeishuUserAuthorize, useFeishuDirectory } from "./superAgentFeishu";
import { SlackActorPicker, SlackChatPicker, SlackScopeCheck, useSlackDirectory } from "./superAgentSlack";
import { callbackExample, callbackPath, generateSecret, githubPolls, githubWebhookPath, isFeishuSource, isSlackSource, parseActors, requiredKeys, sourceField } from "./superAgentModel";
import {
  EMAIL_PROVIDERS, REDACTED, emailProviderByID, emailProviderConfig, emailProviderForAddress, emailProviderForConfig,
  githubForwardCommand, githubHookSettingsURL, githubPublicBase, githubTokenURL, githubWebBase, isReachableOrigin, isRepoName, tokenCanComment,
} from "./superAgentSetupModel";

// SourceEditor is one trigger in the Super Agent form. Each kind is laid out as
// the steps a person follows to connect it: where to go, what to do there, and
// the fields that take what they bring back. Steps that AgentMux can do itself,
// such as creating a Feishu bot or a webhook secret, are done from here.

type SourceProps = {
  source: SuperAgentSource;
  onChange: (patch: Partial<SuperAgentSource>) => void;
};

export function SourceEditor({ source, superAgentID, feishuChannels, slackChannels = [], onChange, onRemove, onFeishuChannelCreated }: SourceProps & {
  // Empty until the Super Agent is saved.
  superAgentID: string;
  feishuChannels: Channel[];
  slackChannels?: Channel[];
  onRemove: () => void;
  // Called with a channel the guide just created, once it is saved.
  onFeishuChannelCreated: (channel: Channel) => Promise<void>;
}) {
  const { t } = useI18n();
  const chatChannels = [...feishuChannels, ...slackChannels];
  return (
    <div className="super-agent-card">
      <div className="super-agent-section-head">
        <strong>{t(`superAgents.kind.${source.kind}`)}</strong>
        <span className="control-row">
          <label className="super-agent-check"><input type="checkbox" checked={source.enabled} onChange={(event) => onChange({ enabled: event.target.checked })} /> {t("common.enabled")}</label>
          <button className="ghost-action danger-action" onClick={onRemove}><Trash2 size={13} /> {t("superAgents.remove")}</button>
        </span>
      </div>
      <p className="muted">{t(`superAgents.kindHelp.${source.kind}`)}</p>
      {isFeishuSource(source.kind) ? (
        <FeishuSteps source={source} onChange={onChange} channels={feishuChannels} onChannelCreated={onFeishuChannelCreated} />
      ) : isSlackSource(source.kind) ? (
        <SlackSteps source={source} onChange={onChange} channels={slackChannels} />
      ) : source.kind === "email" ? (
        <EmailSteps source={source} onChange={onChange} />
      ) : source.kind === "callback" ? (
        <CallbackSteps source={source} onChange={onChange} channels={chatChannels} />
      ) : (
        <GitHubSteps source={source} superAgentID={superAgentID} onChange={onChange} />
      )}
      <TriggerApproval source={source} onChange={onChange} channels={chatChannels} />
    </div>
  );
}

// PLAN_APPROVAL_MODES are a trigger's choices; empty follows the agent.
const PLAN_APPROVAL_MODES = ["", "off", "always", "above_low", "above_medium"] as const;

// TriggerApproval says whether work this trigger's events start begins at once
// or waits for a plan to be approved, overriding the agent's setting. A
// trigger whose replies do not go to a Feishu chat, such as GitHub or email,
// can name a chat for its plans' cards.
function TriggerApproval({ source, onChange, channels }: SourceProps & { channels: Channel[] }) {
  const { t } = useI18n();
  const config = source.config;
  const mode = config.plan_approval ?? "";
  const asks = mode !== "" && mode !== "off";
  const needsChat = source.kind === "github_webhook" || source.kind === "email";
  // Systems that report in bursts can have their events answered together.
  const batches = source.kind === "callback" || source.kind === "github_webhook" || source.kind === "email";
  const channelID = config.approval_channel_id ?? "";
  const selectedChannel = channels.find((item) => item.id === channelID);
  const isSlackChannel = selectedChannel?.type === "slack";
  const feishuDirectory = useFeishuDirectory(isSlackChannel ? "" : channelID, parseActors(config.approval_chat_id ?? ""), []);
  const slackDirectory = useSlackDirectory(isSlackChannel ? channelID : "", parseActors(config.approval_chat_id ?? ""), []);
  const channelLabels = feishuChannelLabels(channels);
  const setConfig = (patch: Record<string, string>) => onChange({ config: { ...config, ...patch } });
  return (
    <div className="setup-approval">
      <label className="field">
        <span>{t("superAgents.planApproval")}</span>
        <select value={mode} onChange={(event) => setConfig({ plan_approval: event.target.value })}>
          {PLAN_APPROVAL_MODES.map((value) => <option key={value} value={value}>{t(`superAgents.planApproval.${value || "agent"}`)}</option>)}
        </select>
        <small>{t("superAgents.planApprovalHelp")}</small>
      </label>
      {batches && (
        <label className="field">
          <span>{t("superAgents.batchSeconds")}</span>
          <input type="number" min={0} max={600} step={10} placeholder="0" value={config.batch_seconds ?? ""}
            onChange={(event) => setConfig({ batch_seconds: event.target.value })} />
          <small>{t("superAgents.batchSecondsHelp")}</small>
        </label>
      )}
      {asks && needsChat && channels.length > 0 && (
        <>
          <label className="field">
            <span>{t("superAgents.field.approvalChannel")}</span>
            <select value={channelID} onChange={(event) => setConfig({ approval_channel_id: event.target.value, approval_chat_id: "" })}>
              <option value="">{t("superAgents.approvalInConsole")}</option>
              {channels.map((item) => <option key={item.id} value={item.id}>{channelLabels.get(item.id)}</option>)}
            </select>
          </label>
          {channelID && (
            isSlackChannel ? (
              <SlackChatPicker label={t("superAgents.field.approvalChat")} required single value={config.approval_chat_id ?? ""}
                channelID={channelID} botName={selectedChannel?.name} directory={slackDirectory} onChange={(value) => setConfig({ approval_chat_id: value })} />
            ) : (
              <FeishuChatPicker label={t("superAgents.field.approvalChat")} required single value={config.approval_chat_id ?? ""}
                channelID={channelID} directory={feishuDirectory} onChange={(value) => setConfig({ approval_chat_id: value })} />
            )
          )}
        </>
      )}
    </div>
  );
}

function Steps({ children }: { children: ReactNode }) {
  return <ol className="setup-steps">{children}</ol>;
}

function Step({ index, title, done, children }: { index: number; title: string; done?: boolean; children: ReactNode }) {
  const { t } = useI18n();
  return (
    <li className={`setup-step${done ? " done" : ""}`}>
      <span className="setup-step-marker" aria-label={done ? t("superAgents.setup.stepDone", { index }) : undefined}>{done ? <Check size={13} /> : index}</span>
      <div className="setup-step-body">
        <strong>{title}</strong>
        {children}
      </div>
    </li>
  );
}

// Field renders one config value as SOURCE_FIELDS describes it.
function Field({ source, name, onChange, children }: SourceProps & { name: string; children?: ReactNode }) {
  const { t } = useI18n();
  const field = sourceField(source.kind, name);
  const value = source.config[name] ?? "";
  const set = (next: string) => onChange({ config: { ...source.config, [name]: next } });
  return (
    <label className="field">
      <span>{t(field.labelKey)}{requiredKeys(source).includes(name) ? " *" : ""}</span>
      {field.multiline ? (
        <textarea rows={3} placeholder={field.placeholder} value={value} onChange={(event) => set(event.target.value)} />
      ) : (
        <input type={field.secret ? "password" : "text"} autoComplete="off" placeholder={field.placeholder} value={value} onChange={(event) => set(event.target.value)} />
      )}
      {children}
    </label>
  );
}

function SendersField({ source, onChange }: SourceProps) {
  const { t } = useI18n();
  return (
    <label className="field">
      <span>{t("superAgents.allowedActors")} *</span>
      <textarea rows={2} value={source.allowed_actors.join(", ")} onChange={(event) => onChange({ allowed_actors: parseActors(event.target.value) })} />
      <small>{t(`superAgents.actorsHelp.${source.kind}`)}</small>
    </label>
  );
}

function LinkButton({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a className="ghost-action setup-link" href={href} target="_blank" rel="noreferrer"
      onClick={(event) => { event.preventDefault(); void openExternalURL(href); }}>
      <ExternalLink size={13} /> {children}
    </a>
  );
}

function CopyButton({ value, disabled, label }: { value: string; disabled?: boolean; label?: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  return (
    <button type="button" className="ghost-action" disabled={disabled || !value} onClick={async () => {
      try {
        await navigator.clipboard.writeText(value);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      } catch {
        // The clipboard is unavailable outside a secure context.
      }
    }}>
      <Copy size={13} /> {copied ? t("connect.copied") : label ?? t("superAgents.setup.copy")}
    </button>
  );
}

// Value is a "name: value [Copy]" row for something to paste elsewhere.
function Value({ label, value, display, disabled }: { label: string; value: string; display?: string; disabled?: boolean }) {
  return (
    <div className="setup-value">
      <span>{label}</span>
      <code>{display ?? value}</code>
      <CopyButton value={value} disabled={disabled} />
    </div>
  );
}

function Command({ value, display }: { value: string; display?: string }) {
  return (
    <div className="setup-command">
      <code>{display ?? value}</code>
      <CopyButton value={value} />
    </div>
  );
}

const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);

// --- Feishu -----------------------------------------------------------------

function FeishuSteps({ source, onChange, channels, onChannelCreated }: SourceProps & {
  channels: Channel[];
  onChannelCreated: (channel: Channel) => Promise<void>;
}) {
  const { t } = useI18n();
  const documents = source.kind === "feishu_doc";
  const channelID = source.config.channel_id ?? "";
  const channel = channels.find((item) => item.id === channelID);
  const memberChats = parseActors(source.config[documents ? "notify_chat_id" : "chat_ids"] ?? "");
  const directory = useFeishuDirectory(channelID, memberChats, source.allowed_actors);
  const bot = channel?.name ?? t("superAgents.setup.feishu.theBot");
  const setConfig = (key: string, value: string) => onChange({ config: { ...source.config, [key]: value } });
  const channelLabels = feishuChannelLabels(channels);

  // A bot made from here is selected, and the person who scanned may ask it.
  const created = async (saved: Channel, owner?: string) => {
    await onChannelCreated(saved);
    onChange({
      config: { ...source.config, channel_id: saved.id },
      ...(owner && source.allowed_actors.length === 0 ? { allowed_actors: [owner] } : {}),
    });
  };

  let index = 0;
  return (
    <Steps>
      <Step index={++index} title={t("superAgents.setup.feishu.botTitle")} done={Boolean(channel)}>
        {channels.length > 0 && (
          <label className="field">
            <span>{t("superAgents.field.channel")} *</span>
            <select value={channelID} onChange={(event) => setConfig("channel_id", event.target.value)}>
              <option value="">{t("superAgents.chooseChannel")}</option>
              {channels.map((item) => <option key={item.id} value={item.id}>{channelLabels.get(item.id)}</option>)}
            </select>
          </label>
        )}
        <FeishuBotScan hasChannels={channels.length > 0} onCreated={created} />
      </Step>
      <Step index={++index} title={t(documents ? "superAgents.setup.feishu.docEventsTitle" : "superAgents.setup.feishu.eventsTitle")}>
        {channel ? <FeishuEventsSetup channel={channel} documents={documents} /> : <p>{t("superAgents.setup.feishu.pickFirst")}</p>}
      </Step>
      <Step index={++index} title={t("superAgents.setup.feishu.userTitle")} done={Boolean(directory.auth.user)}>
        <FeishuUserAuthorize channelID={channelID} bot={bot} directory={directory} />
      </Step>
      {documents ? (
        <>
          <Step index={++index} title={t("superAgents.setup.feishu.shareTitle")} done={Boolean(source.config.documents?.trim())}>
            <p>{t("superAgents.setup.feishu.shareHelp", { bot })}</p>
            <Field source={source} name="documents" onChange={onChange} />
          </Step>
          <Step index={++index} title={t("superAgents.setup.feishu.resultsTitle")}>
            <FeishuChatPicker label={t("superAgents.field.notifyChat")} single value={source.config.notify_chat_id ?? ""}
              channelID={channelID} directory={directory} onChange={(value) => setConfig("notify_chat_id", value)} />
            <Field source={source} name="instructions" onChange={onChange} />
            <Field source={source} name="debounce_seconds" onChange={onChange} />
          </Step>
        </>
      ) : (
        <Step index={++index} title={t("superAgents.setup.feishu.groupTitle")}>
          <p>{t(directory.auth.user ? "superAgents.setup.feishu.groupHelpAuthorized" : "superAgents.setup.feishu.groupHelp", { bot })}</p>
          <FeishuChatPicker label={t("superAgents.field.chatIDs")} value={source.config.chat_ids ?? ""}
            channelID={channelID} directory={directory} onChange={(value) => setConfig("chat_ids", value)} />
        </Step>
      )}
      <Step index={++index} title={t(documents ? "superAgents.setup.whoDocTitle" : "superAgents.setup.whoTitle")} done={source.allowed_actors.length > 0}>
        <FeishuActorPicker label={t("superAgents.allowedActors")} values={source.allowed_actors} allowEveryone={!documents} scoped={memberChats.length > 0}
          help={t(`superAgents.actorsHelp.${source.kind}`)} channelID={channelID} directory={directory}
          onChange={(allowed_actors) => onChange({ allowed_actors })} />
      </Step>
    </Steps>
  );
}

// feishuChannelLabels names each channel with its bot's own name, which is
// what people see in Feishu, and adds the App ID where two would still read
// the same.
export function feishuChannelLabels(channels: Channel[]): Map<string, string> {
  const base = new Map(channels.map((channel) => {
    const bot = channel.bot_name?.trim();
    return [channel.id, bot && bot !== channel.name ? `${channel.name} · ${bot}` : channel.name];
  }));
  const counts = new Map<string, number>();
  for (const label of base.values()) counts.set(label, (counts.get(label) ?? 0) + 1);
  return new Map(channels.map((channel) => {
    const label = base.get(channel.id) ?? channel.name;
    return [channel.id, (counts.get(label) ?? 0) > 1 ? `${label} · ${channel.config?.app_id || channel.id}` : label];
  }));
}

// FeishuBotScan creates a bot by scanning: Feishu makes the app in the
// scanner's tenant, and it is saved as a channel without anyone copying an App
// ID or secret.
function FeishuBotScan({ hasChannels, onCreated }: { hasChannels: boolean; onCreated: (channel: Channel, owner?: string) => Promise<void> }) {
  const { t } = useI18n();
  const scan = useFeishuRegistration(async (result: FeishuSetupPollResponse) => {
    const saved = await api.upsertChannel(completeFeishuDraft({ name: "", agent_id: "", enabled: true, config: {} }, result));
    await onCreated(saved, result.owner_open_id);
  }, t("superAgents.setup.feishu.failed"));

  if (scan.phase === "idle") {
    return (
      <div className="setup-scan">
        {!hasChannels && <p>{t("superAgents.setup.feishu.botHelp")}</p>}
        <button type="button" className={hasChannels ? "ghost-action" : "action"} onClick={scan.start}>
          <Smartphone size={14} /> {t(hasChannels ? "superAgents.setup.feishu.scanAnother" : "superAgents.setup.feishu.scan")}
        </button>
      </div>
    );
  }
  const failed = scan.phase === "error" || scan.phase === "denied" || scan.phase === "expired";
  const message = {
    loading: t("superAgents.setup.feishu.generating"),
    scanning: t("superAgents.setup.feishu.waiting"),
    saving: t("superAgents.setup.feishu.saving"),
    completed: t("superAgents.setup.feishu.created"),
    expired: t("superAgents.setup.feishu.expired"),
    denied: t("superAgents.setup.feishu.denied"),
    error: scan.error || t("superAgents.setup.feishu.failed"),
  }[scan.phase];
  return (
    <div className={`qr-setup setup-scan-box${failed ? " error" : ""}`} role="status">
      {scan.phase === "scanning" && scan.qrUrl && <span className="qr-frame"><QRCodeSVG value={scan.qrUrl} size={148} level="M" /></span>}
      <span className="setup-scan-status">
        {(scan.phase === "loading" || scan.phase === "saving") && <Loader2 className="spin" size={15} />}
        {scan.phase === "completed" && <CheckCircle2 size={15} />}
        {failed && <XCircle size={15} />}
        {message}
      </span>
      {(failed || scan.phase === "scanning") && (
        <button type="button" className="ghost-action" onClick={failed ? scan.start : scan.reset}>
          {failed ? <><RefreshCw size={13} /> {t("superAgents.setup.retry")}</> : t("common.cancel")}
        </button>
      )}
    </div>
  );
}

const FEISHU_MESSAGE_EVENTS = "im.message.receive_v1";
const FEISHU_DOCUMENT_EVENTS = "im.message.receive_v1, drive.file.edit_v1";

// FeishuEventsSetup switches on what the bot needs to hear requests. Feishu
// bots get it with a second scan; Lark has no such automation, so it is
// described step by step instead.
function FeishuEventsSetup({ channel, documents }: { channel: Channel; documents: boolean }) {
  const { t } = useI18n();
  const automation = useFeishuAutomation(t("connect.openPlatformMissingApp"));
  const [visibility, setVisibility] = useState<"owner" | "all">("owner");
  const appID = channel.config?.app_id ?? "";
  const lark = channel.type === "lark";
  const openPlatform = `https://open.${lark ? "larksuite.com" : "feishu.cn"}/app/${encodeURIComponent(appID)}`;
  const events = documents ? FEISHU_DOCUMENT_EVENTS : FEISHU_MESSAGE_EVENTS;
  const manual = (
    <p className="setup-note">
      {t(lark ? "superAgents.setup.feishu.larkManual" : "superAgents.setup.feishu.manual", { events })}{" "}
      {appID && <LinkButton href={openPlatform}>{t("superAgents.setup.feishu.openPlatform")}</LinkButton>}
    </p>
  );
  // The check runs again once the scan has configured the bot.
  const check = <FeishuScopeCheck key={automation.phase === "completed" ? "configured" : "before"} channelID={channel.id} documents={documents} />;
  if (lark || !appID) return <>{check}{manual}</>;

  const busy = automation.phase === "loading" || automation.phase === "scanning" || automation.phase === "configuring";
  const missing = automation.result?.missing_scopes ?? [];
  return (
    <>
      {check}
      <p>{t(documents ? "superAgents.setup.feishu.docEventsHelp" : "superAgents.setup.feishu.eventsHelp")}</p>
      {automation.phase === "completed" ? (
        <div className="setup-ok" role="status">
          <CheckCircle2 size={15} /> {t("superAgents.setup.feishu.configured")}
          {missing.length > 0 && <small className="setup-warn">{t("superAgents.setup.feishu.missingScopes", { scopes: missing.join(", ") })}</small>}
        </div>
      ) : (
        <div className={`qr-setup setup-scan-box${automation.phase === "error" || automation.phase === "expired" ? " error" : ""}`}>
          {automation.phase === "scanning" && automation.qrPayload && <span className="qr-frame"><QRCodeSVG value={automation.qrPayload} size={148} level="M" /></span>}
          {busy ? (
            <span className="setup-scan-status">
              <Loader2 className="spin" size={15} />
              {t(automation.phase === "configuring" ? "superAgents.setup.feishu.configuring" : automation.phase === "scanning" ? "superAgents.setup.feishu.waiting" : "superAgents.setup.feishu.generating")}
            </span>
          ) : (
            <>
              <label className="field compact-field">
                <span>{t("connect.openPlatformVisibility")}</span>
                <select value={visibility} onChange={(event) => setVisibility(event.target.value as "owner" | "all")}>
                  <option value="owner">{t("connect.openPlatformOwner")}</option>
                  <option value="all">{t("connect.openPlatformAll")}</option>
                </select>
              </label>
              <button type="button" className="ghost-action" onClick={() => automation.start(appID, visibility, documents, true)}>
                <Smartphone size={14} /> {t("superAgents.setup.feishu.configure")}
              </button>
              {automation.phase === "expired" && <span>{t("superAgents.setup.feishu.expired")}</span>}
              {automation.error && <span>{automation.error}</span>}
            </>
          )}
          {automation.phase === "scanning" && <button type="button" className="ghost-action" onClick={automation.reset}>{t("common.cancel")}</button>}
        </div>
      )}
      {manual}
    </>
  );
}

// --- Email ------------------------------------------------------------------

function EmailSteps({ source, onChange }: SourceProps) {
  const { t } = useI18n();
  const configured = emailProviderForConfig(source.config);
  const [chosen, setChosen] = useState(configured?.id ?? (source.config.imap_host ? "other" : ""));
  const provider = emailProviderByID(chosen);
  const [serversOpen, setServersOpen] = useState(chosen === "other");

  const choose = (id: string, config = source.config) => {
    setChosen(id);
    const next = emailProviderByID(id);
    if (next) onChange({ config: { ...config, ...emailProviderConfig(next) } });
    else onChange({ config });
    if (id === "other") setServersOpen(true);
  };
  const setAddress = (address: string) => {
    const config = { ...source.config, username: address };
    const detected = emailProviderForAddress(address);
    // Detection fills servers only while nothing else was chosen for them.
    if (detected && (chosen === "" || (provider && provider.id !== detected.id))) choose(detected.id, config);
    else onChange({ config });
  };
  const providerName = provider ? t(`superAgents.setup.email.provider.${provider.id}`) : "";

  return (
    <Steps>
      <Step index={1} title={t("superAgents.setup.email.addressTitle")} done={Boolean(source.config.username?.trim() && source.config.imap_host?.trim())}>
        <p>{t("superAgents.setup.email.addressHelp")}</p>
        <div className="field-grid">
          <label className="field">
            <span>{t("superAgents.field.username")} *</span>
            <input type="text" autoComplete="off" placeholder="agent@example.com" value={source.config.username ?? ""} onChange={(event) => setAddress(event.target.value)} />
          </label>
          <label className="field">
            <span>{t("superAgents.field.provider")}</span>
            <select value={chosen} onChange={(event) => choose(event.target.value)}>
              <option value="">{t("superAgents.setup.email.choose")}</option>
              {EMAIL_PROVIDERS.map((item) => <option key={item.id} value={item.id}>{t(`superAgents.setup.email.provider.${item.id}`)}</option>)}
              <option value="other">{t("superAgents.setup.email.other")}</option>
            </select>
          </label>
        </div>
        <details className="setup-details" open={serversOpen} onToggle={(event) => setServersOpen(event.currentTarget.open)}>
          <summary>{t("superAgents.setup.email.servers")}{source.config.imap_host ? ` · ${source.config.imap_host}` : ""}</summary>
          <div className="field-grid">
            <Field source={source} name="imap_host" onChange={onChange} />
            <Field source={source} name="imap_port" onChange={onChange} />
            <Field source={source} name="smtp_host" onChange={onChange} />
            <Field source={source} name="smtp_port" onChange={onChange} />
            <Field source={source} name="mailbox" onChange={onChange} />
            <Field source={source} name="from_address" onChange={onChange} />
          </div>
        </details>
      </Step>
      <Step index={2} title={t("superAgents.setup.email.passwordTitle")} done={Boolean(source.config.password)}>
        <p>{t(`superAgents.setup.email.passwordHelp.${provider?.id ?? "other"}`, { provider: providerName })}</p>
        {provider?.passwordURL && <LinkButton href={provider.passwordURL}>{t("superAgents.setup.email.openPasswordPage", { provider: providerName })}</LinkButton>}
        <Field source={source} name="password" onChange={onChange} />
      </Step>
      <Step index={3} title={t("superAgents.setup.whoTitle")} done={source.allowed_actors.length > 0}>
        <SendersField source={source} onChange={onChange} />
      </Step>
    </Steps>
  );
}

// --- GitHub -----------------------------------------------------------------
//
// The agent works as a GitHub account of its own, as in DeepSeek's
// dsh-superagent: everything it writes appears under that name, and it ignores
// its own comments so it never answers itself. The steps create that account,
// sign it in, give it the repository, and choose how requests reach it.

// A pasted token is checked once typing pauses; GitHub tokens are 40 or more
// characters, so a partial one is not sent.
const TOKEN_CHECK_DELAY_MS = 600;
const MIN_TOKEN_LENGTH = 20;
const LOGIN_POLL_MS = 2000;

function GitHubSteps({ source, superAgentID, onChange }: SourceProps & { superAgentID: string }) {
  const { t } = useI18n();
  const setup = useAsync(() => api.superAgentGitHubSetup(), []);
  const config = source.config;
  const token = config.github_token ?? "";
  const apiBase = config.api_base ?? "";
  // Only the local Console may use this computer's GitHub CLI; elsewhere the
  // guide falls back to pasting a token.
  const operator = useAsync(() => api.githubOperator(apiBase).catch(() => null), [apiBase]);
  const [account, setAccount] = useState<GitHubAccount | null>(null);
  const [checkError, setCheckError] = useState("");
  const [checking, setChecking] = useState(false);
  const polls = githubPolls(source);
  const savedToken = token === REDACTED && Boolean(superAgentID);
  const set = (patch: Record<string, string>) => onChange({ config: { ...config, ...patch } });
  // A check can finish after more edits; it applies to the form as it is then.
  const latest = useRef({ config, onChange });
  latest.current = { config, onChange };
  const checks = useRef(0);
  // A token from a finished sign-in is checked at once: nobody is typing it.
  const checkNow = useRef(false);
  const request = { token, api_base: apiBase, super_agent_id: superAgentID, source_id: source.id };

  const check = useCallback(async () => {
    const id = ++checks.current;
    setChecking(true);
    setCheckError("");
    setAccount(null);
    try {
      const found = await api.checkGitHubAccount({ token, api_base: apiBase, super_agent_id: superAgentID, source_id: source.id });
      if (id !== checks.current) return;
      setAccount(found);
      const { config: current, onChange: change } = latest.current;
      if (current.agent_login !== found.login) change({ config: { ...current, agent_login: found.login } });
    } catch (error) {
      if (id === checks.current) setCheckError(errorText(error));
    } finally {
      if (id === checks.current) setChecking(false);
    }
  }, [token, apiBase, superAgentID, source.id]);

  // A new token is checked and its repositories listed; a saved one is checked
  // when the form opens.
  useEffect(() => {
    if (!savedToken && token.trim().length < MIN_TOKEN_LENGTH) {
      checks.current += 1;
      setChecking(false);
      return;
    }
    const delay = savedToken || checkNow.current ? 0 : TOKEN_CHECK_DELAY_MS;
    checkNow.current = false;
    const timer = window.setTimeout(() => void check(), delay);
    return () => window.clearTimeout(timer);
  }, [check, savedToken, token]);

  const login = config.agent_login?.trim() ?? "";
  const operatorLogin = operator.data?.login ?? "";
  const ownAccount = Boolean(login && operatorLogin && login.toLowerCase() === operatorLogin.toLowerCase());
  const cliInstalled = operator.data?.installed ?? false;
  const signup = `${githubWebBase(apiBase)}/signup`;
  const allowed = source.allowed_actors;

  return (
    <>
    <Steps>
      <Step index={1} title={t("superAgents.setup.github.createTitle")} done={Boolean(login) && !ownAccount}>
        <p>{t("superAgents.setup.github.createHelp")}</p>
        <div className="setup-qr-link">
          <span className="qr-frame small"><QRCodeSVG value={signup} size={96} level="M" /></span>
          <span className="setup-qr-copy">
            <LinkButton href={signup}>{t("superAgents.setup.github.createAccount")}</LinkButton>
            <small className="muted">{t("superAgents.setup.github.createNote")}</small>
          </span>
        </div>
      </Step>
      <Step index={2} title={t("superAgents.setup.github.signInTitle")} done={Boolean(account) && !ownAccount}>
        <AgentSignIn apiBase={apiBase} cliInstalled={cliInstalled} loading={operator.loading} onToken={(next) => { checkNow.current = true; set({ github_token: next }); }} />
        {account && !ownAccount && <span className="setup-ok"><CheckCircle2 size={14} /> {t("superAgents.setup.github.signedInAs", { login: account.login })}</span>}
        {ownAccount && <p className="setup-warn">{t("superAgents.setup.github.ownAccountWarning", { login })}</p>}
        {account?.classic && !tokenCanComment(account.scopes) && <p className="setup-warn">{t("superAgents.setup.github.noRepoScope")}</p>}
        {account && !account.classic && polls && <p className="setup-warn">{t("superAgents.setup.github.notClassic")}</p>}
        {checkError && <p className="error">{checkError}</p>}
        <details className="setup-details" open={!operator.loading && !cliInstalled}>
          <summary>{t("superAgents.setup.github.pasteToken")}</summary>
          <p>{t("superAgents.setup.github.pasteHelp")}</p>
          <LinkButton href={githubTokenURL(apiBase)}>{t("superAgents.setup.github.createToken")}</LinkButton>
          <Field source={source} name="github_token" onChange={(patch) => { setAccount(null); setCheckError(""); onChange(patch); }} />
          <span className="setup-inline-actions">
            <button type="button" className="ghost-action" disabled={checking || !token.trim() || (token === REDACTED && !savedToken)} onClick={() => void check()}>
              {checking ? <Loader2 className="spin" size={13} /> : <ShieldCheck size={13} />} {t("superAgents.setup.github.check")}
            </button>
          </span>
        </details>
        <Field source={source} name="agent_login" onChange={onChange} />
      </Step>
      <Step index={3} title={t("superAgents.setup.github.accessTitle")} done={repoReady(source, account)}>
        <RepoAccess source={source} onChange={onChange} account={account} adminRepos={operator.data?.repos ?? []}
          canInvite={Boolean(operatorLogin)} request={request} onJoined={() => void check()} />
      </Step>
      <Step index={4} title={t("superAgents.setup.github.deliveryTitle")} done={polls && Boolean(account)}>
        <SlidingSelection className="segmented setup-delivery" selected={polls ? "poll" : "webhook"} role="group" aria-label={t("superAgents.setup.github.deliveryLabel")}>
          {(["poll", "webhook"] as const).map((delivery) => (
            <button key={delivery} type="button" className={(polls ? "poll" : "webhook") === delivery ? "active" : ""} aria-pressed={(polls ? "poll" : "webhook") === delivery}
              onClick={() => set({ delivery })}>
              {t(delivery === "poll" ? "superAgents.setup.github.deliveryPoll" : "superAgents.setup.github.deliveryWebhook")}
            </button>
          ))}
        </SlidingSelection>
        {polls ? (
          <>
            <p>{t("superAgents.setup.github.pollHelp")}</p>
            {!token.trim() && <p className="setup-warn">{t("superAgents.setup.github.pollNeedsToken")}</p>}
          </>
        ) : (
          <GitHubWebhookSetup source={source} onChange={onChange} localURL={setup.data?.local_url ?? "http://127.0.0.1:8765"} apiProtected={setup.data?.api_protected} />
        )}
      </Step>
      <Step index={5} title={t("superAgents.setup.whoTitle")} done={allowed.length > 0}>
        <SendersField source={source} onChange={onChange} />
        {operatorLogin && !ownAccount && !allowed.some((actor) => actor.toLowerCase() === operatorLogin.toLowerCase()) && (
          <button type="button" className="ghost-action setup-link" onClick={() => onChange({ allowed_actors: [...allowed, operatorLogin] })}>
            {t("superAgents.setup.github.addYourself", { login: operatorLogin })}
          </button>
        )}
      </Step>
    </Steps>
    <details className="setup-details">
      <summary>{t("superAgents.setup.github.enterprise")}</summary>
      <Field source={source} name="api_base" onChange={onChange} />
    </details>
    </>
  );
}

function repoReady(source: SuperAgentSource, account: GitHubAccount | null): boolean {
  const repo = source.config.repo?.trim().toLowerCase();
  return Boolean(repo && account?.repos?.some((item) => item.full_name.toLowerCase() === repo && item.can_push));
}

// AgentSignIn signs the agent's account in with the GitHub CLI's one-time code,
// in a gh profile of its own. The page that takes the code is opened by
// scanning it, or by pasting the link in a private window: the usual browser
// is signed in to GitHub as the operator.
function AgentSignIn({ apiBase, cliInstalled, loading, onToken }: { apiBase: string; cliInstalled: boolean; loading: boolean; onToken: (token: string) => void }) {
  const { t } = useI18n();
  const [login, setLogin] = useState<GitHubAgentLogin | null>(null);
  const [error, setError] = useState("");
  const run = useRef(0);
  const active = useRef("");
  const deliver = useRef(onToken);
  deliver.current = onToken;

  const stop = useCallback(() => {
    run.current += 1;
    if (active.current) void api.cancelGitHubAgentLogin(active.current).catch(() => {});
    active.current = "";
  }, []);
  // Leaving the form stops a sign-in nobody will finish.
  useEffect(() => stop, [stop]);

  const start = async () => {
    stop();
    const id = run.current;
    setError("");
    setLogin({ state: "starting" } as GitHubAgentLogin);
    try {
      let current = await api.startGitHubAgentLogin(apiBase);
      while (id === run.current) {
        active.current = current.session_id;
        setLogin(current);
        if (current.state !== "starting" && current.state !== "waiting") break;
        await sleep(LOGIN_POLL_MS);
        if (id !== run.current) return;
        current = await api.pollGitHubAgentLogin(current.session_id);
      }
      if (id !== run.current) return;
      active.current = "";
      if (current.state === "succeeded" && current.token) deliver.current(current.token);
      else if (current.state !== "succeeded") setError(current.error || t("superAgents.setup.github.signInFailed"));
    } catch (failure) {
      if (id === run.current) {
        active.current = "";
        setLogin(null);
        setError(errorText(failure));
      }
    }
  };

  if (loading) return null;
  if (!cliInstalled) {
    return (
      <>
        <p>{t("superAgents.setup.github.needCLI")}</p>
        <Command value="brew install gh" />
      </>
    );
  }
  if (login && (login.state === "starting" || login.state === "waiting")) {
    const url = login.login_url ?? "";
    return (
      <div className="qr-setup setup-scan-box" role="status">
        {url && <span className="qr-frame"><QRCodeSVG value={url} size={148} level="M" /></span>}
        <span className="setup-device">
          {login.verification_code ? (
            <>
              <small className="muted">{t("superAgents.setup.github.deviceCode")}</small>
              <code className="setup-device-code">{login.verification_code}</code>
              <span className="setup-inline-actions">
                <CopyButton value={login.verification_code} label={t("superAgents.setup.github.copyCode")} />
                {url && <CopyButton value={url} label={t("superAgents.setup.github.copyLink")} />}
              </span>
              <span>{t("superAgents.setup.github.deviceHelp", { url })}</span>
            </>
          ) : null}
          <span className="setup-scan-status"><Loader2 className="spin" size={15} /> {t(login.verification_code ? "superAgents.setup.github.waitingApproval" : "superAgents.setup.feishu.generating")}</span>
          <button type="button" className="ghost-action setup-link" onClick={() => { stop(); setLogin(null); }}>{t("common.cancel")}</button>
        </span>
      </div>
    );
  }
  return (
    <>
      <p>{t("superAgents.setup.github.signInHelp")}</p>
      <button type="button" className={login?.state === "succeeded" ? "ghost-action setup-link" : "action setup-link"} onClick={() => void start()}>
        <Smartphone size={14} /> {t(login?.state === "succeeded" ? "superAgents.setup.github.signInAgain" : "superAgents.setup.github.signIn")}
      </button>
      {error && <p className="error">{error}</p>}
    </>
  );
}

type RepoOption = { name: string; agent?: GitHubRepo; admin: boolean };

// repoOptions lists what the agent can reach, then what the operator could
// give it, or null while neither is known.
function repoOptions(account: GitHubAccount | null, adminRepos: string[]): RepoOption[] | null {
  const options = new Map<string, RepoOption>();
  for (const repo of account?.repos ?? []) options.set(repo.full_name.toLowerCase(), { name: repo.full_name, agent: repo, admin: false });
  for (const name of adminRepos) {
    const key = name.toLowerCase();
    options.set(key, { ...(options.get(key) ?? { name }), admin: true });
  }
  return account || adminRepos.length > 0 ? [...options.values()] : null;
}

// RepoAccess picks the repository and gives the agent write access to it: the
// operator's own gh login invites it and the agent's token accepts, or, for a
// repository the operator does not administer, the invitation sent by hand is
// accepted from here.
function RepoAccess({ source, onChange, account, adminRepos, canInvite, request, onJoined }: SourceProps & {
  account: GitHubAccount | null;
  adminRepos: string[];
  canInvite: boolean;
  request: GitHubAccountRequest;
  onJoined: () => void;
}) {
  const { t } = useI18n();
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState("");
  const [failure, setFailure] = useState("");
  const options = repoOptions(account, adminRepos);
  const repo = source.config.repo?.trim() ?? "";
  const login = source.config.agent_login?.trim() ?? "";
  const chosen = options?.find((option) => option.name.toLowerCase() === repo.toLowerCase());
  const web = githubWebBase(request.api_base ?? "");

  const join = async (invite: boolean) => {
    setBusy(true);
    setNote("");
    setFailure("");
    try {
      const result = await api.inviteGitHubAgent({ ...request, repo, agent_login: login, invite });
      if (result.accepted || invite) {
        setNote(t("superAgents.setup.github.joined", { login, repo }));
        onJoined();
      } else {
        setNote(t("superAgents.setup.github.noInvitation", { login, repo }));
      }
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  };

  let guidance: ReactNode = null;
  if (!repo) {
    guidance = <p className="setup-note">{t("superAgents.setup.github.anyRepoHelp")}</p>;
  } else if (chosen?.agent?.can_push) {
    guidance = <span className="setup-ok"><CheckCircle2 size={14} /> {t("superAgents.setup.github.canPush", { login, repo })}</span>;
  } else if (chosen?.agent) {
    guidance = <p className="setup-warn">{t("superAgents.setup.github.readOnlyRepo")}</p>;
  } else if (!login || !request.token.trim()) {
    guidance = <p className="setup-note">{t("superAgents.setup.github.signInFirst")}</p>;
  } else if (canInvite && chosen?.admin) {
    guidance = (
      <button type="button" className="action setup-link" disabled={busy} onClick={() => void join(true)}>
        {busy && <Loader2 className="spin" size={14} />} {t("superAgents.setup.github.invite", { login })}
      </button>
    );
  } else if (isRepoName(repo)) {
    guidance = (
      <>
        <p>{t("superAgents.setup.github.inviteByHand", { login, repo })}</p>
        <span className="setup-inline-actions">
          <LinkButton href={`${web}/${repo}/settings/access`}>{t("superAgents.setup.github.openCollaborators")}</LinkButton>
          <button type="button" className="ghost-action" disabled={busy} onClick={() => void join(false)}>
            {busy && <Loader2 className="spin" size={13} />} {t("superAgents.setup.github.acceptInvite")}
          </button>
        </span>
      </>
    );
  }
  return (
    <>
      <RepoField source={source} onChange={onChange} options={options} truncated={Boolean(account?.repos_truncated)} login={account?.login} />
      {guidance}
      {note && <small className="muted">{note}</small>}
      {failure && <p className="error">{failure}</p>}
    </>
  );
}

const OTHER_REPO = "__other__";

// RepoField offers the repositories it knows of, and a text field before any
// are known or for one the list does not hold.
function RepoField({ source, onChange, options, truncated, login }: SourceProps & { options: RepoOption[] | null; truncated: boolean; login?: string }) {
  const { t } = useI18n();
  const [typing, setTyping] = useState(false);
  const value = source.config.repo?.trim() ?? "";
  if (!options || typing || options.length === 0) {
    return (
      <>
        <Field source={source} name="repo" onChange={onChange} />
        {login && options?.length === 0 && <p className="setup-warn">{t("superAgents.setup.github.noRepos", { login })}</p>}
      </>
    );
  }
  const chosen = options.find((option) => option.name.toLowerCase() === value.toLowerCase());
  const describe = (option: RepoOption) => [
    option.name,
    option.agent?.private && t("superAgents.setup.github.private"),
    option.agent ? !option.agent.can_push && t("superAgents.setup.github.readOnly") : t("superAgents.setup.github.needsAccess"),
  ].filter(Boolean).join(" · ");
  return (
    <label className="field">
      <span>{t("superAgents.field.repo")}</span>
      <select value={chosen?.name ?? value} onChange={(event) => {
        if (event.target.value === OTHER_REPO) setTyping(true);
        else onChange({ config: { ...source.config, repo: event.target.value } });
      }}>
        <option value="">{t("superAgents.setup.github.anyRepo")}</option>
        {value && !chosen && <option value={value}>{value}</option>}
        {options.map((option) => <option key={option.name} value={option.name}>{describe(option)}</option>)}
        <option value={OTHER_REPO}>{t("superAgents.setup.github.otherRepo")}</option>
      </select>
      {truncated && <small>{t("superAgents.setup.github.reposTruncated")}</small>}
    </label>
  );
}

// GitHubWebhookSetup is what to paste into GitHub, or, when GitHub cannot reach
// this page, the command that forwards one repository's deliveries to it.
function GitHubWebhookSetup({ source, onChange, localURL, apiProtected }: SourceProps & { localURL: string; apiProtected?: boolean }) {
  const { t } = useI18n();
  const config = source.config;
  const apiBase = config.api_base ?? "";
  const repo = config.repo?.trim() ?? "";
  const secret = config.webhook_secret ?? "";
  const secretHidden = secret === REDACTED;
  const publicBase = githubPublicBase(source, window.location.origin);
  return (
    <>
      <div className="setup-values">
        <div className="setup-value">
          <span>{t("superAgents.setup.github.secret")}</span>
          <code>{secretHidden ? t("superAgents.setup.github.secretSaved") : secret ? "•".repeat(8) : "—"}</code>
          <span className="setup-inline-actions">
            <CopyButton value={secretHidden ? "" : secret} />
            <button type="button" className="ghost-action" onClick={() => onChange({ config: { ...config, webhook_secret: generateSecret() } })}><RefreshCw size={13} /> {t("superAgents.setup.github.regenerate")}</button>
          </span>
        </div>
      </div>
      {publicBase ? (
        <>
          <p>{t("superAgents.setup.github.publicHelp")}</p>
          {isRepoName(repo) && <LinkButton href={githubHookSettingsURL(repo, apiBase)}>{t("superAgents.setup.github.openHooks", { repo })}</LinkButton>}
          <div className="setup-values">
            <Value label={t("superAgents.setup.github.payloadURL")} value={`${publicBase}${githubWebhookPath(source)}`} />
            <Value label={t("superAgents.setup.github.contentType")} value="application/json" />
          </div>
        </>
      ) : (
        <>
          <p>{t("superAgents.setup.github.localHelp")}</p>
          <small className="muted">{t("superAgents.setup.github.installForwarder")}</small>
          <Command value="gh extension install cli/gh-webhook" />
          <small className="muted">{t("superAgents.setup.github.runForwarder")}</small>
          {isRepoName(repo) ? <Command value={githubForwardCommand(source, localURL)} display={githubForwardCommand(source, localURL, true)} /> : <p className="setup-warn">{t("superAgents.setup.github.needRepo")}</p>}
          <p className="setup-note">{t("superAgents.setup.github.localNote")}</p>
        </>
      )}
      {!isReachableOrigin(window.location.origin) || config.public_url ? (
        <Field source={source} name="public_url" onChange={onChange}>
          {config.public_url?.trim() && apiProtected === false && <small className="setup-warn">{t("superAgents.setup.github.exposed")}</small>}
        </Field>
      ) : null}
    </>
  );
}

export function sourceHookAddress(source: SuperAgentSource): string {
  return `${githubPublicBase(source, window.location.origin)}${githubWebhookPath(source)}`;
}

// --- Slack ------------------------------------------------------------------

function SlackSteps({ source, onChange, channels }: SourceProps & { channels: Channel[] }) {
  const { t } = useI18n();
  const channelID = source.config.channel_id ?? "";
  const channel = channels.find((item) => item.id === channelID);
  const memberChats = parseActors(source.config.chat_ids ?? "");
  const directory = useSlackDirectory(channelID, memberChats, source.allowed_actors);
  const bot = channel?.name ?? "AgentMux";
  const setConfig = (key: string, value: string) => onChange({ config: { ...source.config, [key]: value } });
  const channelLabels = feishuChannelLabels(channels);
  let index = 0;
  return (
    <Steps>
      <Step index={++index} title={t("superAgents.setup.slack.botTitle")} done={Boolean(channel)}>
        {channels.length > 0 ? (
          <label className="field">
            <span>{t("superAgents.field.slackChannel")} *</span>
            <select value={channelID} onChange={(event) => setConfig("channel_id", event.target.value)}>
              <option value="">{t("superAgents.chooseChannel")}</option>
              {channels.map((item) => <option key={item.id} value={item.id}>{channelLabels.get(item.id)}</option>)}
            </select>
          </label>
        ) : (
          <div className="setup-scan">
            <p>{t("superAgents.setup.slack.noChannels")}</p>
            <button type="button" className="ghost-action" onClick={() => openExternalURL(slackCreateAppURL())}>
              <ExternalLink size={14} /> {t("connect.slackCreateApp")}
            </button>
          </div>
        )}
      </Step>
      <Step index={++index} title={t("superAgents.setup.slack.scopesTitle")}>
        {channel ? <SlackScopeCheck channelID={channelID} /> : <p>{t("superAgents.setup.slack.pickFirst")}</p>}
      </Step>
      <Step index={++index} title={t("superAgents.setup.slack.channelTitle")}>
        <p>{t("superAgents.setup.slack.channelHelp", { bot })}</p>
        <SlackChatPicker
          label={t("superAgents.field.slackChatIDs")}
          value={source.config.chat_ids ?? ""}
          channelID={channelID}
          botName={bot}
          directory={directory}
          onChange={(value) => setConfig("chat_ids", value)}
        />
      </Step>
      <Step index={++index} title={t("superAgents.setup.whoTitle")} done={source.allowed_actors.length > 0}>
        <SlackActorPicker
          label={t("superAgents.allowedActors")}
          values={source.allowed_actors}
          scoped={memberChats.length > 0}
          help={t("superAgents.actorsHelp.slack_message")}
          channelID={channelID}
          directory={directory}
          onChange={(allowed_actors) => onChange({ allowed_actors })}
        />
      </Step>
    </Steps>
  );
}

// --- Custom callback --------------------------------------------------------

// CallbackSteps shows the address and secret another system posts to, then
// takes where results go and which caller names count.
function CallbackSteps({ source, onChange, channels }: SourceProps & { channels: Channel[] }) {
  const { t } = useI18n();
  const setup = useAsync(() => api.superAgentGitHubSetup(), []);
  const config = source.config;
  const secret = config.webhook_secret ?? "";
  const secretHidden = secret === REDACTED;
  const channelID = config.channel_id ?? "";
  const selectedChannel = channels.find((item) => item.id === channelID);
  const isSlackChannel = selectedChannel?.type === "slack";
  const feishuDirectory = useFeishuDirectory(isSlackChannel ? "" : channelID, parseActors(config.notify_chat_id ?? ""), []);
  const slackDirectory = useSlackDirectory(isSlackChannel ? channelID : "", parseActors(config.notify_chat_id ?? ""), []);
  const channelLabels = feishuChannelLabels(channels);
  const setConfig = (key: string, value: string) => onChange({ config: { ...config, [key]: value } });
  const address = `${setup.data?.local_url ?? "http://127.0.0.1:8765"}${callbackPath(source)}`;
  const actor = source.allowed_actors[0] ?? "my-system";
  return (
    <Steps>
      <Step index={1} title={t("superAgents.setup.callback.addressTitle")} done={Boolean(secret)}>
        <p>{t("superAgents.setup.callback.addressHelp")}</p>
        <div className="setup-values">
          <Value label={t("superAgents.setup.callback.address")} value={address} />
          <div className="setup-value">
            <span>{t("superAgents.setup.github.secret")}</span>
            <code>{secretHidden ? t("superAgents.setup.callback.secretSaved") : secret ? "•".repeat(8) : "—"}</code>
            <span className="setup-inline-actions">
              <CopyButton value={secretHidden ? "" : secret} />
              <button type="button" className="ghost-action" onClick={() => setConfig("webhook_secret", generateSecret())}><RefreshCw size={13} /> {t("superAgents.setup.github.regenerate")}</button>
            </span>
          </div>
        </div>
        <small className="muted">{t("superAgents.setup.callback.example")}</small>
        <Command value={callbackExample(address, secretHidden ? "<secret>" : secret, actor)} display={callbackExample(address, "<secret>", actor)} />
        <p className="setup-note">{t("superAgents.setup.callback.payloadNote")}</p>
      </Step>
      <Step index={2} title={t("superAgents.setup.feishu.resultsTitle")}>
        <p>{t("superAgents.setup.callback.resultsHelp")}</p>
        {channels.length > 0 && (
          <label className="field">
            <span>{t("superAgents.field.channel")}{requiredKeys(source).includes("channel_id") ? " *" : ""}</span>
            <select value={channelID} onChange={(event) => setConfig("channel_id", event.target.value)}>
              <option value="">{t("superAgents.chooseChannel")}</option>
              {channels.map((item) => <option key={item.id} value={item.id}>{channelLabels.get(item.id)}</option>)}
            </select>
          </label>
        )}
        {channelID && (
          isSlackChannel ? (
            <SlackChatPicker label={t("superAgents.field.notifyChat")} single value={config.notify_chat_id ?? ""}
              channelID={channelID} botName={selectedChannel?.name} directory={slackDirectory} onChange={(value) => setConfig("notify_chat_id", value)} />
          ) : (
            <FeishuChatPicker label={t("superAgents.field.notifyChat")} single value={config.notify_chat_id ?? ""}
              channelID={channelID} directory={feishuDirectory} onChange={(value) => setConfig("notify_chat_id", value)} />
          )
        )}
        <Field source={source} name="instructions" onChange={onChange} />
      </Step>
      <Step index={3} title={t("superAgents.setup.callback.whoTitle")} done={source.allowed_actors.length > 0}>
        <SendersField source={source} onChange={onChange} />
      </Step>
    </Steps>
  );
}
