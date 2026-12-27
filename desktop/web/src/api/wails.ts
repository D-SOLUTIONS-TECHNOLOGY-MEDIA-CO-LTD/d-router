import { Events } from "@wailsio/runtime";
import { API } from "../bindings/drouter/desktop";
import type { Client, ModelList, Preview, View } from "./client";

export const wailsClient: Client = {
  view: async () => (await API.View()) as View,
  retry: () => API.Retry(),
  presets: async () => (await API.Presets()) ?? [],
  saveProvider: (p) => API.SaveProvider(p),
  removeProvider: (id) => API.RemoveProvider(id),
  retryProvider: (id) => API.RetryProvider(id),
  keyHint: (id) => API.KeyHint(id),
  models: async (id) => (await API.Models(id)) as ModelList,
  setRoutes: (main, fast) => API.SetRoutes(main, fast),
  previewTool: async (id) => (await API.PreviewTool(id)) as Preview,
  setTool: (id, connected) => API.SetTool(id, connected),
  tryIt: () => API.Try(),
  setPaused: (paused) => API.SetPaused(paused),
  setAutostart: (on) => API.SetAutostart(on),
  setLanguage: (language) => API.SetLanguage(language),
  finishWelcome: () => API.FinishWelcome(),
  moveToApplications: () => API.MoveToApplications(),
  openKeyPage: (preset) => API.OpenKeyPage(preset),
  onChanged: (fn) => Events.On("changed", fn),
  onTool: (fn) => Events.On("tool", (e) => fn(String(e.data))),
};
