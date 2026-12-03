import { useId } from "react";
import { useI18n } from "../i18n";

// MuxDiagram is the hosted pages' picture of what AgentMux does: messages
// and triggers come in on the left, the hub routes them, and agents on the
// person's own machines do the work on the right. Pulses run along the
// wires; they are hidden when the visitor asks for reduced motion.
const SOURCES = ["hosted.wire.feishu", "hosted.wire.slack", "hosted.wire.telegram", "hosted.wire.email", "hosted.wire.github", "hosted.wire.schedule"];
const TARGETS: { agent: string; machine: string }[] = [
  { agent: "Claude Code", machine: "hosted.wire.laptop" },
  { agent: "Codex", machine: "hosted.wire.macmini" },
  { agent: "Gemini", machine: "hosted.wire.server" },
  { agent: "Cursor", machine: "hosted.wire.workstation" },
];

const HUB = { x: 240, y: 200, r: 44 };
const SOURCE_Y = (index: number) => 40 + index * 64;
const TARGET_Y = (index: number) => 62 + index * 92;

export function MuxDiagram({ className = "" }: { className?: string }) {
  const { t } = useI18n();
  const id = useId().replace(/:/g, "");
  const inPath = (index: number) => {
    const y = SOURCE_Y(index);
    return `M112 ${y} C 172 ${y}, 168 ${HUB.y}, ${HUB.x - HUB.r - 2} ${HUB.y}`;
  };
  const outPath = (index: number) => {
    const y = TARGET_Y(index);
    return `M${HUB.x + HUB.r + 2} ${HUB.y} C 312 ${HUB.y}, 304 ${y}, 356 ${y}`;
  };

  return (
    <svg className={`mux-diagram ${className}`} viewBox="0 0 480 400" role="img" aria-label={t("hosted.diagramLabel")}>
      <defs>
        <linearGradient id={`${id}-wire-in`} x1="0" x2="1" y1="0" y2="0">
          <stop offset="0" stopColor="var(--hosted-wire)" />
          <stop offset="1" stopColor="var(--hosted-cyan)" stopOpacity="0.85" />
        </linearGradient>
        <linearGradient id={`${id}-wire-out`} x1="0" x2="1" y1="0" y2="0">
          <stop offset="0" stopColor="var(--hosted-blue)" stopOpacity="0.85" />
          <stop offset="1" stopColor="var(--hosted-wire)" />
        </linearGradient>
        <radialGradient id={`${id}-hub-glow`}>
          <stop offset="0" stopColor="var(--hosted-blue)" stopOpacity="0.55" />
          <stop offset="1" stopColor="var(--hosted-blue)" stopOpacity="0" />
        </radialGradient>
        <clipPath id={`${id}-hub-clip`}>
          <circle cx={HUB.x} cy={HUB.y} r={HUB.r - 10} />
        </clipPath>
      </defs>

      {SOURCES.map((_, index) => (
        <path key={`in-${index}`} id={`${id}-in-${index}`} d={inPath(index)} className="mux-wire" stroke={`url(#${id}-wire-in)`} />
      ))}
      {TARGETS.map((_, index) => (
        <path key={`out-${index}`} id={`${id}-out-${index}`} d={outPath(index)} className="mux-wire" stroke={`url(#${id}-wire-out)`} />
      ))}

      <g className="mux-pulses" aria-hidden="true">
        {SOURCES.map((_, index) => (
          <Pulse key={`pulse-in-${index}`} path={`#${id}-in-${index}`} radius={2.6} className="mux-pulse-in"
            duration={2.6} begin={index * 0.43} />
        ))}
        {TARGETS.map((_, index) => (
          <Pulse key={`pulse-out-${index}`} path={`#${id}-out-${index}`} radius={3} className="mux-pulse-out"
            duration={2.2} begin={1.3 + index * 0.55} />
        ))}
      </g>

      {SOURCES.map((key, index) => {
        const y = SOURCE_Y(index);
        return (
          <g key={key} className="mux-node mux-source">
            <rect x="8" y={y - 16} width="104" height="32" rx="9" />
            <circle cx="24" cy={y} r="3.2" className="mux-led" />
            <text x="34" y={y + 4}>{t(key)}</text>
          </g>
        );
      })}

      {TARGETS.map((target, index) => {
        const y = TARGET_Y(index);
        return (
          <g key={target.agent} className="mux-node mux-target">
            <rect x="356" y={y - 24} width="116" height="48" rx="10" />
            <text x="370" y={y - 3} className="mux-agent">{target.agent}</text>
            <text x="370" y={y + 13} className="mux-machine">{t(target.machine)}</text>
            <circle cx="458" cy={y - 7} r="3" className="mux-led mux-led-live" />
          </g>
        );
      })}

      <circle cx={HUB.x} cy={HUB.y} r={HUB.r + 42} fill={`url(#${id}-hub-glow)`} className="mux-hub-glow" />
      <circle cx={HUB.x} cy={HUB.y} r={HUB.r + 14} className="mux-hub-ring mux-hub-ring-outer" />
      <circle cx={HUB.x} cy={HUB.y} r={HUB.r} className="mux-hub-ring" />
      <image href="/icons/icon-192.png" x={HUB.x - HUB.r + 10} y={HUB.y - HUB.r + 10} width={(HUB.r - 10) * 2} height={(HUB.r - 10) * 2}
        clipPath={`url(#${id}-hub-clip)`} preserveAspectRatio="xMidYMid slice" />
      <text x={HUB.x} y={HUB.y + HUB.r + 30} textAnchor="middle" className="mux-hub-label">{t("hosted.wire.hub")}</text>
    </svg>
  );
}

// Pulse runs along one wire. It stays invisible until its first run starts
// (an animated circle sits at the origin before then) and fades at both ends.
function Pulse({ path, radius, className, duration, begin }: {
  path: string;
  radius: number;
  className: string;
  duration: number;
  begin: number;
}) {
  const dur = `${duration}s`;
  const start = `${begin.toFixed(2)}s`;
  return (
    <circle r={radius} className={`mux-pulse ${className}`} opacity="0">
      <animateMotion dur={dur} begin={start} repeatCount="indefinite" calcMode="spline" keyTimes="0;1" keySplines="0.45 0 0.35 1">
        <mpath href={path} />
      </animateMotion>
      <animate attributeName="opacity" dur={dur} begin={start} repeatCount="indefinite" values="0;1;1;0" keyTimes="0;0.12;0.82;1" />
    </circle>
  );
}
