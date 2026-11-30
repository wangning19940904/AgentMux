import { CheckCircle2, Download, ExternalLink, RefreshCw } from "lucide-react";
import { api, isDesktopApp } from "../api";
import { applyAppUpdate, checkAppUpdate, useAppUpdate } from "../desktopUpdate";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";

export function AboutSettings() {
  const { t } = useI18n();
  const appStatus = useAsync(() => api.localStatus(), []);
  const { status: updateInfo, phase: updatePhase, error: updateError } = useAppUpdate();

  const desktop = isDesktopApp();
  const currentVersion = (appStatus.data?.version || updateInfo?.current_version || "").replace(/^v/, "");

  const checkForUpdates = async () => {
    await checkAppUpdate(currentVersion, { force: true });
  };

  const applyUpdate = async () => {
    await applyAppUpdate();
  };

  return (
    <section className="settings-group settings-appearance">
      <div className="settings-heading">
        <div>
          <h2>{t("settings.softwareUpdate")}</h2>
          <p className="subtle-copy">{t("settings.softwareUpdateHint")}</p>
        </div>
        <button
          className="ghost-action"
          type="button"
          disabled={(!desktop && !currentVersion) || updatePhase === "checking" || updatePhase === "installing"}
          onClick={() => void checkForUpdates()}
        >
          <RefreshCw size={14} className={updatePhase === "checking" ? "spin" : ""} />
          {updatePhase === "checking" ? t("settings.checking") : t("settings.checkForUpdates")}
        </button>
      </div>
      <div className="software-update-body">
        <img src="/agentmux-logo.png" alt="" aria-hidden="true" />
        <div className="software-update-copy">
          <strong>AgentMux {currentVersion ? `v${currentVersion}` : "—"}</strong>
          {!updateInfo && <span>{t("settings.currentVersion")}</span>}
          {updateInfo && !updateInfo.update_available && (
            <span className="software-update-current">
              <CheckCircle2 size={15} />
              {t("settings.upToDate")}
            </span>
          )}
          {updateInfo?.update_available && (
            <span>{t("settings.updateAvailable", { version: `v${updateInfo.latest_version ?? ""}` })}</span>
          )}
          {!desktop && <small>{t("settings.webUpdateHint")}</small>}
        </div>
        {updateInfo?.update_available && (
          <button
            className="action software-update-action"
            type="button"
            disabled={updatePhase === "installing"}
            onClick={() => void applyUpdate()}
          >
            {updateInfo.supported ? <Download size={15} /> : <ExternalLink size={15} />}
            {updatePhase === "installing"
              ? t("settings.installing")
              : updateInfo.supported
                ? t("settings.updateNow")
                : t("settings.openDownload")}
          </button>
        )}
      </div>
      {updateError && <div className="software-update-error">{t("settings.updateFailed")}: {updateError}</div>}
    </section>
  );
}
