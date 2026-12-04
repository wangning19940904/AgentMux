import { ArrowLeft, Cable, ShieldCheck, Smartphone } from "lucide-react";
import { useEffect, type MouseEvent, type ReactNode } from "react";
import { useI18n } from "../i18n";
import { useBootSplash } from "./bootSplash";
import { hostedPath } from "./hostedRoute";
import { MuxDiagram } from "./MuxDiagram";

// HostedAuthFrame is the sign-in page of a hosted Console: the story of
// what is on the other side on one half, the sign-in card on the other.
// The card's content is SignInScreen's, the same as everywhere else.
export function HostedAuthFrame({ children, busy, onHome }: {
  children: ReactNode;
  busy?: boolean;
  onHome?: () => void;
}) {
  const { t } = useI18n();

  useEffect(() => {
    const previous = document.title;
    document.title = t("hosted.signInPageTitle");
    return () => {
      document.title = previous;
    };
  }, [t]);

  const home = (event: MouseEvent<HTMLAnchorElement>) => {
    if (!onHome || event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
    event.preventDefault();
    onHome();
  };

  return (
    <div className="hosted hosted-auth">
      <aside className="hosted-auth-story">
        <div className="hosted-backdrop" aria-hidden="true" />
        <a className="hosted-brand" href={hostedPath("home")} onClick={home}>
          <img src="/icons/icon-192.png" alt="" aria-hidden="true" />
          <span>AgentMux</span>
        </a>
        <div className="hosted-auth-pitch">
          <p className="hosted-kicker">{t("hosted.authKicker")}</p>
          <h2>
            {t("hosted.authTitleLead")}{" "}
            <span className="hosted-gradient-text">{t("hosted.authTitleAccent")}</span>
          </h2>
          <ul className="hosted-auth-points">
            <li><Cable size={15} aria-hidden="true" /><span>{t("hosted.authPointMachines")}</span></li>
            <li><ShieldCheck size={15} aria-hidden="true" /><span>{t("hosted.authPointApprovals")}</span></li>
            <li><Smartphone size={15} aria-hidden="true" /><span>{t("hosted.authPointPhone")}</span></li>
          </ul>
        </div>
        <MuxDiagram className="hosted-auth-diagram" />
        <p className="hosted-auth-host">{window.location.host}</p>
      </aside>
      <main className="hosted-auth-main">
        <div className="hosted-auth-column">
          <a className="hosted-auth-back" href={hostedPath("home")} onClick={home}>
            <ArrowLeft size={14} aria-hidden="true" /> {t("hosted.backHome")}
          </a>
          <a className="hosted-brand hosted-auth-mobile-brand" href={hostedPath("home")} onClick={home}>
            <img src="/icons/icon-192.png" alt="" aria-hidden="true" />
            <span>AgentMux</span>
          </a>
          <section className="sign-in-card hosted-card" aria-busy={busy || undefined}>
            {children}
          </section>
          <p className="hosted-auth-note"><ShieldCheck size={13} aria-hidden="true" />{t("hosted.authNote")}</p>
        </div>
      </main>
    </div>
  );
}

// HostedSplash fills a hosted page while it asks who is signed in, in the
// hosted look, so the local Console's light screen never flashes first. The
// loading screen itself is index.html's, held up while this is shown.
export function HostedSplash() {
  useBootSplash(true);
  return (
    <div className="hosted hosted-splash" aria-busy="true">
      <img src="/icons/icon-192.png" alt="" aria-hidden="true" />
    </div>
  );
}
