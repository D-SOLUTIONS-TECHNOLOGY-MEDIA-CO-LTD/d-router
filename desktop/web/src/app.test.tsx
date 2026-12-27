import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import type { Client, View } from "./api/client";
import { fail, fakeClient, scenarios, type Scenario } from "./api/fake";
import { App } from "./App";
import { en } from "./i18n/en";
import { vi as vietnamese } from "./i18n/vi";

afterEach(cleanup);

function open(scenario: Scenario, more: Partial<Client> = {}) {
  const client = { ...fakeClient(scenario), ...more };
  return { client, ...render(<App client={client} />) };
}

const button = (name: string | RegExp) => screen.findByRole("button", { name });
/** press waits until the button can be used, as a user does. */
async function press(name: string | RegExp) {
  const b = (await button(name)) as HTMLButtonElement;
  await waitFor(() => expect(b.disabled).toBe(false));
  fireEvent.click(b);
}
const disabled = async (name: string | RegExp) => ((await button(name)) as HTMLButtonElement).disabled;
const keyField = () => screen.getByLabelText<HTMLInputElement>("API key");

async function enterKey(provider: string, key: string) {
  fireEvent.click(await screen.findByRole("radio", { name: provider }));
  fireEvent.change(keyField(), { target: { value: key } });
  await press(vietnamese["key.check"]);
}

test("a key is sent once, without spaces, and then forgotten", async () => {
  const save = vi.fn(fakeClient("first-open").saveProvider);
  const { container } = open("first-open", { saveProvider: save });
  await enterKey("OpenAI", "  sk-test-1234 \n");
  fireEvent.submit(container.querySelector("form")!);
  await screen.findByText("Model chính");
  expect(save).toHaveBeenCalledTimes(1);
  expect(save).toHaveBeenCalledWith({ id: "", preset: "openai", baseURL: "", key: "sk-test-1234" });
  expect(container.innerHTML).not.toContain("sk-test");
  await press("Đổi");
  fireEvent.click(await screen.findByRole("radio", { name: "OpenAI" }));
  expect(keyField().value).toBe("");
});

test("the key field hides the key until asked", async () => {
  open("first-open");
  fireEvent.click(await screen.findByRole("radio", { name: "OpenAI" }));
  expect(keyField().type).toBe("password");
  await press("Hiện");
  expect(keyField().type).toBe("text");
});

test("a wrong key and no connection are two messages with one action each", async () => {
  open("first-open");
  await enterKey("OpenAI", "sai");
  const wrong = await screen.findByRole("alert");
  expect(wrong.textContent).toContain(vietnamese["problem.bad_key"]);
  expect(within(wrong).getAllByRole("button")).toHaveLength(1);
  await enterKey("OpenAI", "offline");
  await screen.findByText(vietnamese["problem.offline"]);
  const offline = screen.getByRole("alert");
  expect(offline.textContent).not.toContain(vietnamese["problem.bad_key"]);
  expect(within(offline).getAllByRole("button")).toHaveLength(1);
});

test("without a suggestion the user has to choose a model", async () => {
  const routes = vi.fn(async () => {});
  open("first-open", { setRoutes: routes });
  fireEvent.click(await screen.findByRole("radio", { name: "Khác" }));
  fireEvent.change(screen.getByLabelText("Địa chỉ API"), { target: { value: "http://localhost:11434/v1" } });
  await press(vietnamese["key.check"]);
  expect(await disabled("Tiếp tục")).toBe(true);
  fireEvent.change(screen.getByLabelText("Model chính"), { target: { value: "qwen-4-coder" } });
  await press("Tiếp tục");
  await screen.findByText("Kết nối công cụ");
  expect(routes).toHaveBeenCalledWith([{ provider: "custom", model: "qwen-4-coder" }], []);
});

test("the first steps from the key to the end", async () => {
  const set = vi.fn();
  const client = fakeClient("first-open");
  open("first-open", { ...client, setTool: (id, on) => { set(id, on); return client.setTool(id, on); } });
  await enterKey("DeepSeek", "sk-1234567890");
  await press("Tiếp tục");
  const boxes = await screen.findAllByRole<HTMLInputElement>("checkbox");
  expect(boxes.map((b) => b.checked)).toEqual([false, false, false]);
  expect(await disabled(vietnamese["welcome.connect.none"])).toBe(true);

  fireEvent.click(boxes[0]);
  for (const text of [
    "env.ANTHROPIC_BASE_URL", "env.ANTHROPIC_AUTH_TOKEN", "env.ANTHROPIC_DEFAULT_SONNET_MODEL",
    "env.ANTHROPIC_DEFAULT_OPUS_MODEL", "env.ANTHROPIC_DEFAULT_HAIKU_MODEL",
  ]) await screen.findByText(text);
  screen.getByText(vietnamese["tool.billing"]);
  screen.getByText(vietnamese["tool.otherModels"]); // DeepSeek with Claude Code
  expect(set).not.toHaveBeenCalled();
  await press("Kết nối 1 công cụ");
  await screen.findByText(/Claude Code đã kết nối\. Hãy đóng và mở lại/);
  expect(set.mock.calls).toEqual([["claude-code", true]]);

  await press("Tiếp tục");
  screen.getByText(/có thể tốn một ít token/);
  await press("Gửi thử");
  await screen.findByText("deepseek-flash trả lời sau 1,2 giây");
  await press("Hoàn tất");
  await screen.findByRole("heading", { name: "Đang chạy" });
});

test("steps 2 and 3 can be skipped", async () => {
  open("first-open");
  await enterKey("Anthropic", "sk-1234567890");
  await press("Tiếp tục");
  await press(vietnamese["common.skip"]);
  await screen.findByRole("heading", { name: "Thử" });
  await press(vietnamese["common.skip"]);
  await screen.findByRole("heading", { name: "Đang chạy" });
});

test("the note about other models is only for Claude Code with other companies", async () => {
  const main: View["main"] = [{ provider: "anthropic", model: "claude-sonnet-5-6", state: "ok" }];
  const view = await fakeClient("running").view();
  open("running", { view: async () => ({ ...view, main, fast: [], tools: view.tools.map((t) => ({ ...t, connected: false })) }) });
  fireEvent.click((await screen.findAllByRole("radio", { name: "D-Router" }))[0]);
  await screen.findByText(vietnamese["tool.billing"]);
  expect(screen.queryByText(vietnamese["tool.otherModels"])).toBeNull();
});

test("Anthropic models through OpenRouter count as Anthropic", async () => {
  const view = await fakeClient("running").view();
  open("running", { view: async () => ({
    ...view, fast: [], main: [{ provider: "openrouter", model: "anthropic/claude-sonnet-5.6", state: "ok" }],
    providers: [{ ...view.providers[0], id: "openrouter", preset: "openrouter", name: "OpenRouter" }],
    tools: view.tools.map((t) => ({ ...t, connected: false })),
  }) });
  fireEvent.click((await screen.findAllByRole("radio", { name: "D-Router" }))[0]);
  await screen.findByText(vietnamese["tool.billing"]);
  expect(screen.queryByText(vietnamese["tool.otherModels"])).toBeNull();
});

test("a refused tool is named and can be connected again", async () => {
  const set = vi.fn();
  const client = fakeClient("refused");
  open("refused", { ...client, setTool: (id, on) => { set(id, on); return client.setTool(id, on); } });
  await screen.findByText("Claude Code đang dùng key cũ của D-Router");
  await press("Kết nối lại");
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(set).toHaveBeenCalledWith("claude-code", true);
});

test("a window that opens again during a check does not spin", async () => {
  const more = { saveProvider: () => new Promise<void>(() => {}) };
  const { unmount, container } = open("first-open", more);
  await enterKey("OpenAI", "sk-1234567890");
  await waitFor(() => expect(container.querySelector(".spinner")).toBeTruthy());
  unmount();
  const again = open("first-open", more);
  await screen.findByRole("radio", { name: "OpenAI" });
  expect(again.container.querySelector(".spinner")).toBeNull();
});

test("an older answer does not replace a newer one", async () => {
  const running = await fakeClient("running").view();
  const answers: ((v: View) => void)[] = [];
  let changed = () => {};
  open("running", {
    view: () => new Promise((done) => answers.push(done)),
    onChanged: (fn) => { changed = fn; return () => {}; },
  });
  changed();
  answers[1]({ ...running, phase: "paused" });
  await screen.findByRole("heading", { name: "Đang tạm dừng" });
  answers[0](running);
  await new Promise((done) => setTimeout(done, 20));
  screen.getByRole("heading", { name: "Đang tạm dừng" });
});

test("the route shows which model answers", async () => {
  open("key-problem");
  const [main] = await screen.findAllByRole("list").then((all) => all.filter((l) => l.className.startsWith("route")));
  expect(within(main).getAllByRole("listitem").map((i) => i.className)).toEqual(["check_key", "answering"]);
});

test("disconnecting with a flaw counts as done and says so", async () => {
  const client = fakeClient("running");
  open("running", { ...client, setTool: async (id, on) => { await client.setTool(id, on); throw fail("originals_lost"); } });
  await press("Công cụ");
  fireEvent.click(screen.getAllByRole("radio", { name: "Gói của bạn" })[0]);
  await screen.findByText(vietnamese["problem.originals_lost"]);
  await waitFor(() => expect(screen.getAllByRole<HTMLInputElement>("radio", { name: "Gói của bạn" })[0].checked).toBe(true));
});

test("the menu bar opens the question of a tool", async () => {
  let ask = (_: string) => {};
  open("running", { onTool: (fn) => { ask = fn; return () => {}; } });
  await screen.findByRole("heading", { name: "Đang chạy" });
  act(() => ask("codex"));
  await screen.findByRole("button", { name: "Kết nối Codex" });
  await press("Hủy");
  act(() => ask("codex"));
  await screen.findByRole("button", { name: "Kết nối Codex" });
});

test("models can be put in another order", async () => {
  const routes = vi.fn(async () => {});
  open("running", { setRoutes: routes });
  await press("Sửa Model chính");
  await press("Đưa deepseek-flash lên");
  await press("Lưu");
  expect(routes).toHaveBeenCalledWith(
    [{ provider: "deepseek", model: "deepseek-flash" }, { provider: "anthropic", model: "claude-sonnet-5-6" }],
    [{ provider: "anthropic", model: "claude-haiku-5-5" }],
  );
});

test("a new provider is offered as a backup", async () => {
  const client = fakeClient("running");
  const routes = vi.fn(client.setRoutes);
  open("running", { ...client, setRoutes: routes });
  await press("Nhà cung cấp");
  await press("Thêm nhà cung cấp");
  await enterKey("OpenAI", "sk-1234567890");
  await press("Thêm vào model chính");
  await waitFor(() => expect(routes).toHaveBeenCalled());
  expect(routes.mock.calls[0][0].at(-1)).toEqual({ provider: "openai", model: "gpt-6.2-sol" });
});

test("every scenario shows something", async () => {
  for (const s of scenarios) {
    open(s);
    expect((await screen.findByRole("heading", { level: 1 })).textContent).toBeTruthy();
    cleanup();
  }
});

test("both languages have the same texts, without words of the trade", () => {
  expect(Object.keys(en).sort()).toEqual(Object.keys(vietnamese).sort());
  const fields = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort();
  for (const key of Object.keys(vietnamese) as (keyof typeof vietnamese)[])
    for (const text of [vietnamese[key], en[key]]) {
      expect(text.trim(), key).toBeTruthy();
      expect(text, key).not.toMatch(/combo|translator|executor|endpoint|proxy|upstream/i);
      expect(fields(text), key).toEqual(fields(vietnamese[key]));
    }
});
