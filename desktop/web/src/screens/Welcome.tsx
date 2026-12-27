import { useState } from "react";
import type { Client, ModelRef, TrialView, View } from "../api/client";
import { useLanguage, type Key } from "../i18n";
import { KeyForm } from "../keyform";
import { Loading, ModelSelect, providerName, useModels } from "../models";
import { Changes, Consequences, MoveNotice, Stopped } from "../toolparts";
import { Button, Notice, ProblemNotice, useAction, useFocusOnMount } from "../ui";

type Step = 1 | 2 | 3;
const titles: Record<Step, Key> = { 1: "welcome.provider", 2: "welcome.tools", 3: "welcome.try" };

/** Welcome has the first steps. It goes on where the saved settings are. */
export function Welcome({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const [step, setStep] = useState<Step>(view.main.length > 0 ? 2 : 1);
  return (
    <main className="screen welcome">
      <p className="step">
        <span>{t("welcome.step", { n: step })}</span>
        <span className="track" aria-hidden="true">{[1, 2, 3].map((n) => <i key={n} className={n <= step ? "on" : ""} />)}</span>
      </p>
      <Heading key={step} step={step} />
      <Stopped client={client} view={view} />
      {step === 1 && <Provider client={client} view={view} onNext={() => setStep(2)} />}
      {step === 2 && <Tools client={client} view={view} onNext={() => setStep(3)} />}
      {step === 3 && <Trial client={client} view={view} onBack={() => setStep(1)} />}
    </main>
  );
}

function Heading({ step }: { step: Step }) {
  const { t } = useLanguage();
  const ref = useFocusOnMount<HTMLHeadingElement>();
  return (
    <>
      <h1 className="ds-page-title" ref={ref} tabIndex={-1}>{t(titles[step])}</h1>
      <p className="ds-muted">{t(`${titles[step]}.do` as Key)}</p>
    </>
  );
}

function Provider({ client, view, onNext }: { client: Client; view: View; onNext: () => void }) {
  const { t } = useLanguage();
  const [saved, setSaved] = useState(view.providers.at(-1)?.id ?? "");
  const [again, setAgain] = useState(false);
  if (!saved || again) return <KeyForm client={client} onSaved={(id) => { setSaved(id); setAgain(false); }} onCancel={again ? () => setAgain(false) : undefined} />;
  return (
    <>
      <Notice tone="go" title={t("key.saved", { name: providerName(view, saved) })} action={<Button small onClick={() => setAgain(true)}>{t("model.change")}</Button>} />
      <FirstModels key={saved} client={client} provider={saved} onNext={onNext} />
    </>
  );
}

function FirstModels({ client, provider, onNext }: { client: Client; provider: string; onNext: () => void }) {
  const { t } = useLanguage();
  const { list, loading, problem, again } = useModels(client, provider);
  const [main, setMain] = useState<string | null>(null);
  const [fast, setFast] = useState<string | null>(null);
  const { busy, problem: notSaved, run } = useAction();
  if (loading) return <Loading />;
  if (!list) return <ProblemNotice problem={problem} action={<Button small onClick={again}>{t("common.retry")}</Button>} />;
  const chosen = { main: main ?? list.suggestedMain, fast: fast ?? list.suggestedFast };
  const refs = (model: string): ModelRef[] => (model ? [{ provider, model }] : []);
  return (
    <>
      <div className="pair">
        <ModelSelect label={t("model.main")} models={list.models} value={chosen.main} onChange={setMain} />
        <ModelSelect label={t("model.fast")} models={list.models} value={chosen.fast} onChange={setFast} empty={t("model.fast.none")} />
      </div>
      <ProblemNotice problem={notSaved} />
      <div className="actions">
        <Button kind="primary" busy={busy} disabled={!chosen.main}
          onClick={() => run(async () => { await client.setRoutes(refs(chosen.main), refs(chosen.fast)); onNext(); })}>
          {t("common.next")}
        </Button>
        {!chosen.main && <span className="hint">{t("model.choose")}</span>}
      </div>
    </>
  );
}

function Tools({ client, view, onNext }: { client: Client; view: View; onNext: () => void }) {
  const { t } = useLanguage();
  const [chosen, setChosen] = useState<string[]>([]);
  const { busy, problem, run } = useAction();
  const connected = view.tools.filter((tool) => tool.connected);
  const open = view.tools.filter((tool) => chosen.includes(tool.id) && !tool.connected);
  const connect = () => run(async () => {
    for (const tool of open) await client.setTool(tool.id, true);
    setChosen([]);
  });
  return (
    <>
      {!view.inPlace && <MoveNotice client={client} />}
      <ul className="toollist">
        {view.tools.map((tool) => (
          <li key={tool.id}>
            <label className="check">
              <input type="checkbox" checked={tool.connected || chosen.includes(tool.id)} disabled={busy || tool.connected || !view.inPlace}
                onChange={(e) => setChosen(e.target.checked ? [...chosen, tool.id] : chosen.filter((id) => id !== tool.id))} />
              <span>{tool.name}</span>
              {!tool.installed && <small>{t("tool.missing")}</small>}
            </label>
            {chosen.includes(tool.id) && !tool.connected && <Changes client={client} tool={tool} />}
          </li>
        ))}
      </ul>
      {connected.map((tool) => <Notice key={tool.id} tone="go" title={t("tool.connected", { tool: tool.name })} />)}
      {open.length > 0 && <Consequences view={view} tools={open.map((tool) => tool.id)} />}
      <ProblemNotice problem={problem} />
      <div className="actions">
        {open.length > 0 || connected.length === 0
          ? <>
              <Button kind="primary" busy={busy} disabled={open.length === 0} onClick={connect}>
                {open.length > 0 ? t("welcome.connect", { n: open.length }) : t("welcome.connect.none")}
              </Button>
              <Button kind="text" onClick={onNext}>{t(connected.length > 0 ? "common.next" : "common.skip")}</Button>
            </>
          : <Button kind="primary" onClick={onNext}>{t("common.next")}</Button>}
      </div>
    </>
  );
}

function Trial({ client, view, onBack }: { client: Client; view: View; onBack: () => void }) {
  const { t, language } = useLanguage();
  const [result, setResult] = useState<TrialView | null>(null);
  const trial = useAction();
  const finish = useAction();
  const seconds = result && (result.ms / 1000).toLocaleString(language, { maximumFractionDigits: 1 });
  return (
    <>
      {result && (
        <Notice tone="go" title={t("try.ok", { model: result.model, seconds: seconds! })}>
          {result.switched ? t("try.switched") : providerName(view, result.provider)}
        </Notice>
      )}
      <ProblemNotice problem={trial.problem} action={<Button small onClick={onBack}>{t("common.back")}</Button>} />
      <p>
        <Button kind={result ? "outline" : "primary"} busy={trial.busy} busyText={t("welcome.try.busy")} onClick={() => trial.run(async () => { setResult(null); setResult(await client.tryIt()); })}>
          {t("welcome.try.button")}
        </Button>
      </p>
      {view.inPlace && <Autostart client={client} view={view} />}
      <ProblemNotice problem={finish.problem} />
      <div className="actions">
        <Button kind={result ? "primary" : "text"} busy={finish.busy} onClick={() => finish.run(() => client.finishWelcome())}>
          {t(result ? "welcome.finish" : "common.skip")}
        </Button>
      </div>
    </>
  );
}

export function Autostart({ client, view }: { client: Client; view: View }) {
  const { t } = useLanguage();
  const { busy, problem, run } = useAction();
  return (
    <>
      <label className="check">
        <input type="checkbox" checked={view.autostart} disabled={busy || !view.inPlace} onChange={(e) => { const on = e.target.checked; void run(() => client.setAutostart(on)); }} />
        <span>{t("home.autostart")}</span>
      </label>
      <ProblemNotice problem={problem} />
    </>
  );
}
