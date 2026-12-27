import { useEffect, useState } from "react";
import type { Client, ErrorView, ProviderView, View } from "../api/client";
import { useLanguage, type Translate } from "../i18n";
import { KeyForm } from "../keyform";
import { Loading, ModelSelect, useModels } from "../models";
import { Button, Details, Notice, ProblemNotice, useAction } from "../ui";

function reason(t: Translate, e: ErrorView) {
  if (e.status === 401 || e.status === 403) return t("reason.key");
  if (e.status === 402) return t("reason.money");
  if (e.status === 404) return t("reason.missing");
  if (e.status === 429) return t("reason.limit");
  if (e.status >= 500) return t("reason.down");
  return e.status === 0 ? t("reason.offline") : t("reason.other", { status: e.status });
}

export function Providers({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const [adding, setAdding] = useState(view.providers.length === 0);
  const [added, setAdded] = useState("");
  const name = view.providers.find((p) => p.id === added)?.name;
  return (
    <section className="screen">
      <h1 className="ds-page-title">{t("nav.providers")}</h1>
      {view.providers.length === 0 && <p className="ds-muted">{t("provider.none")}</p>}
      <ul className="cards">
        {view.providers.map((p) => <Provider key={p.id} client={client} view={view} provider={p} />)}
      </ul>
      {added && name && <Backup key={added} client={client} view={view} provider={added} name={name} onDone={() => setAdded("")} />}
      {adding
        ? <div className="ds-card"><h2>{t("home.addProvider")}</h2><KeyForm client={client} onSaved={(id) => { setAdding(false); setAdded(id); }} onCancel={view.providers.length > 0 ? () => setAdding(false) : undefined} /></div>
        : !added && <div className="actions"><Button kind="primary" onClick={() => setAdding(true)}>{t("home.addProvider")}</Button></div>}
    </section>
  );
}

/** Backup offers a model of a new provider: without one it is never used. */
function Backup({ client, view, provider, name, onDone }: { client: Client; view: View; provider: string; name: string; onDone: () => void }) {
  const { t } = useLanguage();
  const { list, loading, problem, again } = useModels(client, provider);
  const [chosen, setChosen] = useState<string | null>(null);
  const { busy, problem: notSaved, run } = useAction();
  const model = chosen ?? list?.suggestedMain ?? "";
  if (view.main.some((m) => m.provider === provider)) return <Notice tone="go" title={t("key.saved", { name })} />;
  return (
    <div className="ds-card">
      <Notice tone="go" title={t("key.saved", { name })} />
      {loading && <Loading />}
      <ProblemNotice problem={problem} action={<Button small onClick={again}>{t("common.retry")}</Button>} />
      {list && <ModelSelect label={t("model.main")} models={list.models} value={model} onChange={setChosen} />}
      {view.main.length > 0 && <p className="ds-muted">{t("model.addHint")}</p>}
      <ProblemNotice problem={notSaved} />
      <div className="actions">
        <Button kind="primary" busy={busy} disabled={!model} onClick={() => run(async () => {
          const refs = (all: View["main"]) => all.map((m) => ({ provider: m.provider, model: m.model }));
          await client.setRoutes([...refs(view.main), { provider, model }], refs(view.fast));
          onDone();
        })}>{t("model.addMain")}</Button>
        <Button kind="text" onClick={onDone}>{t("common.skip")}</Button>
      </div>
    </div>
  );
}

function Provider({ client, view, provider: p }: { client: Client; view: View; provider: ProviderView }) {
  const { t, language } = useLanguage();
  const [open, setOpen] = useState<"" | "key" | "remove">("");
  const [hint, setHint] = useState("");
  const [round, setRound] = useState(0);
  const { busy, problem, run } = useAction();
  useEffect(() => {
    let current = true;
    client.keyHint(p.id).then((h) => current && setHint(h), () => {}); // it is only a help
    return () => {
      current = false;
    };
  }, [client, p.id, round]);
  const bad = p.state === "check_key";
  const used = [...view.main, ...view.fast].filter((m) => m.provider === p.id).length;
  return (
    <li className="ds-card">
      <div className="card-head">
        <h2>{p.name}</h2>
        <span className={`ds-badge ds-badge-${bad ? "error" : "success"}`}>{t(bad ? "provider.state.check_key" : "provider.state.ok")}</span>
      </div>
      {p.baseURL && <p className="ds-muted">{p.baseURL}</p>}
      {hint && <p className="ds-muted">{t("provider.key", { hint })}</p>}
      {p.lastError && (
        <div className="last-error">
          <p>{t("provider.lastError", { time: new Date(p.lastError.at).toLocaleTimeString(language, { hour: "2-digit", minute: "2-digit" }), reason: reason(t, p.lastError) })}</p>
          <Details text={`${p.lastError.model}: ${p.lastError.reason} (${p.lastError.status})`} />
        </div>
      )}
      <ProblemNotice problem={problem} />
      {open === "key" && <KeyForm client={client} existing={p} onCancel={() => setOpen("")} onSaved={() => { setOpen(""); setRound((n) => n + 1); }} />}
      {open === "remove" && (
        <Notice tone="stop" title={t("provider.remove.sure", { name: p.name })} action={
          <span className="actions">
            <Button kind="danger" busy={busy} onClick={() => run(() => client.removeProvider(p.id))}>{t("provider.remove.yes", { name: p.name })}</Button>
            <Button onClick={() => setOpen("")}>{t("common.cancel")}</Button>
          </span>
        }>{t("provider.remove.do", { n: used, name: p.name })}</Notice>
      )}
      {open === "" && (
        <div className="actions">
          <Button onClick={() => setOpen("key")}>{t("provider.changeKey")}</Button>
          {(bad || p.lastError) && <Button busy={busy} onClick={() => run(() => client.retryProvider(p.id))}>{t("common.retry")}</Button>}
          <Button kind="text" onClick={() => setOpen("remove")}>{t("provider.remove")}</Button>
        </div>
      )}
    </li>
  );
}
