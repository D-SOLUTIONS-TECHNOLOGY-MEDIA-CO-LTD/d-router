import { useState } from "react";
import type { Client, View } from "../api/client";
import type { Screen } from "../App";
import { useLanguage } from "../i18n";
import { ModelsEditor, Route, stations } from "../models";
import { Mode, MoveNotice } from "../toolparts";
import { Button, Notice, ProblemNotice, useAction } from "../ui";
import { Autostart } from "./Welcome";

export function Home({ client, view, go }: { client: Client; view: View; go: (screen: Screen, tool?: string) => void }) {
  const { t, language } = useLanguage();
  const [editing, setEditing] = useState(false);
  const { busy, problem, run } = useAction();
  if (editing) return <ModelsEditor client={client} view={view} onDone={() => setEditing(false)} />;

  const paused = view.phase === "paused";
  const compact = (n: number) => n.toLocaleString(language, { notation: "compact", maximumFractionDigits: 1 });
  const mode = (id: string, connected: boolean) => (connected ? go("tools", id) : void run(() => client.setTool(id, false)));
  const shown = view.tools.filter((tool) => tool.installed || tool.connected);
  return (
    <section className="screen">
      <header className="status">
        <h1 className="ds-page-title"><span className={`lamp ${paused ? "warn" : view.phase === "running" ? "go" : "stop"}`} aria-hidden="true" />{t(paused || view.phase === "running" ? `phase.${view.phase}` as "phase.running" : "phase.stopped")}</h1>
        {(paused || view.phase === "running") && (
          <Button kind={paused ? "primary" : "outline"} busy={busy} onClick={() => run(() => client.setPaused(!paused))}>{t(paused ? "home.resume" : "home.pause")}</Button>
        )}
      </header>
      {paused && <p className="ds-muted">{t("phase.paused.do")}</p>}
      <Trouble client={client} view={view} onEdit={() => setEditing(true)} go={go} />
      <ProblemNotice problem={problem} />

      <div className="routes">
        <section>
          <h2>{t("model.main")} <button type="button" className="ds-link" aria-label={`${t("model.edit")} ${t("model.main")}`} onClick={() => setEditing(true)}>{t("model.edit")}</button></h2>
          {view.main.length > 0 ? <Route list={view.main} view={view} /> : <p className="ds-muted">{t("model.none")}</p>}
        </section>
        <section>
          <h2>{t("model.fast")} <button type="button" className="ds-link" aria-label={`${t("model.edit")} ${t("model.fast")}`} onClick={() => setEditing(true)}>{t("model.edit")}</button></h2>
          {view.fast.length > 0 ? <Route list={view.fast} view={view} /> : <p className="ds-muted">{t("model.fast.none")}</p>}
        </section>
      </div>

      <section>
        <h2>{t("nav.tools")}</h2>
        {!shown.some((tool) => tool.connected) && <p className="ds-muted">{t("home.noTools")}</p>}
        <ul className="rows">
          {shown.map((tool) => (
            <li key={tool.id}>
              <span>{tool.name}</span>
              <Mode tool={tool} busy={busy} onChange={(on) => mode(tool.id, on)} />
            </li>
          ))}
        </ul>
      </section>

      <footer className="today">
        <h2>{t("home.today")}</h2>
        <p>
          <span><b>{compact(view.today.requests)}</b> {t("home.requests")}</span>
          <span><b>{compact(view.today.tokens)}</b> {t("home.tokens")}</span>
          <span><b>{compact(view.today.switched)}</b> {t("home.switched")}</span>
        </p>
        <Autostart client={client} view={view} />
      </footer>
    </section>
  );
}

/** Trouble shows the most important problem only: the others often follow from it. */
function Trouble({ client, view, onEdit, go }: { client: Client; view: View; onEdit: () => void; go: (screen: Screen, tool?: string) => void }) {
  const { t } = useLanguage();
  const { busy, problem, run } = useAction();
  if (problem) return <ProblemNotice problem={problem} />;
  if (view.phase === "port_busy" || view.phase === "failed")
    return (
      <Notice tone="stop" title={t(`phase.${view.phase}`, { port: view.port })} detail={view.problem?.detail}
        action={<Button small busy={busy} onClick={() => run(() => client.retry())}>{t("common.retry")}</Button>}>
        {t(`phase.${view.phase}.do`)}
      </Notice>
    );
  if (!view.inPlace) return <MoveNotice client={client} />;
  if (view.providers.length === 0)
    return <Notice tone="stop" title={t("home.noModel")} action={<Button small kind={view.phase === "paused" ? "navy" : "primary"} onClick={() => go("providers")}>{t("home.addProvider")}</Button>}>{t("provider.none")}</Notice>;
  if (view.main.length === 0)
    return <Notice tone="stop" title={t("home.noModel")} action={<Button small kind={view.phase === "paused" ? "navy" : "primary"} onClick={onEdit}>{t("home.noModel.button")}</Button>}>{t("home.noModel.do")}</Notice>;
  if (!stations(view.main, view.providers).includes("answering"))
    return (
      <Notice tone="stop" title={t("home.allFailed")} detail={view.providers.flatMap((p) => (p.lastError ? [`${p.name}: ${p.lastError.reason} (${p.lastError.status})`] : [])).join("; ")}
        action={<Button small onClick={() => go("providers")}>{t("nav.providers")}</Button>}>
        {t("home.allFailed.do")}
      </Notice>
    );
  if (view.refusal) {
    const tool = view.tools.find((x) => x.id === view.refusal?.tool);
    if (!tool) return <Notice tone="warn" title={t("home.refused.other")} action={<Button small onClick={() => go("tools")}>{t("nav.tools")}</Button>}>{t("home.refused.other.do")}</Notice>;
    return (
      <Notice tone="warn" title={t("home.refused", { tool: tool.name })}
        action={<Button small busy={busy} onClick={() => run(() => client.setTool(tool.id, true))}>{t("home.reconnect")}</Button>}>
        {t("home.refused.do")}
      </Notice>
    );
  }
  const bad = view.providers.find((p) => p.state === "check_key");
  if (bad)
    return (
      <Notice tone="warn" title={`${bad.name}: ${t("provider.state.check_key").toLocaleLowerCase()}`} action={<Button small onClick={() => go("providers")}>{t("provider.changeKey")}</Button>}>
        {t("problem.bad_key.do")}
      </Notice>
    );
  const wrong = view.tools.find((x) => x.wrongPort);
  if (wrong)
    return (
      <Notice tone="warn" title={wrong.name} action={<Button small busy={busy} onClick={() => run(() => client.setTool(wrong.id, true))}>{t("home.reconnect")}</Button>}>
        {t("tool.wrongPort")}
      </Notice>
    );
  return null;
}
