import type { TargetMetadata } from "../api";
import { useI18n } from "../i18n";
import { localMachineLabel } from "../machineLabel";

export function TargetBadge({ target_id, target_name }: TargetMetadata) {
  const { t } = useI18n();
  if (!target_id) return null;
  return <span className="target-badge">{target_id === "local" ? localMachineLabel(t) : target_name || target_id}</span>;
}

export function targetKey(targetID: string | undefined, resourceID: string) {
  return `${targetID || "local"}::${resourceID}`;
}
