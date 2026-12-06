import { useEffect, useState } from "react";
import type { SuperAgent, SuperAgentRouter } from "../../api";
import { useI18n } from "../../i18n";
import { AgentWizard } from "./AgentWizard";
import { SuperAgentDrawer, type SuperAgentFormProps } from "./SuperAgentForm";
import { DEFAULT_TEMPLATE, saveSetupMode, savedSetupMode, startStandard, type AgentTemplateID, type SetupMode } from "./agentSetupModel";

// A new agent is set up one of two ways: Standard Setup, a template and a few
// steps, or Advanced Setup, the full form. Both edit one draft and one router,
// kept here, so moving between them loses nothing.

export type NewAgentSetupProps = Omit<SuperAgentFormProps, "onSave" | "router" | "onRouterChange" | "headerActions"> & {
  // after says what follows a save: Standard Setup opens the new agent's chat.
  onSave: (prepare: () => Promise<SuperAgent>, after?: "chat") => void;
};

export function NewAgentSetup({ onSave, onMachineChange, ...form }: NewAgentSetupProps) {
  const { t } = useI18n();
  const [mode, setMode] = useState<SetupMode>(savedSetupMode);
  const [router, setRouter] = useState<SuperAgentRouter | null>(null);
  // The template the draft was last filled from; none until Standard Setup
  // has been shown.
  const [template, setTemplate] = useState<AgentTemplateID | null>(null);

  // Standard Setup starts from a template, the first time it is shown.
  useEffect(() => {
    if (mode !== "standard" || template) return;
    setTemplate(DEFAULT_TEMPLATE);
    form.onChange(startStandard(form.draft, t));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, template]);

  const choose = (next: SetupMode) => {
    setMode(next);
    saveSetupMode(next);
  };
  // Frameworks and routers are a machine's own, so the router starts again.
  const changeMachine = onMachineChange && ((machine: string) => {
    setRouter(null);
    onMachineChange(machine);
  });
  const modeSwitch = (
    <div className="agent-setup-seg agent-setup-mode" role="group" aria-label={t("agentSetup.mode")}>
      {(["standard", "advanced"] as const).map((item) => (
        <button key={item} type="button" aria-pressed={mode === item} title={t(`agentSetup.mode.${item}Help`)} onClick={() => choose(item)}>
          {t(`agentSetup.mode.${item}`)}
        </button>
      ))}
    </div>
  );

  if (mode === "standard") {
    return (
      <AgentWizard key={form.machine} {...form} router={router} onRouterChange={setRouter} onMachineChange={changeMachine}
        template={template ?? DEFAULT_TEMPLATE} onTemplateChange={setTemplate} headerActions={modeSwitch}
        onCreate={(prepare) => onSave(prepare, "chat")} />
    );
  }
  return (
    <SuperAgentDrawer key={form.machine} {...form} router={router} onRouterChange={setRouter} onMachineChange={changeMachine}
      headerActions={modeSwitch} onSave={(prepare) => onSave(prepare)} />
  );
}
