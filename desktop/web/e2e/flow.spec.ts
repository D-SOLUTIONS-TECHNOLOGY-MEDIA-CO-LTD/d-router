import { expect, test as base, type Page } from "@playwright/test";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

// These tests use the real app, built with the tag "server". Only the provider is made up.

const goodKey = "sk-flow-good-1234";

async function listen(server: Server, port = 0): Promise<number> {
  server.listen(port, "127.0.0.1");
  await once(server, "listening");
  return (server.address() as AddressInfo).port;
}

async function freePort(): Promise<number> {
  const server = createServer();
  const port = await listen(server);
  await new Promise((done) => server.close(done));
  return port;
}

class Desktop {
  readonly home = mkdtempSync(join(tmpdir(), "d-router-flow-"));
  readonly settings = join(this.home, ".claude", "settings.json");
  provider = "";
  port = 0;
  private servers: Server[] = [];
  private process?: ChildProcess;

  async prepare() {
    const company = createServer((req, res) => {
      const answer = (status: number, body: unknown) => {
        res.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(body));
      };
      req.resume().on("end", () => {
        if (req.headers.authorization !== `Bearer ${goodKey}`) return answer(401, { error: { message: "wrong key" } });
        if (req.url === "/models") return answer(200, { data: [{ id: "big" }, { id: "small" }] });
        answer(200, {
          id: "1", object: "chat.completion", model: "big", usage: { prompt_tokens: 5, completion_tokens: 2 },
          choices: [{ index: 0, message: { role: "assistant", content: "hello from the provider" }, finish_reason: "stop" }],
        });
      });
    });
    this.servers.push(company);
    this.provider = `http://127.0.0.1:${await listen(company)}`;
    this.port = await freePort();
    mkdirSync(join(this.home, "data"));
    execFileSync(process.env.DROUTER_CLI!, ["--data-dir", join(this.home, "data"), "--secrets", "dev", "port", String(this.port)], { env: { HOME: this.home } });
    mkdirSync(join(this.home, ".claude"));
    writeFileSync(this.settings, '{\n    "model": "opus",\n  "env": { "KEEP": "1" }\n}\n\n');
  }

  async open(page: Page) {
    const ui = await freePort();
    this.process = spawn(process.env.DROUTER_APP!, [], {
      env: {
        HOME: this.home, PATH: "/usr/bin:/bin", LANG: "vi_VN.UTF-8", DROUTER_TEST_DIR: join(this.home, "data"),
        WAILS_SERVER_HOST: "127.0.0.1", WAILS_SERVER_PORT: String(ui),
      },
      stdio: "inherit",
    });
    await expect.poll(() => fetch(`http://127.0.0.1:${ui}/`).then((r) => r.status, () => 0)).toBe(200);
    page.on("console", (m) => { if (m.type() === "error" && /Content Security Policy/.test(m.text())) throw new Error(m.text()); });
    await page.goto(`http://127.0.0.1:${ui}/`);
  }

  occupy() {
    const other = createServer((_, res) => res.end("another program"));
    this.servers.push(other);
    return listen(other, this.port).then(() => () => new Promise((done) => { other.closeAllConnections(); other.close(done); }));
  }

  /** ask sends a request as Claude Code does. */
  async ask(key: string) {
    const r = await fetch(`http://127.0.0.1:${this.port}/v1/messages`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${key}`, "anthropic-version": "2023-06-01" },
      body: JSON.stringify({ model: "main", max_tokens: 50, messages: [{ role: "user", content: "hi" }] }),
    });
    return { status: r.status, text: await r.text() };
  }

  async close() {
    if (this.process && this.process.exitCode === null) {
      this.process.kill("SIGTERM");
      await once(this.process, "exit");
    }
    for (const s of this.servers) s.close();
  }
}

const test = base.extend<{ desktop: Desktop }>({
  desktop: async ({}, use) => {
    const desktop = new Desktop();
    await desktop.prepare();
    await use(desktop);
    await desktop.close();
  },
});

const press = (page: Page, name: string | RegExp) => page.getByRole("button", { name, exact: typeof name === "string" }).click();

async function addProvider(page: Page, desktop: Desktop, key: string) {
  await page.getByRole("radio", { name: "Khác" }).check({ force: true });
  await page.getByLabel("Địa chỉ API").fill(desktop.provider);
  await page.getByLabel("API key (nếu có)").fill(key);
  await press(page, "Kiểm tra và lưu");
}

test("the first steps, a request and disconnecting", async ({ page, desktop }) => {
  const before = readFileSync(desktop.settings, "utf8");
  await desktop.open(page);

  await addProvider(page, desktop, "sk-flow-wrong");
  await expect(page.getByRole("alert")).toBeVisible();
  await page.getByLabel("API key (nếu có)").fill(goodKey);
  await press(page, "Kiểm tra và lưu");
  await page.getByLabel("Model chính").selectOption("big");
  await press(page, "Tiếp tục");

  await page.getByLabel("Claude Code").check();
  await expect(page.getByText("ANTHROPIC_BASE_URL")).toBeVisible();
  expect(readFileSync(desktop.settings, "utf8")).toBe(before);
  await press(page, "Kết nối 1 công cụ");
  await press(page, "Tiếp tục");
  await press(page, "Gửi thử");
  await expect(page.getByText(/^big trả lời sau/)).toBeVisible();
  await press(page, "Hoàn tất");
  await expect(page.getByRole("heading", { name: "Đang chạy" })).toBeVisible();

  const after = JSON.parse(readFileSync(desktop.settings, "utf8"));
  expect(after.env.KEEP).toBe("1");
  expect(after.env.ANTHROPIC_BASE_URL).toBe(`http://127.0.0.1:${desktop.port}`);
  const count = page.locator(".today p span").first();
  const requests = Number(await count.locator("b").textContent());
  const answer = await desktop.ask(after.env.ANTHROPIC_AUTH_TOKEN);
  expect(answer.status, answer.text).toBe(200);
  expect(answer.text).toContain("hello from the provider");
  await expect(count.locator("b")).toHaveText(String(requests + 1), { timeout: 2000 });

  expect((await desktop.ask("wrong")).status).toBe(401);
  await expect(page.getByText("Một chương trình gọi D-Router bằng key sai")).toBeVisible({ timeout: 2000 });

  await page.getByRole("radiogroup", { name: "Claude Code dùng" }).getByRole("radio", { name: "Gói của bạn" }).click();
  await expect.poll(() => readFileSync(desktop.settings, "utf8")).toBe(before);

  const log = join(desktop.home, "data", "drouter.log");
  if (existsSync(log)) expect(readFileSync(log, "utf8")).not.toMatch(/sk-flow|hello from/);
});

test("a port in use", async ({ page, desktop }) => {
  const release = await desktop.occupy();
  await desktop.open(page);
  await expect(page.getByText(`Một chương trình khác đang dùng cổng ${desktop.port}`)).toBeVisible();
  await release();
  await press(page, "Thử lại");
  await expect(page.getByRole("heading", { name: "Chọn nhà cung cấp" })).toBeVisible();
  expect((await desktop.ask("wrong")).status).toBe(401);
});
