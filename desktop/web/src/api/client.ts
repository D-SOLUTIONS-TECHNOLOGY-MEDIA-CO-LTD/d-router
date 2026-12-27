import type * as models from "../bindings/drouter/desktop/models";
import type { ModelRef } from "../bindings/drouter/internal/config/models";

export type { ModelRef };
export type {
  ChangeView, ErrorView, ModelView, Preset, Problem, ProviderInput, ProviderView, ToolView, TrialView,
} from "../bindings/drouter/desktop/models";

// Go lists can be null in the generated types.
type Filled<T> = { [K in keyof T]: T[K] extends (infer U)[] | null ? U[] : T[K] };
export type View = Omit<Filled<models.View>, "phase"> & { phase: `${models.Phase}` };
export type ModelList = Filled<models.ModelList>;
export type Preview = Filled<models.Preview>;

/** Client is what the screens can do. Its errors are read with problemOf. */
export interface Client {
  view(): Promise<View>;
  retry(): Promise<void>;
  presets(): Promise<models.Preset[]>;
  saveProvider(p: models.ProviderInput): Promise<void>;
  removeProvider(id: string): Promise<void>;
  retryProvider(id: string): Promise<void>;
  keyHint(id: string): Promise<string>;
  models(provider: string): Promise<ModelList>;
  setRoutes(main: ModelRef[], fast: ModelRef[]): Promise<void>;
  previewTool(id: string): Promise<Preview>;
  setTool(id: string, connected: boolean): Promise<void>;
  tryIt(): Promise<models.TrialView>;
  setPaused(paused: boolean): Promise<void>;
  setAutostart(on: boolean): Promise<void>;
  setLanguage(language: string): Promise<void>;
  finishWelcome(): Promise<void>;
  moveToApplications(): Promise<void>;
  openKeyPage(preset: string): Promise<void>;
  /** onChanged calls fn when view() may give something new, until the result is called. */
  onChanged(fn: () => void): () => void;
  /** onTool calls fn when the menu bar asks to connect a tool, until the result is called. */
  onTool(fn: (id: string) => void): () => void;
}

/** problemOf reads the error of a call: Go puts its Problem into the cause. */
export function problemOf(error: unknown): models.Problem {
  const cause = (error as { cause?: Partial<models.Problem> } | null)?.cause;
  if (typeof cause?.code === "string") return { code: cause.code, detail: cause.detail ?? "" };
  return { code: "unknown", detail: error instanceof Error ? error.message : String(error) };
}
