import { Check, CheckCircle2, Copy, ExternalLink, Loader2, ShieldCheck, XCircle } from "lucide-react";
import { useState } from "react";
import { api, openExternalURL } from "../../api";
import type { Channel, SlackVerifyResult } from "../../api";
import { useI18n } from "../../i18n";
import { formatSlackManifest, slackCreateAppURL } from "./slackManifest";

export function SlackSetupGuide({
  draft,
  onFillName,
}: {
  draft: Partial<Channel>;
  onFillName?: (name: string) => void;
}) {
  const { t } = useI18n();
  const [includeSlashCommand, setIncludeSlashCommand] = useState(true);
  const [copied, setCopied] = useState(false);
  const [verifying, setVerifying] = useState(false);
  const [verifyError, setVerifyError] = useState("");
  const [result, setResult] = useState<SlackVerifyResult | null>(null);

  const botToken = draft.config?.bot_token ?? "";
  const appToken = draft.config?.app_token ?? "";
  const canVerify = Boolean(draft.id || (botToken.trim() && appToken.trim()));
  const manifestOpts = { name: draft.name, includeSlashCommand };

  async function copyManifest() {
    const json = formatSlackManifest(manifestOpts);
    try {
      await navigator.clipboard.writeText(json);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  }

  async function verifyTokens() {
    setVerifying(true);
    setVerifyError("");
    setResult(null);
    try {
      const res = await api.verifySlackSetup(
        {
          channel_id: draft.id,
          bot_token: botToken,
          app_token: appToken,
        },
        draft.target_id,
      );
      setResult(res);
      if (res.ok && res.bot_name && !(draft.name ?? "").trim() && onFillName) {
        onFillName(res.team ? `${res.bot_name} (${res.team})` : res.bot_name);
      }
    } catch (error) {
      setVerifyError(error instanceof Error ? error.message : String(error));
    } finally {
      setVerifying(false);
    }
  }

  return (
    <div className={`qr-setup slack-setup${verifyError || (result && !result.ok) ? " error" : ""}`}>
      <div className="qr-copy">
        <strong>{t("connect.slackGuideTitle")}</strong>
        <span>{t("connect.slackGuideDesc")}</span>
        <small className="subtle-copy">{t("connect.slackGuideTokens")}</small>
        <label className="switch-row compact-field">
          <input
            type="checkbox"
            checked={includeSlashCommand}
            onChange={(event) => setIncludeSlashCommand(event.target.checked)}
          />
          <span>{t("connect.slackIncludeSlashCommand")}</span>
        </label>
        <div className="control-row">
          <button
            type="button"
            className="action"
            onClick={() => openExternalURL(slackCreateAppURL(manifestOpts))}
          >
            <ExternalLink size={14} />
            {t("connect.slackCreateApp")}
          </button>
          <button type="button" className="ghost-action" onClick={() => void copyManifest()}>
            {copied ? <Check size={14} /> : <Copy size={14} />}
            {t(copied ? "connect.slackManifestCopied" : "connect.slackCopyManifest")}
          </button>
          <button
            type="button"
            className="ghost-action"
            disabled={verifying || !canVerify}
            onClick={() => void verifyTokens()}
          >
            {verifying ? <Loader2 className="spin" size={14} /> : <ShieldCheck size={14} />}
            {t(verifying ? "connect.slackVerifying" : "connect.slackVerify")}
          </button>
        </div>
        {verifyError && (
          <span className="error" role="alert">
            <XCircle size={14} /> {verifyError}
          </span>
        )}
        {result && (
          <div className="slack-verify-result" role="status">
            {result.ok ? (
              <span className="success-text">
                <CheckCircle2 size={14} />{" "}
                {t("connect.slackVerifyOk", {
                  bot: result.bot_name || "Slack Bot",
                  team: result.team || "Slack",
                })}
              </span>
            ) : (
              <span className="error">
                <XCircle size={14} />{" "}
                {[result.bot_error, result.socket_error].filter(Boolean).join(" · ") || t("connect.slackVerifyFailed")}
              </span>
            )}
            {result.bot_ok && (result.missing_scopes?.length ?? 0) > 0 && (
              <small className="setup-warn">
                {t("connect.slackVerifyMissingScopes", {
                  count: result.missing_scopes!.length,
                  scopes: result.missing_scopes!.join(", "),
                })}
              </small>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
