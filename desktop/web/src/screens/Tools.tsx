import { useState } from "react";
import type { Client, ToolView, View } from "../api/client";
import { useLanguage } from "../i18n";
import { Changes, Consequences, Mode, MoveNotice } from "../toolparts";
import { Button, Notice, ProblemNotice, useAction } from "../ui";

export function Tools({ client, view, open }: { client: Client; view: View; open?: string }) {
  const { t } = useLanguage();
  return (
    <section className="screen">
      <h1 className="ds-page-title">{t("nav.tools")}</h1>
      <p className="ds-muted">{t("tool.about")}</p>
      {!view.inPlace && <MoveNotice client={client} />}
      <ul className="cards">
        {view.tools.map((tool) => <Tool key={tool.id} client={client} view={view} tool={tool} startOpen={tool.id === open} />)}
      </ul>
    </section>
  );
}

function Tool({ client, view, tool, startOpen }: { client: Client; view: View; tool: ToolView; startOpen: boolean }) {
  const { t } = useLanguage();
  const [asking, setAsking] = useState(startOpen && !tool.connected && view.inPlace);
  const [done, setDone] = useState<"" | "connected" | "disconnected">("");
  const { busy, problem, run } = useAction();
  const set = (connected: boolean) => run(async () => {
    setDone("");
    await client.setTool(tool.id, connected);
    setAsking(false);
    setDone(connected ? "connected" : "disconnected");
  });
  const repair = tool.wrongPort || (tool.connected && tool.changed);
  return (
    <li className="ds-card">
      <div className="card-head">
        <h2>{tool.name}</h2>
        <Mode tool={tool} busy={busy || (!view.inPlace && !tool.connected)} onChange={(on) => { if (on) { setDone(""); setAsking(true); } else void set(false); }} />
      </div>
      {!tool.installed && <p className="ds-muted">{t("tool.missing")}</p>}
      {repair && (
        <Notice tone="warn" title={t(tool.wrongPort ? "tool.wrongPort" : "tool.changed")} action={<Button small busy={busy} onClick={() => set(true)}>{t("home.reconnect")}</Button>} />
      )}
      {asking && !tool.connected && (
        <div className="ask">
          <Changes client={client} tool={tool} />
          <Consequences view={view} tools={[tool.id]} />
          <div className="actions">
            <Button kind="navy" busy={busy} onClick={() => set(true)}>{t("tool.connect", { tool: tool.name })}</Button>
            <Button onClick={() => setAsking(false)}>{t("common.cancel")}</Button>
          </div>
        </div>
      )}
      {done && !problem && <Notice tone="go" title={t(`tool.${done}`, { tool: tool.name })} />}
      <ProblemNotice problem={problem} />
    </li>
  );
}
