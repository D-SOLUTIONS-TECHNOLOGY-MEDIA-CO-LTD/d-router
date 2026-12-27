import { useEffect, useState } from "react";
import type { Client, Preview, ToolView, View } from "./api/client";
import { useLanguage } from "./i18n";
import { Button, Notice, ProblemNotice, useAction } from "./ui";

/** Changes shows what connecting would write. */
export function Changes({ client, tool }: { client: Client; tool: ToolView }) {
  const { t } = useLanguage();
  const [preview, setPreview] = useState<Preview | null>(null);
  const { problem, run } = useAction();
  useEffect(() => {
    let current = true;
    void run(async () => {
      const p = await client.previewTool(tool.id);
      if (current) setPreview(p);
    });
    return () => {
      current = false;
    };
  }, [client, tool.id, run]);
  if (problem) return <ProblemNotice problem={problem} />;
  if (!preview) return <p className="loading" role="status"><span className="spinner" aria-hidden="true" />{t("tool.changes.loading", { tool: tool.name })}</p>;
  return (
    <div className="changes">
      <h3>{t("tool.changes", { file: tool.file })}</h3>
      {preview.changes.length === 0 && <p>{t("tool.changes.none")}</p>}
      <dl>
        {preview.changes.map((c) => (
          <div key={c.path}>
            <dt>{c.path}</dt>
            <dd>
              {c.after || <em>{t("tool.aside")}</em>}
              {c.before && <small> ({t("tool.now", { value: c.before })})</small>}
            </dd>
          </div>
        ))}
      </dl>
      {preview.notes.includes("profile") && <Notice tone="warn" title={t("tool.profile")} />}
    </div>
  );
}

/** OpenRouter puts the company in front of the model. */
const onlyAnthropic = (view: View) =>
  [...view.main, ...view.fast].every((m) => {
    const preset = view.providers.find((p) => p.id === m.provider)?.preset;
    return preset === "anthropic" || (preset === "openrouter" && m.model.startsWith("anthropic/"));
  });

/** Consequences is what the user has to know before connecting these tools. */
export function Consequences({ view, tools }: { view: View; tools: string[] }) {
  const { t } = useLanguage();
  return (
    <div className="consequences">
      <p>{t("tool.billing")}</p>
      {tools.includes("claude-code") && !onlyAnthropic(view) && <p>{t("tool.otherModels")}</p>}
    </div>
  );
}

/** Mode switches one tool between its own account and D-Router. */
export function Mode({ tool, busy, onChange }: { tool: ToolView; busy?: boolean; onChange: (connected: boolean) => void }) {
  const { t } = useLanguage();
  const option = (connected: boolean, text: string) => (
    <label>
      <input type="radio" name={`mode-${tool.id}`} checked={tool.connected === connected} disabled={busy} onChange={() => onChange(connected)} />
      <span>{text}</span>
    </label>
  );
  return (
    <div className="mode" role="radiogroup" aria-label={t("tool.mode", { tool: tool.name })}>
      {option(false, t("tool.own"))}
      {option(true, t("tool.router"))}
    </div>
  );
}

/** Stopped says why no tool can reach D-Router. */
export function Stopped({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const { busy, problem, run } = useAction();
  if (view.phase !== "port_busy" && view.phase !== "failed") return null;
  if (problem) return <ProblemNotice problem={problem} />;
  return (
    <Notice tone="stop" title={t(`phase.${view.phase}`, { port: view.port })} detail={view.problem?.detail}
      action={<Button small busy={busy} onClick={() => run(() => client.retry())}>{t("common.retry")}</Button>}>
      {t(`phase.${view.phase}.do`)}
    </Notice>
  );
}

export function MoveNotice({ client }: { client: Client }) {
  const { t } = useLanguage();
  const { busy, problem, run } = useAction();
  if (problem) return <ProblemNotice problem={problem} />;
  return (
    <Notice tone="warn" title={t("home.move")} action={<Button small busy={busy} onClick={() => run(() => client.moveToApplications())}>{t("home.move.button")}</Button>}>
      {t("home.move.do")}
    </Notice>
  );
}
