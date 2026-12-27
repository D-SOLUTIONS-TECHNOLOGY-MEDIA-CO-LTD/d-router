import { useEffect, useId, useState } from "react";
import { problemOf, type Client, type ModelList, type ModelRef, type ModelView, type Problem, type ProviderView, type View } from "./api/client";
import { useLanguage } from "./i18n";
import { Button, ProblemNotice, useAction } from "./ui";

export type Station = "answering" | "standby" | "cooldown" | "model_unavailable" | "check_key";

/** stations tells for each model of a list whether it answers, waits or is skipped. */
export function stations(list: ModelView[], providers: ProviderView[]): Station[] {
  let found = false;
  return list.map((m) => {
    if (providers.find((p) => p.id === m.provider)?.state === "check_key") return "check_key";
    if (m.state === "cooldown" || m.state === "model_unavailable") return m.state;
    if (found) return "standby";
    found = true;
    return "answering";
  });
}

export const providerName = (view: View, id: string) => view.providers.find((p) => p.id === id)?.name ?? id;

/** Route draws a list of models as a line with stations, in the order they are tried. */
export function Route({ list, view }: { list: ModelView[]; view: View }) {
  const { t } = useLanguage();
  const states = stations(list, view.providers);
  const stopped = view.phase !== "running";
  return (
    <ol className={stopped ? "route stopped" : "route"}>
      {list.map((m, i) => (
        <li key={`${m.provider}/${m.model}`} className={states[i]}>
          <span className="station" aria-hidden="true" />
          <span className="model-name">{m.model}</span>
          <span className="model-note">
            {providerName(view, m.provider)}
            {!(stopped && states[i] === "answering") && (
              <> <span className="state">{t(`model.${states[i]}`)}</span></>
            )}
          </span>
        </li>
      ))}
    </ol>
  );
}

/** useModels loads the list of a provider. */
export function useModels(client: Client, provider: string) {
  const [answer, setAnswer] = useState<{ provider: string; list?: ModelList; problem?: Problem } | null>(null);
  const [round, setRound] = useState(0);
  useEffect(() => {
    let current = true;
    client.models(provider).then(
      (list) => current && setAnswer({ provider, list }),
      (error) => current && setAnswer({ provider, problem: problemOf(error) }),
    );
    return () => {
      current = false;
    };
  }, [client, provider, round]);
  const now = answer?.provider === provider ? answer : null;
  return {
    list: now?.list ?? null, problem: now?.problem ?? null, loading: !now,
    again: () => {
      setAnswer(null);
      setRound((n) => n + 1);
    },
  };
}

/** ModelSelect has a search field if the list is long. */
export function ModelSelect({ label, models, value, onChange, empty }: {
  label: string; models: string[]; value: string; onChange: (model: string) => void; empty?: string;
}) {
  const { t } = useLanguage();
  const id = useId();
  const [search, setSearch] = useState("");
  const long = models.length > 12;
  const words = search.toLowerCase().split(/\s+/).filter(Boolean);
  const shown = models.filter((m) => m === value || words.every((w) => m.toLowerCase().includes(w)));
  return (
    <div className="ds-field">
      <label htmlFor={id}>{label}</label>
      {long && (
        <input
          type="search" className="ds-input" placeholder={t("model.search")} aria-label={`${t("model.search")}: ${label}`}
          value={search} onChange={(e) => setSearch(e.target.value)} spellCheck={false} autoCorrect="off"
        />
      )}
      <select id={id} className="ds-input" size={long ? 6 : undefined} value={value} onChange={(e) => onChange(e.target.value)}>
        {(empty !== undefined || !value) && <option value="">{empty ?? t("model.none")}</option>}
        {shown.map((m) => <option key={m}>{m}</option>)}
      </select>
    </div>
  );
}

/** ModelsEditor changes the order and the content of the lists. */
export function ModelsEditor({ client, view, onDone }: { client: Client; view: View; onDone: () => void }) {
  const { t } = useLanguage();
  const strip = (list: ModelView[]): ModelRef[] => list.map(({ provider, model }) => ({ provider, model }));
  const [main, setMain] = useState(() => strip(view.main));
  const [fast, setFast] = useState(() => strip(view.fast));
  const { busy, problem, run } = useAction();
  return (
    <section className="screen">
      <h1 className="ds-page-title">{t("model.editTitle")}</h1>
      <ListEditor client={client} view={view} label={t("model.main")} about={t("model.main.about")} none={t("model.none")} list={main} onChange={setMain} pick="suggestedMain" />
      <ListEditor client={client} view={view} label={t("model.fast")} about={t("model.fast.about")} none={t("model.fast.none")} list={fast} onChange={setFast} pick="suggestedFast" />
      <ProblemNotice problem={problem} />
      <div className="actions">
        <Button kind="primary" busy={busy} onClick={() => run(async () => { await client.setRoutes(main, fast); onDone(); })}>{t("common.save")}</Button>
        <Button onClick={onDone}>{t("common.cancel")}</Button>
      </div>
    </section>
  );
}

const same = (a: ModelRef, b: ModelRef) => a.provider === b.provider && a.model === b.model;

function ListEditor({ client, view, label, about, none, list, onChange, pick }: {
  client: Client; view: View; label: string; about: string; none: string; list: ModelRef[];
  onChange: (list: ModelRef[]) => void; pick: "suggestedMain" | "suggestedFast";
}) {
  const { t } = useLanguage();
  const [adding, setAdding] = useState(false);
  const move = (from: number, to: number) => {
    const next = [...list];
    next.splice(to, 0, ...next.splice(from, 1));
    onChange(next);
  };
  return (
    <fieldset className="ds-card">
      <legend>{label}</legend>
      <p className="ds-muted">{about}</p>
      {list.length === 0 && <p className="ds-muted">{none}</p>}
      <ol className="order">
        {list.map((m, i) => (
          <li key={`${m.provider}/${m.model}`}>
            <span className="number" aria-hidden="true">{i + 1}</span>
            <span className="order-text">
              <span className="model-name">{m.model}</span>
              <span className="model-note">{providerName(view, m.provider)}</span>
            </span>
            <button type="button" className="icon" disabled={i === 0} aria-label={t("model.up", { model: m.model })} onClick={() => move(i, i - 1)}><Arrow /></button>
            <button type="button" className="icon down" disabled={i === list.length - 1} aria-label={t("model.down", { model: m.model })} onClick={() => move(i, i + 1)}><Arrow /></button>
            <button type="button" className="icon" aria-label={t("model.remove", { model: m.model })} onClick={() => onChange(list.filter((o) => o !== m))}><Cross /></button>
          </li>
        ))}
      </ol>
      {adding
        ? <AddModel client={client} view={view} pick={pick} taken={list} onCancel={() => setAdding(false)} onAdd={(m) => { onChange([...list, m]); setAdding(false); }} />
        : view.providers.length > 0 && <Button onClick={() => setAdding(true)}>{t("model.add")}</Button>}
    </fieldset>
  );
}

function AddModel({ client, view, pick, taken, onAdd, onCancel }: {
  client: Client; view: View; pick: "suggestedMain" | "suggestedFast"; taken: ModelRef[];
  onAdd: (m: ModelRef) => void; onCancel: () => void;
}) {
  const { t } = useLanguage();
  const id = useId();
  const [provider, setProvider] = useState(() => (view.providers.find((p) => !taken.some((m) => m.provider === p.id)) ?? view.providers[0]).id);
  const { list, loading, problem, again } = useModels(client, provider);
  const [chosen, setChosen] = useState<string | null>(null);
  const free = (list?.models ?? []).filter((model) => !taken.some((m) => same(m, { provider, model })));
  const suggested = list && free.includes(list[pick]) ? list[pick] : "";
  const model = chosen ?? suggested;
  return (
    <div className="add">
      <div className="ds-field">
        <label htmlFor={id}>{t("nav.providers")}</label>
        <select id={id} className="ds-input" value={provider} onChange={(e) => { setProvider(e.target.value); setChosen(null); }}>
          {view.providers.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
        </select>
      </div>
      {loading && <Loading />}
      <ProblemNotice problem={problem} action={<Button small onClick={again}>{t("common.retry")}</Button>} />
      {list && <ModelSelect label="Model" models={free} value={model} onChange={setChosen} />}
      <div className="actions">
        <Button kind="navy" disabled={!model} onClick={() => onAdd({ provider, model })}>{t("model.add")}</Button>
        <Button onClick={onCancel}>{t("common.cancel")}</Button>
      </div>
    </div>
  );
}

export function Loading() {
  const { t } = useLanguage();
  return <p className="loading" role="status"><span className="spinner" aria-hidden="true" />{t("model.loading")}</p>;
}

const Arrow = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 7-7 7 7M12 19V5" /></svg>;
const Cross = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12" /></svg>;
