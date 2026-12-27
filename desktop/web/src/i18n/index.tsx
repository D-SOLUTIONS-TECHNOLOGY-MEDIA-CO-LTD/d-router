import { createContext, useContext, useMemo, type ReactNode } from "react";
import { en } from "./en";
import { vi } from "./vi";

export type Key = keyof typeof vi;
export type Translate = (key: Key, values?: Record<string, string | number>) => string;

const Context = createContext<{ t: Translate; language: string } | null>(null);

export function Language({ language, children }: { language: string; children: ReactNode }) {
  const value = useMemo(() => {
    const texts = language === "vi" ? vi : en;
    const t: Translate = (key, values) =>
      texts[key].replace(/\{(\w+)\}/g, (all, name: string) => String(values?.[name] ?? all));
    return { t, language };
  }, [language]);
  return <Context.Provider value={value}>{children}</Context.Provider>;
}

export function useLanguage() {
  const value = useContext(Context);
  if (!value) throw new Error("no Language around this");
  return value;
}

/** isKey tells whether there is a text, for keys that are built from data. */
export const isKey = (key: string): key is Key => key in vi;
