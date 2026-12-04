import {
  ArrowRight, BarChart3, Bot, Cable, Download, Gauge, Languages, Laptop, LogIn, MailOpen, MonitorSmartphone, PlugZap, Share, ShieldCheck,
  Smartphone, SquarePlus, Tablet, Terminal,
} from "lucide-react";
import { useEffect, useState, type MouseEvent, type ReactNode } from "react";
import { useI18n, type Language } from "../i18n";
import { DOWNLOADS, visitorPlatform, type VisitorPlatform } from "./downloads";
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
          <a href="#download" onClick={jump("download")}>{t("hosted.navDownload")}</a>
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

        <DownloadSection host={host} />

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

// DownloadSection offers the apps: the Mac app and the Android APK from the
// project's GitHub releases, and for iPhone and iPad the Console itself added
// to the Home Screen, as there is no App Store listing.
function DownloadSection({ host }: { host: string }) {
  const { t } = useI18n();
  const [platform] = useState<VisitorPlatform>(() => visitorPlatform());
  const thisDevice = (card: VisitorPlatform) => platform === card
    ? <span className="hosted-download-here">{t("hosted.downloadThisDevice")}</span>
    : null;

  return (
    <section className="hosted-section" id="download" aria-labelledby="hosted-download-title">
      <header className="hosted-section-head">
        <p className="hosted-kicker">{t("hosted.downloadKicker")}</p>
        <h2 id="hosted-download-title">{t("hosted.downloadTitle")}</h2>
        <p className="hosted-section-lede">{t("hosted.downloadLede", { host })}</p>
      </header>
      <div className="hosted-downloads">
        <article className={`hosted-download${platform === "mac" ? " is-here" : ""}`}>
          <header className="hosted-download-head">
            <span className="hosted-feature-icon" aria-hidden="true"><Laptop size={18} /></span>
            <h3>{t("hosted.downloadMacTitle")}</h3>
            {thisDevice("mac")}
          </header>
          <p>{t("hosted.downloadMacBody", { host })}</p>
          <div className="hosted-download-actions">
            <a className="hosted-button hosted-button-primary" href={DOWNLOADS.macArm64} download>
              <Download size={15} aria-hidden="true" /> {t("hosted.downloadMacArm")}
            </a>
            <a className="hosted-button hosted-button-ghost" href={DOWNLOADS.macAmd64} download>
              {t("hosted.downloadMacIntel")}
            </a>
          </div>
          <p className="hosted-download-note">{t("hosted.downloadMacNote")}</p>
        </article>

        <article className={`hosted-download${platform === "android" ? " is-here" : ""}`}>
          <header className="hosted-download-head">
            <span className="hosted-feature-icon" aria-hidden="true"><Smartphone size={18} /></span>
            <h3>{t("hosted.downloadAndroidTitle")}</h3>
            {thisDevice("android")}
          </header>
          <p>{t("hosted.downloadAndroidBody")}</p>
          <div className="hosted-download-actions">
            <a className="hosted-button hosted-button-primary" href={DOWNLOADS.android} download>
              <Download size={15} aria-hidden="true" /> {t("hosted.downloadAndroidButton")}
            </a>
          </div>
          <p className="hosted-download-note">{t("hosted.downloadAndroidNote")}</p>
        </article>

        <article className={`hosted-download${platform === "ios" ? " is-here" : ""}`}>
          <header className="hosted-download-head">
            <span className="hosted-feature-icon" aria-hidden="true"><Tablet size={18} /></span>
            <h3>{t("hosted.downloadIosTitle")}</h3>
            {thisDevice("ios")}
          </header>
          <p>{t("hosted.downloadIosBody")}</p>
          <ol className="hosted-download-steps">
            <li><span className="hosted-download-step-icon" aria-hidden="true"><MonitorSmartphone size={14} /></span>{t("hosted.downloadIosStep1", { host })}</li>
            <li><span className="hosted-download-step-icon" aria-hidden="true"><Share size={14} /></span>{t("hosted.downloadIosStep2")}</li>
            <li><span className="hosted-download-step-icon" aria-hidden="true"><SquarePlus size={14} /></span>{t("hosted.downloadIosStep3")}</li>
          </ol>
        </article>
      </div>
    </section>
  );
}
