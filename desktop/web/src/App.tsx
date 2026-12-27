import { useCallback, useEffect, useState } from "react";
import { problemOf, type Client, type Problem, type View } from "./api/client";
import { Language, useLanguage } from "./i18n";
import { Home } from "./screens/Home";
import { Providers } from "./screens/Providers";
import { Tools } from "./screens/Tools";
import { Welcome } from "./screens/Welcome";
import { Button, Details, Mark, useAction } from "./ui";

export type Screen = "home" | "providers" | "tools";

/** useView reads the state again after each change; an older answer does not replace a newer one. */
function useView(client: Client) {
  const [view, setView] = useState<View | null>(null);
  const [problem, setProblem] = useState<Problem | null>(null);
  useEffect(() => {
    let asked = 0;
    let shown = 0;
    const read = () => {
      const n = ++asked;
      client.view().then(
        (v) => {
          if (n <= shown) return;
          shown = n;
          setView(v);
          setProblem(null);
        },
        (error) => setProblem(problemOf(error)),
      );
    };
    const stop = client.onChanged(read);
    read();
    return () => {
      shown = Infinity;
      stop();
    };
  }, [client]);
  return { view, problem };
}

export function App({ client }: { client: Client }) {
  const { view, problem } = useView(client);
  const language = view?.language ?? (navigator.language.startsWith("vi") ? "vi" : "en");
  useEffect(() => {
    document.documentElement.lang = language;
  }, [language]);
  return (
    <Language language={language}>
      {view ? <Window client={client} view={view} /> : problem && <main className="screen"><Details text={problem.detail} /></main>}
    </Language>
  );
}

function Window({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const [{ screen, tool, round }, setScreen] = useState<{ screen: Screen; tool?: string; round: number }>({ screen: "home", round: 0 });
  const go = useCallback((next: Screen, id?: string) => setScreen((s) => ({ screen: next, tool: id, round: s.round + 1 })), []);
  useEffect(() => client.onTool((id) => go("tools", id)), [client, go]);
  // Without the settings there is nothing else to show.
  if (view.port === 0) return <Waiting client={client} view={view} />;
  if (view.welcome) return <><Bar client={client} view={view} /><Welcome client={client} view={view} /></>;
  return (
    <>
      <Bar client={client} view={view}>
        <nav>
          {(["home", "providers", "tools"] as const).map((s) => (
            <button key={s} type="button" aria-current={screen === s ? "page" : undefined} onClick={() => go(s)}>{t(`nav.${s}`)}</button>
          ))}
        </nav>
      </Bar>
      <main>
        {screen === "home" && <Home client={client} view={view} go={go} />}
        {screen === "providers" && <Providers client={client} view={view} />}
        {screen === "tools" && <Tools key={round} client={client} view={view} open={tool} />}
      </main>
    </>
  );
}

function Bar({ client, view, children }: { client: Client; view: View; children?: React.ReactNode }) {
  const { t } = useLanguage();
  return (
    <div className="bar" data-ground="dark">
      {children ? <Mark /> : <span className="ds-logo"><Mark /><span aria-hidden="true">Solutions</span></span>}
      {children}
      <div className="languages" role="radiogroup" aria-label={t("common.language")}>
        {(["vi", "en"] as const).map((l) => (
          <label key={l}>
            <input type="radio" name="language" checked={view.language === l} onChange={() => void client.setLanguage(l).catch(() => {})} />
            <span>{l.toUpperCase()}</span>
          </label>
        ))}
      </div>
    </div>
  );
}

function Waiting({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const { busy, run } = useAction();
  const phase = view.phase === "in_use" || view.phase === "waiting_keychain" || view.phase === "failed" ? view.phase : "opening";
  const waits = phase === "opening" || phase === "waiting_keychain";
  // The keychain has a text of its own, which says more than "failed".
  const keychain = phase === "failed" && view.problem?.code === "keychain";
  return (
    <main className="waiting" data-ground="dark" role={waits ? "status" : "alert"}>
      <span className={waits ? "signal busy" : "signal"} aria-hidden="true" />
      <h1 className="ds-page-title">{t(keychain ? "problem.keychain" : `phase.${phase}`)}</h1>
      <p>{t(keychain ? "problem.keychain.do" : `phase.${phase}.do`)}</p>
      {!waits && <Button kind="primary" busy={busy} onClick={() => run(() => client.retry())}>{t("common.retry")}</Button>}
      {!waits && view.problem && <Details text={view.problem.detail} />}
    </main>
  );
}
