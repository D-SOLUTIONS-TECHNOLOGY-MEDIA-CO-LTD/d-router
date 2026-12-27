import type { Client, ModelList, Problem, ProviderView, View } from "./client";

export const scenarios = [
  "first-open", "running", "key-problem", "all-failed", "port-busy",
  "in-use", "waiting-keychain", "from-dmg", "refused", "paused",
] as const;
export type Scenario = (typeof scenarios)[number];

const presets = [
  { id: "anthropic", name: "Anthropic", keyURL: "https://console.anthropic.com/settings/keys" },
  { id: "deepseek", name: "DeepSeek", keyURL: "https://platform.deepseek.com/api_keys" },
  { id: "gemini", name: "Google Gemini", keyURL: "https://aistudio.google.com/app/apikey" },
  { id: "openai", name: "OpenAI", keyURL: "https://platform.openai.com/api-keys" },
  { id: "openrouter", name: "OpenRouter", keyURL: "https://openrouter.ai/settings/keys" },
];

const lists: Record<string, ModelList> = {
  anthropic: {
    models: ["claude-haiku-5-5", "claude-opus-5-6", "claude-sonnet-5-5", "claude-sonnet-5-6"],
    suggestedMain: "claude-sonnet-5-6", suggestedFast: "claude-haiku-5-5",
  },
  deepseek: { models: ["deepseek-flash", "deepseek-v4-pro"], suggestedMain: "deepseek-flash", suggestedFast: "deepseek-flash" },
  gemini: {
    models: ["gemini-3.5-flash-lite", "gemini-3.8-flash", "gemini-4-carbon", "gemini-4-neon"],
    suggestedMain: "gemini-4-neon", suggestedFast: "gemini-3.5-flash-lite",
  },
  openai: { models: ["gpt-6-luna", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol"], suggestedMain: "gpt-6.2-sol", suggestedFast: "gpt-6-luna" },
  openrouter: {
    models: [
      "anthropic/claude-haiku-5.5", "anthropic/claude-opus-5.6", "anthropic/claude-sonnet-5.6", "deepseek/deepseek-v4-pro",
      "deepseek/deepseek-v4.1-flash", "google/gemini-3.8-flash", "google/gemini-4-carbon", "google/gemini-4-neon",
      "moonshotai/kimi-k3", "openai/gpt-6-luna", "openai/gpt-6.1-terra", "openai/gpt-6.2-sol", "x-ai/grok-5", "z-ai/glm-5.2",
    ],
    suggestedMain: "anthropic/claude-sonnet-5.6", suggestedFast: "anthropic/claude-haiku-5.5",
  },
  custom: { models: ["llama-4-70b", "qwen-4-coder"], suggestedMain: "", suggestedFast: "" },
};

const provider = (id: string, more: Partial<ProviderView> = {}): ProviderView => ({
  id, preset: id, name: presets.find((p) => p.id === id)?.name ?? id, baseURL: "", state: "ok", lastError: null, ...more,
});

const tool = (id: string, name: string, file: string, installed: boolean, connected: boolean) => ({
  id, name, file, installed, connected, changed: false, wrongPort: false,
});

function start(scenario: Scenario, language: string): View {
  const minutesAgo = (n: number) => Date.now() - n * 60_000;
  const view: View = {
    phase: "running", problem: null, version: "0.1.0", language, port: 20777,
    welcome: false, inPlace: true, autostart: true,
    providers: [provider("anthropic"), provider("deepseek")],
    main: [
      { provider: "anthropic", model: "claude-sonnet-5-6", state: "ok" },
      { provider: "deepseek", model: "deepseek-flash", state: "ok" },
    ],
    fast: [{ provider: "anthropic", model: "claude-haiku-5-5", state: "ok" }],
    tools: [
      tool("claude-code", "Claude Code", "~/.claude/settings.json", true, true),
      tool("opencode", "OpenCode", "~/.config/opencode/opencode.json", false, false),
      tool("codex", "Codex", "~/.codex/config.toml", true, false),
    ],
    refusal: null,
    today: { requests: 128, tokens: 1_214_300, switched: 3 },
  };
  const closed = { port: 0, providers: [], main: [], fast: [], tools: [], today: { requests: 0, tokens: 0, switched: 0 } };
  const rejected = { at: minutesAgo(4), model: "claude-sonnet-5-6", reason: "API key rejected", status: 401 };
  switch (scenario) {
    case "first-open":
      return {
        ...view, welcome: true, autostart: false, providers: [], main: [], fast: [],
        tools: view.tools.map((t) => ({ ...t, connected: false })), today: { requests: 0, tokens: 0, switched: 0 },
      };
    case "key-problem":
      return { ...view, providers: [provider("anthropic", { state: "check_key", lastError: rejected }), provider("deepseek")] };
    case "all-failed":
      return {
        ...view,
        providers: [
          provider("anthropic", { state: "check_key", lastError: rejected }),
          provider("deepseek", { lastError: { at: minutesAgo(2), model: "deepseek-flash", reason: "no credit left", status: 402 } }),
        ],
        main: [view.main[0], { ...view.main[1], state: "cooldown" }],
      };
    case "port-busy":
      return { ...view, phase: "port_busy", problem: { code: "port_busy", detail: "port 20777: the port is used by another program" } };
    case "in-use":
      return { ...view, ...closed, phase: "in_use", problem: { code: "in_use", detail: "D-Router is already running with this data directory" } };
    case "waiting-keychain":
      return { ...view, ...closed, phase: "waiting_keychain" };
    case "from-dmg":
      return { ...view, inPlace: false, autostart: false, tools: view.tools.map((t) => ({ ...t, connected: false })) };
    case "refused":
      return { ...view, refusal: { at: minutesAgo(1), tool: "claude-code" } };
    case "paused":
      return { ...view, phase: "paused" };
    default:
      return view;
  }
}

export const fail = (code: string, detail = code) =>
  Object.assign(new Error(detail), { cause: { code, detail } satisfies Problem });

/**
 * fakeClient behaves like the app with made-up data. A key with "sai" or "wrong" in it
 * is rejected, one with "offline" cannot be checked.
 */
export function fakeClient(scenario: Scenario, { delay = 0, language = "vi" } = {}): Client {
  let view = start(scenario, language);
  const listeners = new Set<() => void>();
  const wait = (ms: number) => new Promise<void>((done) => setTimeout(done, ms * delay));
  const change = async (next: Partial<View>, ms = 0) => {
    await wait(ms);
    view = { ...view, ...next };
    listeners.forEach((fn) => fn());
  };
  const works = { phase: "running", problem: null } as const;
  return {
    view: async () => view,
    retry: async () => {
      if (view.port !== 0) return change(works, 0.4);
      await change({ phase: "opening", problem: null });
      await wait(1);
      await change({ ...start("running", view.language) });
    },
    presets: async () => presets,
    saveProvider: async (p) => {
      await wait(1.2);
      if (/sai|wrong/.test(p.key)) throw fail("bad_key", "API key was rejected");
      if (/offline/.test(p.key)) throw fail("offline", "cannot reach the provider");
      const id = p.id || p.preset;
      const next = provider(id, { preset: p.preset, baseURL: p.baseURL });
      await change({ providers: view.providers.some((o) => o.id === id) ? view.providers.map((o) => (o.id === id ? next : o)) : [...view.providers, next] });
    },
    removeProvider: (id) =>
      change({
        providers: view.providers.filter((p) => p.id !== id),
        main: view.main.filter((m) => m.provider !== id),
        fast: view.fast.filter((m) => m.provider !== id),
      }, 0.3),
    retryProvider: (id) =>
      change({
        providers: view.providers.map((p) => (p.id === id ? { ...p, state: "ok", lastError: null } : p)),
        main: view.main.map((m) => (m.provider === id ? { ...m, state: "ok" } : m)),
      }, 0.3),
    keyHint: async (id) => (id === "custom" ? "" : { anthropic: "9QwA", deepseek: "41c7" }[id] ?? "x7Kd"),
    models: async (id) => {
      await wait(0.6);
      return lists[view.providers.find((p) => p.id === id)?.preset ?? "custom"];
    },
    setRoutes: (main, fast) =>
      change({ main: main.map((m) => ({ ...m, state: "ok" })), fast: fast.map((m) => ({ ...m, state: "ok" })) }, 0.2),
    previewTool: async (id) => {
      await wait(0.3);
      const address = { path: "env.ANTHROPIC_BASE_URL", before: "", after: "http://127.0.0.1:20777" };
      return id === "claude-code"
        ? {
            changes: [
              address,
              { path: "env.ANTHROPIC_AUTH_TOKEN", before: "", after: "dr-****" },
              { path: "env.ANTHROPIC_DEFAULT_SONNET_MODEL", before: "", after: "main" },
              { path: "env.ANTHROPIC_DEFAULT_OPUS_MODEL", before: "", after: "main" },
              { path: "env.ANTHROPIC_DEFAULT_HAIKU_MODEL", before: "", after: "fast" },
              { path: "model", before: "opus", after: "" },
            ],
            notes: [],
          }
        : {
            changes: [
              { path: "model", before: "gpt-6.2-astra", after: "main" },
              { path: "model_provider", before: "", after: "d-router" },
              { path: "model_providers.d-router.base_url", before: "", after: "http://127.0.0.1:20777/v1" },
            ],
            notes: [],
          };
    },
    setTool: async (id, connected) => {
      if (connected && !view.inPlace) throw fail("not_in_place");
      await change({
        tools: view.tools.map((t) => (t.id === id ? { ...t, connected, changed: false } : t)),
        refusal: view.refusal?.tool === id ? null : view.refusal,
      }, 0.4);
    },
    tryIt: async () => {
      await wait(1.2);
      if (!view.main.length) throw fail("no_model");
      return { provider: view.main[0].provider, model: view.main[0].model, ms: 1240, switched: false };
    },
    setPaused: (paused) => change({ phase: paused ? "paused" : "running" }),
    setAutostart: (autostart) => change({ autostart }),
    setLanguage: (l) => change({ language: l }),
    finishWelcome: () => change({ welcome: false }),
    moveToApplications: () => change({ inPlace: true }, 0.8),
    openKeyPage: async (preset) => void window.open(presets.find((p) => p.id === preset)?.keyURL, "_blank", "noopener"),
    onChanged: (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    onTool: () => () => {},
  };
}
