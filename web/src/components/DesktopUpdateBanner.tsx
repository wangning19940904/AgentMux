import { Download, ExternalLink } from "lucide-react";
import { applyAppUpdate, dismissAppUpdate, useAppUpdate } from "../desktopUpdate";
import { useI18n } from "../i18n";

export function DesktopUpdateBanner() {
  const { t } = useI18n();
  const { status, phase, error, dismissedVersion } = useAppUpdate();

  const latestVersion = status?.latest_version?.replace(/^v/, "") ?? "";
  if (!status?.update_available || !latestVersion || dismissedVersion === latestVersion) {
    return null;
  }

  const installing = phase === "installing";
  return (
    <div className="connection-banner visible update" role="status">
      <Download size={15} aria-hidden="true" />
      <span>
        {t("settings.updateAvailable", { version: `v${latestVersion}` })}
        {phase === "error" && error ? ` · ${t("settings.updateFailed")}: ${error}` : ""}
      </span>
      {(status.supported || status.release_url) && (
        <button
          type="button"
          className={status.supported ? "action" : "ghost-action"}
          disabled={installing}
          onClick={() => void applyAppUpdate()}
        >
          {!status.supported && <ExternalLink size={14} aria-hidden="true" />}
          {installing
            ? t("settings.installing")
            : status.supported
              ? t("settings.updateNow")
              : t("settings.openDownload")}
        </button>
      )}
      {!installing && (
        <button
          type="button"
          className="ghost-action"
          onClick={() => dismissAppUpdate(latestVersion)}
        >
          {t("common.close")}
        </button>
      )}
    </div>
  );
}
