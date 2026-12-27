import { useCallback, useEffect, useRef, useState, type ButtonHTMLAttributes, type ReactNode } from "react";
import { problemOf, type Problem } from "./api/client";
import { isKey, useLanguage } from "./i18n";

/** useAction runs one call at a time and keeps the problem of the last one. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const running = useRef(false);
  const run = useCallback(async (action: () => Promise<void>) => {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    setProblem(null);
    try {
      await action();
    } catch (error) {
      setProblem(problemOf(error));
    } finally {
      running.current = false;
      setBusy(false);
    }
  }, []);
  return { busy, problem, run, clear: useCallback(() => setProblem(null), []) };
}

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  /** primary is the yellow one: at most one on a screen. */
  kind?: "primary" | "navy" | "outline" | "text" | "danger";
  small?: boolean;
  busy?: boolean;
  /** busyText replaces the text while busy; the button keeps its width. */
  busyText?: string;
};

export function Button({ kind = "outline", small, busy, busyText, disabled, children, ...rest }: ButtonProps) {
  return (
    <button type="button" className={`ds-btn ds-btn-${kind}${small ? " ds-btn-sm" : ""}`} disabled={disabled || busy} aria-busy={busy || undefined} {...rest}>
      {busyText
        ? <span className="swap">
            <span aria-hidden={busy || undefined}>{children}</span>
            <span aria-hidden={!busy || undefined}><span className={busy ? "spinner" : undefined} />{busyText}</span>
          </span>
        : children}
    </button>
  );
}

/** Mark is the logo for narrow places. */
export const Mark = () => <span className="ds-logo-mark" role="img" aria-label="D-Solutions">D</span>;

export function Details({ text }: { text: string }) {
  const { t } = useLanguage();
  if (!text) return null;
  return (
    <details className="details">
      <summary>{t("common.details")}</summary>
      <code>{text}</code>
    </details>
  );
}

/** Notice says what happened, what to do, and offers the button for it. */
export function Notice({ tone, title, children, detail, action }: {
  tone: "stop" | "warn" | "go"; title: string; children?: ReactNode; detail?: string; action?: ReactNode;
}) {
  return (
    <div className={`notice ${tone}`} role={tone === "go" ? "status" : "alert"}>
      <div className="notice-text">
        <strong>{title}</strong>
        {children && <p>{children}</p>}
        {detail && <Details text={detail} />}
      </div>
      {action}
    </div>
  );
}

/** These mean that disconnecting was done. */
const doneCodes = ["originals_lost", "credentials_withheld"];

export function ProblemNotice({ problem, action }: { problem: Problem | null; action?: ReactNode }) {
  const { t } = useLanguage();
  if (!problem) return null;
  const known = isKey(`problem.${problem.code}`) ? problem.code : "unknown";
  return (
    <Notice
      tone={doneCodes.includes(known) ? "warn" : "stop"}
      title={t(`problem.${known}` as Parameters<typeof t>[0])}
      detail={problem.detail}
      action={action}
    >
      {t(`problem.${known}.do` as Parameters<typeof t>[0])}
    </Notice>
  );
}

/** useFocusOnMount moves the focus to a heading, so that a screen reader starts there. */
export function useFocusOnMount<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  useEffect(() => ref.current?.focus({ preventScroll: true }), []);
  return ref;
}
