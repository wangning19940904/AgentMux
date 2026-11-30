import { Store } from "lucide-react";
import { useI18n } from "../i18n";

export function MarketplacePanel() {
  const { t } = useI18n();
  return (
    <div className="marketplace-coming-soon" role="status">
      <Store size={24} aria-hidden="true" />
      <p>{t("marketplace.comingSoon")}</p>
    </div>
  );
}
