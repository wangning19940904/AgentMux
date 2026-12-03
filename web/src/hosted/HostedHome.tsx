import {
  ArrowRight, BarChart3, Bot, Cable, Gauge, Languages, LogIn, MailOpen, MonitorSmartphone, PlugZap, ShieldCheck, Smartphone, Terminal,
} from "lucide-react";
import { useEffect, type MouseEvent, type ReactNode } from "react";
import { useI18n, type Language } from "../i18n";
import { hostedPath, type HostedRoute } from "./hostedRoute";
import { MuxDiagram } from "./MuxDiagram";

// HostedHome is the front page of a hub that hosts its Console for people
// elsewhere, shown to visitors who are not signed in. It says what AgentMux
// is and leads to sign-in or sign-up; it holds no data of the hub's own.
export function HostedHome({ onNavigate, language, onLanguageChange }: {
  onNavigate: (route: HostedRoute) => void;
  language: Language;
  onLanguageChange?: (language: Language) => void;
}) {
  const { t } = useI18n();
  const host = window.location.host;

  useEffect(() => {
    const previous = document.title;
    document.title = t("hosted.pageTitle");
    return () => {
      document.title = previous;
    };
  }, [t]);

  const go = (route: HostedRoute) => (event: MouseEvent<HTMLAnchorElement>) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
    event.preventDefault();
    onNavigate(route);
  };
  const jump = (target: string) => (event: MouseEvent<HTMLAnchorElement>) => {
    event.preventDefault();
    document.getElementById(target)?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  const steps: { icon: ReactNode; title: string; body: string; extra?: ReactNode }[] = [
    { icon: <LogIn size={17} />, title: t("hosted.step1Title"), body: t("hosted.step1Body") },
    {
      icon: <Cable size={17} />, title: t("hosted.step2Title"), body: t("hosted.step2Body"),
      extra: (
        <pre className="hosted-terminal" aria-label={t("hosted.step2Command")}>
          <span className="hosted-terminal-comment"># {t("hosted.step2Comment")}</span>{"\n"}
          <span className="hosted-terminal-prompt">$</span> amux join <span className="hosted-terminal-arg">&lt;{t("hosted.step2Token")}&gt;</span>
        </pre>
      ),
    },
    { icon: <MonitorSmartphone size={17} />, title: t("hosted.step3Title"), body: t("hosted.step3Body") },
  ];
  const features: { icon: ReactNode; title: string; body: string }[] = [
    { icon: <Bot size={18} />, title: t("hosted.featureAgentsTitle"), body: t("hosted.featureAgentsBody") },
    { icon: <PlugZap size={18} />, title: t("hosted.featureChannelsTitle"), body: t("hosted.featureChannelsBody") },
    { icon: <ShieldCheck size={18} />, title: t("hosted.featureApprovalsTitle"), body: t("hosted.featureApprovalsBody") },
    { icon: <BarChart3 size={18} />, title: t("hosted.featureUsageTitle"), body: t("hosted.featureUsageBody") },
    { icon: <Gauge size={18} />, title: t("hosted.featureMachinesTitle"), body: t("hosted.featureMachinesBody") },
    { icon: <MailOpen size={18} />, title: t("hosted.featureMailboxTitle"), body: t("hosted.featureMailboxBody") },
  ];

  const languageToggle = onLanguageChange ? (
    <button type="button" className="hosted-lang" onClick={() => onLanguageChange(language === "zh" ? "en" : "zh")}
      aria-label={t("hosted.switchLanguage")} title={t("hosted.switchLanguage")}>
      <Languages size={14} aria-hidden="true" /> {language === "zh" ? "EN" : "中文"}
    </button>
  ) : null;

  return (
    <div className="hosted hosted-home">
      <div className="hosted-backdrop" aria-hidden="true" />
      <header className="hosted-nav">
        <a className="hosted-brand" href={hostedPath("home")} onClick={go("home")}>
          <img src="/icons/icon-192.png" alt="" aria-hidden="true" />
          <span>AgentMux</span>
        </a>
        <nav className="hosted-nav-links" aria-label={t("hosted.navLabel")}>
          <a href="#how" onClick={jump("how")}>{t("hosted.navHow")}</a>
          <a href="#features" onClick={jump("features")}>{t("hosted.navFeatures")}</a>
        </nav>
        <div className="hosted-nav-actions">
          {languageToggle}
          <a className="hosted-button hosted-button-quiet" href={hostedPath("sign-in")} onClick={go("sign-in")}>{t("auth.signIn")}</a>
          <a className="hosted-button hosted-button-primary hosted-nav-cta" href={hostedPath("sign-up")} onClick={go("sign-up")}>
            {t("hosted.getStarted")}
          </a>
        </div>
      </header>

      <main>
        <section className="hosted-hero">
          <div className="hosted-hero-copy">
            <p className="hosted-eyebrow"><span className="hosted-eyebrow-dot" aria-hidden="true" />{t("hosted.eyebrow", { host })}</p>
            <h1>
              {t("hosted.heroLead")}{" "}
              <span className="hosted-gradient-text">{t("hosted.heroAccent")}</span>
            </h1>
            <p className="hosted-lede">{t("hosted.lede")}</p>
            <div className="hosted-hero-actions">
              <a className="hosted-button hosted-button-primary hosted-button-large" href={hostedPath("sign-up")} onClick={go("sign-up")}>
                {t("hosted.createAccount")} <ArrowRight size={16} aria-hidden="true" />
              </a>
              <a className="hosted-button hosted-button-ghost hosted-button-large" href={hostedPath("sign-in")} onClick={go("sign-in")}>
                {t("hosted.haveAccount")}
              </a>
            </div>
            <ul className="hosted-proof">
              <li><Terminal size={14} aria-hidden="true" />{t("hosted.proofLocal")}</li>
              <li><Cable size={14} aria-hidden="true" />{t("hosted.proofDialOut")}</li>
              <li><Smartphone size={14} aria-hidden="true" />{t("hosted.proofPhone")}</li>
            </ul>
          </div>
          <div className="hosted-hero-visual">
            <div className="hosted-visual-frame">
              <div className="hosted-visual-bar" aria-hidden="true">
                <span /><span /><span />
                <em>{t("hosted.visualCaption")}</em>
              </div>
              <MuxDiagram />
            </div>
          </div>
        </section>

        <section className="hosted-section" id="how" aria-labelledby="hosted-how-title">
          <header className="hosted-section-head">
            <p className="hosted-kicker">{t("hosted.howKicker")}</p>
            <h2 id="hosted-how-title">{t("hosted.howTitle")}</h2>
          </header>
          <ol className="hosted-steps">
            {steps.map((step, index) => (
              <li key={step.title} className="hosted-step">
                <span className="hosted-step-number" aria-hidden="true">{String(index + 1).padStart(2, "0")}</span>
                <span className="hosted-step-icon" aria-hidden="true">{step.icon}</span>
                <h3>{step.title}</h3>
                <p>{step.body}</p>
                {step.extra}
              </li>
            ))}
          </ol>
        </section>

        <section className="hosted-section" id="features" aria-labelledby="hosted-features-title">
          <header className="hosted-section-head">
            <p className="hosted-kicker">{t("hosted.featuresKicker")}</p>
            <h2 id="hosted-features-title">{t("hosted.featuresTitle")}</h2>
          </header>
          <div className="hosted-features">
            {features.map((feature) => (
              <article key={feature.title} className="hosted-feature">
                <span className="hosted-feature-icon" aria-hidden="true">{feature.icon}</span>
                <h3>{feature.title}</h3>
                <p>{feature.body}</p>
              </article>
            ))}
          </div>
        </section>

        <section className="hosted-closing" aria-labelledby="hosted-closing-title">
          <h2 id="hosted-closing-title">{t("hosted.closingTitle")}</h2>
          <p>{t("hosted.closingBody")}</p>
          <div className="hosted-hero-actions">
            <a className="hosted-button hosted-button-primary hosted-button-large" href={hostedPath("sign-up")} onClick={go("sign-up")}>
              {t("hosted.createAccount")} <ArrowRight size={16} aria-hidden="true" />
            </a>
            <a className="hosted-button hosted-button-ghost hosted-button-large" href={hostedPath("sign-in")} onClick={go("sign-in")}>
              {t("auth.signIn")}
            </a>
          </div>
        </section>
      </main>

      <footer className="hosted-footer">
        <span className="hosted-footer-brand">
          <img src="/icons/icon-192.png" alt="" aria-hidden="true" /> AgentMux
        </span>
        <span className="hosted-footer-host">{host}</span>
        {languageToggle}
      </footer>
    </div>
  );
}
