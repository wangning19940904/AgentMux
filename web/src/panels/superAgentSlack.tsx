import { CheckCircle2, Loader2, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { APIError, api } from "../api";
import type { SlackChat, SlackScopeStatus, SlackUser } from "../api";
import { useI18n } from "../i18n";
import { TokenPicker } from "./superAgentFeishu";
import { parseActors } from "./superAgentModel";

const MAX_NAME_LOOKUP = 50;

type SlackListing<T> = { items: T[]; loading: boolean; error: string; scopes: string[]; truncated: boolean; warnings: string[] };
const idleListing: SlackListing<never> = { items: [], loading: false, error: "", scopes: [], truncated: false, warnings: [] };

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

function missingScopesOf(error: unknown): string[] {
  if (!(error instanceof APIError)) return [];
  const scopes = error.body.scopes;
  return Array.isArray(scopes) ? scopes.filter((scope): scope is string => typeof scope === "string" && scope.trim().length > 0) : [];
}

export type SlackDirectory = {
  chats: SlackListing<SlackChat>;
  members: SlackListing<SlackUser>;
  people: Record<string, SlackUser>;
  loadMembers: () => void;
  lookupEmails: (emails: string[]) => Promise<SlackUser[]>;
  reload: () => void;
};

export function useSlackDirectory(channelID: string, memberChatIDs: string[], actors: string[]): SlackDirectory {
  const [chats, setChats] = useState<SlackListing<SlackChat>>(idleListing);
  const [members, setMembers] = useState<SlackListing<SlackUser>>(idleListing);
  const [looked, setLooked] = useState<Record<string, SlackUser>>({});
  const [membersWanted, setMembersWanted] = useState(false);
  const [generation, setGeneration] = useState(0);
  const attempted = useRef(new Set<string>());
  const prevChannel = useRef(channelID);
  const memberKey = memberChatIDs.join(",");

  useEffect(() => {
    if (prevChannel.current !== channelID) {
      prevChannel.current = channelID;
      setLooked({});
      attempted.current = new Set();
    }
  }, [channelID]);

  useEffect(() => {
    if (!channelID) {
      setChats(idleListing);
      return;
    }
    let current = true;
    setChats((prev) => ({ ...prev, loading: true, error: "", scopes: [], warnings: [] }));
    api.slackChats(channelID).then(
      (list) => {
        if (current) setChats({ items: list.items ?? [], loading: false, error: "", scopes: [], truncated: Boolean(list.truncated), warnings: [] });
      },
      (error) => {
        if (current) setChats({ items: [], loading: false, error: errorText(error), scopes: missingScopesOf(error), truncated: false, warnings: [] });
      },
    );
    return () => { current = false; };
  }, [channelID, generation]);

  useEffect(() => {
    if (!channelID || !membersWanted) {
      setMembers(idleListing);
      return;
    }
    let current = true;
    setMembers((prev) => ({ ...prev, loading: true, error: "", scopes: [], warnings: [] }));
    api.slackMembers(channelID, memberKey ? memberKey.split(",") : []).then(
      (list) => {
        if (current) {
          setMembers({
            items: list.items ?? [],
            loading: false,
            error: "",
            scopes: [],
            truncated: Boolean(list.truncated),
            warnings: list.warnings ?? [],
          });
        }
      },
      (error) => {
        if (current) setMembers({ items: [], loading: false, error: errorText(error), scopes: missingScopesOf(error), truncated: false, warnings: [] });
      },
    );
    return () => { current = false; };
  }, [channelID, memberKey, membersWanted, generation]);

  const people = useMemo(() => {
    const byID: Record<string, SlackUser> = { ...looked };
    for (const member of members.items) {
      const prev = byID[member.user_id];
      byID[member.user_id] = {
        ...prev,
        ...member,
        name: member.name || prev?.name,
        display_name: member.display_name || prev?.display_name,
        email: member.email || prev?.email,
      };
    }
    return byID;
  }, [looked, members.items]);

  const unknownKey = actors
    .filter((id) => /^[UW][A-Z0-9]+$/.test(id) && !people[id]?.display_name && !people[id]?.name)
    .slice(0, MAX_NAME_LOOKUP)
    .join(",");

  useEffect(() => {
    if (!channelID || !unknownKey) return;
    const ids = unknownKey.split(",").filter((id) => !attempted.current.has(id));
    if (ids.length === 0) return;
    ids.forEach((id) => attempted.current.add(id));
    let current = true;
    api.slackUsers(channelID, { user_ids: ids }).then((users) => {
      if (!current || !users.length) return;
      setLooked((prev) => {
        const next = { ...prev };
        for (const user of users) next[user.user_id] = { ...next[user.user_id], ...user };
        return next;
      });
    }).catch(() => undefined);
    return () => { current = false; };
  }, [channelID, unknownKey]);

  const loadMembers = useCallback(() => setMembersWanted(true), []);
  const reload = useCallback(() => {
    attempted.current = new Set();
    setGeneration((value) => value + 1);
  }, []);
  const lookupEmails = useCallback(async (emails: string[]) => {
    const found = await api.slackUsers(channelID, { emails });
    if (found.length) {
      setLooked((prev) => {
        const next = { ...prev };
        for (const user of found) next[user.user_id] = { ...next[user.user_id], ...user };
        return next;
      });
    }
    return found;
  }, [channelID]);

  return { chats, members, people, loadMembers, lookupEmails, reload };
}

function SlackListingStatus({ listing, loadingKey, loadedText, failedKey, onReload }: {
  listing: SlackListing<unknown>;
  loadingKey: string;
  loadedText: string;
  failedKey: string;
  onReload: () => void;
}) {
  const { t } = useI18n();
  const error = listing.scopes.length
    ? t("superAgents.setup.slack.missingScopeHint", { scopes: listing.scopes.join(", ") })
    : listing.error;
  let text = listing.loading ? t(loadingKey) : listing.error ? t(failedKey, { error }) : loadedText;
  if (!listing.loading && !listing.error && listing.truncated) text += ` ${t("superAgents.picker.truncated")}`;
  return (
    <small className={`super-agent-picker-status${listing.error ? " super-agent-problem" : ""}`}>
      <span title={listing.scopes.length ? listing.error : undefined}>{text}</span>
      {!listing.loading && (
        <button type="button" className="ghost-action icon-action" title={t("common.refresh")} aria-label={t("common.refresh")} onClick={onReload}>
          <RefreshCw size={12} />
        </button>
      )}
      {listing.warnings.map((warning) => <span key={warning} className="super-agent-problem">{warning}</span>)}
    </small>
  );
}

export function SlackChatPicker({ label, required, value, single, channelID, botName, directory, onChange }: {
  label: string;
  required?: boolean;
  value: string;
  single?: boolean;
  channelID: string;
  botName?: string;
  directory: SlackDirectory;
  onChange: (value: string) => void;
}) {
  const { t } = useI18n();
  const { chats } = directory;
  const values = parseActors(value);
  const options = useMemo(() => chats.items.map((chat) => ({
    value: chat.chat_id,
    label: chat.name ? `#${chat.name}` : chat.chat_id,
    detail: [
      chat.chat_id,
      chat.is_private && t("superAgents.picker.slackPrivate"),
      chat.bot_in === false && t("superAgents.picker.botAbsent"),
    ].filter(Boolean).join(" · "),
  })), [chats.items, t]);

  const absent = chats.items.filter((chat) => values.includes(chat.chat_id) && chat.bot_in === false);
  const loadedKey = chats.items.length ? "superAgents.picker.slackChatsLoaded" : "superAgents.picker.slackNoChats";
  return (
    <TokenPicker
      label={label}
      required={required}
      single={single}
      options={options}
      values={values}
      placeholder={t(!channelID
        ? "superAgents.picker.slackChannelFirst"
        : single ? "superAgents.picker.slackSearchChat" : "superAgents.picker.slackSearchChats")}
      enterHint={t("superAgents.picker.slackEnterChat")}
      commitOnBlur={/^[CGD][A-Z0-9]+$/}
      onChange={(next) => onChange(next.join(", "))}
      status={channelID && (
        <>
          <SlackListingStatus
            listing={chats}
            onReload={directory.reload}
            loadingKey="superAgents.picker.chatsLoading"
            failedKey="superAgents.picker.chatsFailed"
            loadedText={t(loadedKey, { count: chats.items.length })}
          />
          {absent.map((chat) => (
            <small key={chat.chat_id} className="setup-warn super-agent-add-bot" role="status">
              {t("superAgents.picker.slackInviteBot", { chat: chat.name ? `#${chat.name}` : chat.chat_id, bot: botName || "AgentMux" })}
            </small>
          ))}
        </>
      )}
    />
  );
}

export function SlackActorPicker({ label, values, scoped, help, channelID, directory, onChange }: {
  label: string;
  values: string[];
  scoped: boolean;
  help: string;
  channelID: string;
  directory: SlackDirectory;
  onChange: (values: string[]) => void;
}) {
  const { t } = useI18n();
  const { chats, members, people } = directory;
  const options = useMemo(() => {
    const chatNames = new Map(chats.items.map((chat) => [chat.chat_id, chat.name ? `#${chat.name}` : chat.chat_id]));
    const everyone = [{ value: "*", label: t("superAgents.picker.everyone"), detail: t("superAgents.picker.everyoneDetail") }];
    return [
      ...everyone,
      ...Object.values(people).map((person) => ({
        value: person.user_id,
        label: person.display_name || person.name || person.email || person.user_id,
        detail: [
          person.name && person.display_name && person.name !== person.display_name ? person.name : "",
          person.email,
          (person.chat_ids ?? []).map((id) => chatNames.get(id) || id).join(", "),
        ].filter(Boolean).join(" · ") || person.user_id,
      })),
    ];
  }, [chats.items, people, t]);

  async function onText(text: string) {
    const tokens = parseActors(text);
    const emails = tokens.filter((token) => token.includes("@"));
    const ids = tokens.filter((token) => !token.includes("@"));
    if (emails.length === 0) return { values: ids };
    if (!channelID) return { values: ids, error: t("superAgents.picker.slackChannelFirst") };
    const found = await directory.lookupEmails(emails);
    const missing = emails.filter((email) => !found.some((user) => user.email?.toLowerCase() === email.toLowerCase()));
    return {
      values: [...ids, ...found.map((user) => user.user_id)],
      error: missing.length ? t("superAgents.picker.emailNotFound", { emails: missing.join(", ") }) : undefined,
    };
  }

  const loadedKey = scoped ? "superAgents.picker.membersLoadedChosen" : "superAgents.picker.membersLoaded";
  return (
    <TokenPicker
      label={label}
      required
      values={values}
      options={options}
      onChange={onChange}
      onText={onText}
      placeholder={t(!channelID ? "superAgents.picker.slackChannelFirst" : "superAgents.picker.slackSearchPeople")}
      enterHint={t("superAgents.picker.slackEnterPerson")}
      commitOnBlur={/^([UW][A-Z0-9]+|\*|[^\s@]+@[^\s@]+)$/}
      onFocus={directory.loadMembers}
      help={help}
      status={channelID && (members.loading || members.error || members.items.length > 0) && (
        <SlackListingStatus
          listing={members}
          onReload={directory.reload}
          loadingKey="superAgents.picker.membersLoading"
          failedKey="superAgents.picker.membersFailed"
          loadedText={t(loadedKey, { count: members.items.length })}
        />
      )}
    />
  );
}

export function SlackScopeCheck({ channelID }: { channelID: string }) {
  const { t } = useI18n();
  const [generation, setGeneration] = useState(0);
  const [state, setState] = useState<{ loading: boolean; status?: SlackScopeStatus; error?: string }>({ loading: false });

  useEffect(() => {
    if (!channelID) {
      setState({ loading: false });
      return;
    }
    let current = true;
    setState({ loading: true });
    api.slackScopeStatus(channelID).then(
      (status) => { if (current) setState({ loading: false, status }); },
      (error) => { if (current) setState({ loading: false, error: errorText(error) }); },
    );
    return () => { current = false; };
  }, [channelID, generation]);

  if (!channelID) return null;
  const recheck = (
    <button
      type="button"
      className="ghost-action icon-action"
      title={t("superAgents.setup.feishu.scopesRecheck")}
      aria-label={t("superAgents.setup.feishu.scopesRecheck")}
      onClick={() => setGeneration((value) => value + 1)}
    >
      <RefreshCw size={12} />
    </button>
  );
  if (state.loading) return <p className="setup-scan-status"><Loader2 className="spin" size={15} /> {t("superAgents.setup.feishu.scopesChecking")}</p>;
  if (state.error || !state.status) {
    return <p className="setup-warn super-agent-scope-request">{t("superAgents.setup.feishu.scopesFailed", { error: state.error ?? "" })} {recheck}</p>;
  }
  const missing = state.status.missing ?? [];
  if (missing.length === 0) {
    const identity = [state.status.bot_name, state.status.team].filter(Boolean).join(" · ");
    return (
      <div className="setup-ok" role="status">
        <CheckCircle2 size={15} /> {identity ? t("superAgents.setup.slack.scopesCompleteWithBot", { bot: identity }) : t("superAgents.setup.feishu.scopesComplete")} {recheck}
      </div>
    );
  }
  return (
    <div className="setup-scope-gaps" role="status">
      <p className="setup-warn super-agent-scope-request">
        {t("superAgents.setup.slack.scopesMissing", { count: missing.length, scopes: missing.join(", ") })} {recheck}
      </p>
      <small className="super-agent-scope-request">{t("superAgents.setup.slack.scopesAfter")}</small>
    </div>
  );
}
