import { useEffect, useId, useState } from "react";
import type { Client, Preset, ProviderView } from "./api/client";
import { useLanguage } from "./i18n";
import { Button, ProblemNotice, useAction } from "./ui";

export const custom = "custom";
const order = ["openrouter", "openai", "anthropic", "gemini", "deepseek"];

/** KeyForm checks and saves an API key. With an existing provider only its key changes. */
export function KeyForm({ client, existing, onSaved, onCancel }: {
  client: Client; existing?: ProviderView; onSaved: (id: string) => void; onCancel?: () => void;
}) {
  const { t } = useLanguage();
  const id = useId();
  const [presets, setPresets] = useState<Preset[]>([]);
  const [preset, setPreset] = useState(existing?.preset ?? "");
  const [address, setAddress] = useState(existing?.baseURL ?? "");
  const [key, setKey] = useState("");
  const [shown, setShown] = useState(false);
  const { busy, problem, run, clear } = useAction();
  useEffect(() => {
    let current = true;
    void client.presets().then((all) => current && setPresets(all));
    return () => {
      current = false;
    };
  }, [client]);

  const choices = [...presets].sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id));
  const ready = preset === custom ? address.trim() !== "" : preset !== "" && key.trim() !== "";
  const save = () => run(async () => {
    await client.saveProvider({ id: existing?.id ?? "", preset, baseURL: preset === custom ? address.trim() : "", key: key.trim() });
    setKey("");
    onSaved(existing?.id ?? preset);
  });
  const openPage = () => void run(() => client.openKeyPage(preset));
  return (
    <form className="keyform" onSubmit={(e) => { e.preventDefault(); if (ready) void save(); }}>
      {!existing && (
        <div className="choices" role="radiogroup" aria-label={t("welcome.provider")}>
          {[...choices, { id: custom, name: t("key.other") }].map((p) => (
            <label key={p.id} className="choice">
              <input type="radio" name={id} value={p.id} checked={preset === p.id} disabled={busy}
                onChange={() => { setPreset(p.id); setKey(""); clear(); }} />
              <span>{p.name}</span>
            </label>
          ))}
        </div>
      )}
      {preset === custom && (
        <div className="ds-field">
          <label htmlFor={`${id}-address`}>{t("key.address")}</label>
          <input id={`${id}-address`} className="ds-input" type="url" value={address} disabled={busy} spellCheck={false}
            aria-describedby={`${id}-hint`} onChange={(e) => { setAddress(e.target.value); clear(); }} />
          <small id={`${id}-hint`}>{t("key.address.hint")}</small>
        </div>
      )}
      {preset && (
        <div className="ds-field">
          <div className="label-row">
            <label htmlFor={`${id}-key`}>{t(preset === custom ? "key.label.optional" : "key.label")}</label>
            {preset !== custom && <button type="button" className="ds-link" onClick={openPage}>{t("key.where")}</button>}
          </div>
          <div className="secret">
            <input id={`${id}-key`} className="ds-input" type={shown ? "text" : "password"} value={key} disabled={busy}
              aria-invalid={problem?.code === "bad_key" || undefined} aria-describedby={problem ? `${id}-problem` : undefined}
              autoComplete="off" autoCorrect="off" autoCapitalize="off" spellCheck={false}
              onChange={(e) => { setKey(e.target.value); clear(); }} />
            <button type="button" className="ds-link" aria-pressed={shown} onClick={() => setShown(!shown)}>{t(shown ? "key.hide" : "key.show")}</button>
          </div>
        </div>
      )}
      <div id={`${id}-problem`}><ProblemNotice problem={problem} action={
        problem?.code === "bad_key"
          ? <Button small onClick={openPage}>{t("key.where")}</Button>
          : <Button small onClick={() => void save()}>{t("common.retry")}</Button>
      } /></div>
      {preset && (
        <div className="actions">
          <Button kind={existing ? "navy" : "primary"} type="submit" busy={busy} busyText={t("key.checking")} disabled={!ready}>{t("key.check")}</Button>
          {onCancel && <Button onClick={onCancel}>{t("common.cancel")}</Button>}
        </div>
      )}
    </form>
  );
}
