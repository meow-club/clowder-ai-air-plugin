const { chromium } = require("playwright-core");
const { spawn, spawnSync } = require("child_process");
const fs = require("fs");
const path = require("path");
const net = require("net");
const assert = require("assert/strict");

process.chdir(__dirname);
const platform = { win32: "windows", linux: "linux", darwin: "darwin" }[process.platform];
const arch = process.arch === "x64" ? "amd64" : process.arch === "arm64" ? "arm64" : process.arch;
const out = path.resolve("dist/proof-standalone");
const release = path.resolve("dist", platform + "-" + arch);
const exe = platform === "windows" ? "air-memory.exe" : "air-memory";
const bin = path.join(release, exe);
fs.rmSync(out, { recursive: true, force: true });
fs.mkdirSync(out, { recursive: true });
const root = fs.mkdtempSync(path.resolve("dist", "smoke-standalone-"));
const project = path.join(root, "Air");
fs.mkdirSync(project, { recursive: true });
const adminFile = path.join(root, "admin.token");
const hostFile = path.join(root, "host.token");
const chrome =
  process.env.CHROME_BIN ||
  {
    win32: "C:/Program Files/Google/Chrome/Application/chrome.exe",
    linux: "/usr/bin/google-chrome",
    darwin: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  }[process.platform];

const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));
function freePort() {
  return new Promise((ok, no) => {
    const srv = net.createServer();
    srv.once("error", no);
    srv.listen(0, "127.0.0.1", () => {
      const { port } = srv.address();
      srv.close(() => ok(port));
    });
  });
}
function envFor(port) {
  const env = {
    TEMP: root,
    TMP: root,
    APPDATA: root,
    LOCALAPPDATA: root,
    USERPROFILE: root,
    HOME: root,
    AIR_MEMORY_DATA_DIR: root,
    AIR_MEMORY_AIR_DB: "off",
    CLOWDER_PROJECT_PATH: project,
    CLOWDER_AGENT_ID: "Mochi",
  };
  if (process.env.SystemRoot) env.SystemRoot = process.env.SystemRoot;
  if (port != null) env.PORT = String(port);
  return env;
}

let port, base, service, lastExit, browser, page;
const errors = [];
const adminKey = () => fs.readFileSync(adminFile, "utf8").trim();
const hostKey = () => fs.readFileSync(hostFile, "utf8").trim();

async function startService() {
  port = await freePort();
  base = "http://127.0.0.1:" + port;
  lastExit = null;
  let stderr = "";
  service = spawn(bin, ["serve"], {
    cwd: root,
    windowsHide: true,
    env: envFor(port),
    stdio: ["ignore", "ignore", "pipe"],
  });
  const child = service;
  child.once("exit", (code, signal) => (lastExit = { code, signal }));
  child.stderr.on("data", (b) => (stderr += b.toString()));
  for (let i = 0; i < 200; i++) {
    if (lastExit) throw new Error("service exited early " + JSON.stringify(lastExit) + " " + stderr.slice(-400));
    try {
      const resp = await fetch(base + "/ui/");
      if (resp.ok) {
        const html = await resp.text();
        assert.match(html, /长期记忆/);
        return child;
      }
      if (resp.status === 404 || resp.status === 403) throw new Error("standalone /ui/ returned " + resp.status);
    } catch (e) {
      if (e.message.startsWith("standalone /ui/")) throw e;
    }
    await sleep(50);
  }
  throw new Error("service did not start: " + stderr.slice(-400));
}
function stopService() {
  return new Promise((ok) => {
    if (!service) return ok();
    const child = service;
    service = null;
    const timer = setTimeout(() => {
      try {
        child.kill("SIGKILL");
      } catch {}
      ok();
    }, 2500);
    child.once("exit", () => {
      clearTimeout(timer);
      ok();
    });
    child.kill();
  });
}

function rpcCall(name, args = {}) {
  return {
    jsonrpc: "2.0",
    method: "tools/call",
    id: 1,
    params: { name: "memory_" + name, arguments: args },
  };
}
async function mcp(name, args = {}) {
  const resp = await fetch(base + "/mcp", {
    method: "POST",
    headers: {
      "content-type": "application/json",
      Authorization: "Bearer " + hostKey(),
      "X-Clowder-Agent-ID": "Mochi",
      "X-Clowder-Project-Path": project,
    },
    body: JSON.stringify(rpcCall(name, args)),
  });
  if (!resp.ok) throw new Error("/mcp " + resp.status + " " + (await resp.text()).slice(0, 200));
  const data = await resp.json();
  if (!data.result || data.result.isError) throw new Error(JSON.stringify(data));
  return JSON.parse(data.result.content[0].text);
}
function seedStdio() {
  const lines = [
    ["发布检查需要包含离线覆盖安装与回退测试。", "rule", ["交付", "Windows", "回归"]],
    ["接口文档统一使用中文，代码示例保留英文。", "preference", ["文档", "API"]],
    ["部署端口: 4701", "fact", ["部署", "Go"]],
    ["部署端口: 4791", "fact", ["部署", "Go"]],
    ["设计稿与组件复查记录放在工作区的验收目录。", "reference", ["设计", "交付"]],
    ["接口兼容测试路径 " + "VeryLongIdentifier".repeat(9), "reference", ["交付", "自动化检查流程与回退事项"]],
  ];
  const input =
    lines
      .map(([text, kind, tags]) => JSON.stringify(rpcCall("save", { text, kind, tags, scope: "project" })))
      .join("\n") + "\n";
  const res = spawnSync(bin, ["stdio"], {
    input,
    windowsHide: true,
    encoding: "utf8",
    env: envFor(),
    timeout: 30000,
  });
  assert.equal(res.status, 0, res.stderr || res.error?.message);
  const replies = res.stdout.trim().split("\n").filter(Boolean).map(JSON.parse);
  assert.equal(replies.length, lines.length);
  for (const reply of replies) {
    assert.ok(reply.result && !reply.result.isError, JSON.stringify(reply));
  }
}

async function open(theme, w, h) {
  await page.setViewportSize({ width: w, height: h });
  await page.goto(base + "/ui/?theme=" + theme);
  await page.locator("#unlock").waitFor();
}
async function unlock() {
  await page.locator("#keyFile").setInputFiles(adminFile);
  await page.locator("nav").waitFor();
}
async function click(text) {
  await page.getByRole("button", { name: text, exact: true }).first().click();
}
async function sequence(name, selector, action) {
  await page.evaluate((sel) => {
    window.capture = [];
    const watch = (e) => {
      if (!e.target.matches(sel)) return;
      const animations = e.target.getAnimations();
      for (const animation of animations) {
        animation.pause();
        window.capture.push(animation);
      }
      document.removeEventListener("animationstart", watch, true);
      document.removeEventListener("transitionstart", watch, true);
    };
    document.addEventListener("animationstart", watch, true);
    document.addEventListener("transitionstart", watch, true);
  }, selector);
  await action();
  await page.waitForFunction(() => window.capture.length > 0);
  for (const part of [0, 0.5, 1]) {
    await page.evaluate((p) => {
      for (const a of window.capture) a.currentTime = a.effect.getTiming().duration * p;
    }, part);
    await page.screenshot({ path: path.join(out, name + "-" + part + ".png") });
  }
  await page.evaluate(() => {
    for (const a of window.capture) a.finish();
    delete window.capture;
  });
}
async function shot(name, fullPage = true) {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise((ok) => requestAnimationFrame(() => requestAnimationFrame(ok)));
    await Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {})));
  });
  const v = await page.evaluate(() => [
    innerWidth,
    document.documentElement.scrollWidth,
    document.fonts.check('14px "Noto Sans SC Variable"', "记忆"),
  ]);
  console.log(name, v);
  assert.equal(v[0], page.viewportSize().width);
  assert.equal(v[0], v[1]);
  assert(v[2]);
  if (await page.locator("nav").isVisible()) {
    const current = page.locator("nav [aria-current=page]");
    assert.equal(await current.count(), 1);
    assert.notEqual(await current.evaluate((n) => getComputedStyle(n).backgroundColor), "rgba(0, 0, 0, 0)");
  }
  await page.screenshot({ path: path.join(out, name + ".png"), fullPage });
  await page.screenshot({ path: path.join(out, name + "-sm.png"), scale: "css", fullPage });
}
async function waitDreamRun() {
  for (let i = 0; i < 80; i++) {
    const resp = await fetch(base + "/api/runs", {
      method: "POST",
      headers: { "content-type": "application/json", Authorization: "Bearer " + adminKey() },
      body: JSON.stringify({ agent: "Mochi", project }),
    });
    if (!resp.ok) throw new Error("/api/runs " + resp.status);
    const runs = await resp.json();
    if (runs.length) return runs;
    await sleep(1000);
  }
  throw new Error("idle dream did not run within 80s");
}

(async () => {
  await startService();
  const denied = await fetch(base + "/mcp", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: "{}",
  });
  assert.ok([401, 403].includes(denied.status), "POST /mcp without host.token must be rejected, got " + denied.status);
  const wrong = await fetch(base + "/mcp", {
    method: "POST",
    headers: { "content-type": "application/json", Authorization: "Bearer wrong-token" },
    body: "{}",
  });
  assert.ok([401, 403].includes(wrong.status), "POST /mcp with wrong host.token must be rejected, got " + wrong.status);

  browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
    args: ["--force-device-scale-factor=2", "--disable-background-networking", "--disable-component-update"],
  });
  const context = await browser.newContext({
    viewport: { width: 820, height: 690 },
    deviceScaleFactor: 2,
    permissions: ["clipboard-read", "clipboard-write"],
  });
  page = await context.newPage();
  page.setDefaultTimeout(6000);
  page.on("pageerror", (e) => errors.push(e.message));

  await open("light", 820, 690);
  await page.locator("#key").fill("bad");
  await page.locator("#key").press("Enter");
  await page.locator("#unlock .error").filter({ hasText: "不正确" }).waitFor();
  await shot("error");
  await sequence("enter", ".content", async () => {
    await page.locator("#keyFile").setInputFiles(adminFile);
    await page.locator("nav").waitFor();
  });
  await page.locator(".empty").waitFor();
  await shot("empty");

  const dlg = page.locator("dialog");
  await sequence("open", "dialog", () => click("新增"));
  await dlg.locator("textarea").fill("已保存的会话可以从时间线打开。");
  await dlg.getByRole("button", { name: "保存", exact: true }).click();
  await page.locator("#view").getByText("已保存的会话可以从时间线打开。", { exact: true }).waitFor();
  await click("编辑");
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "hidden" });
  await click("编辑");
  await dlg.locator("textarea").fill("禁止保存 token=secret1234");
  await dlg.getByRole("button", { name: "保存", exact: true }).click();
  await dlg.locator(".error").filter({ hasText: "敏感" }).waitFor();
  assert((await dlg.locator("textarea").inputValue()).includes("禁止保存"));
  await dlg.locator("textarea").fill("可以在时间线恢复会话。");
  await dlg.getByRole("button", { name: "保存", exact: true }).click();
  await page.locator("#view").getByText("可以在时间线恢复会话。", { exact: true }).waitFor();
  // Every character is absent from the saved memory, so the local sparse
  // tokenizer has no shared unigram/bigram to match.
  await page.locator('input[type="search"]').fill("龘靐齉爩");
  await click("搜索");
  await page.getByText("没有匹配的记忆", { exact: true }).waitFor();
  await shot("filtered-empty");
  await click("清除筛选");
  await page.locator(".record").first().waitFor();
  await click("遗忘");
  await dlg.getByRole("button", { name: "遗忘", exact: true }).click();
  await dlg.waitFor({ state: "hidden" });
  await page.locator("#view").getByText("可以在时间线恢复会话。", { exact: true }).waitFor({ state: "hidden" });

  await click("做梦日志");
  await page.getByText(/暂无做梦记录/).waitFor();
  await shot("dreams-empty");
  await click("设置");
  await page.getByLabel("启用自动提取").uncheck();
  await page.getByLabel("空闲触发（分钟）").fill("1");
  await page.getByLabel("每小时预算").fill("5312");
  await click("保存设置");
  await page.getByText("设置已保存", { exact: true }).waitFor();
  await page.getByLabel("每小时预算").fill("-1");
  await click("保存设置");
  await page.locator("output").filter({ hasText: "每小时预算" }).waitFor();
  assert.equal(await page.getByLabel("每小时预算").inputValue(), "-1");
  await page.getByLabel("每小时预算").fill("5312");
  await click("保存设置");
  await page.getByText("设置已保存", { exact: true }).waitFor();

  await stopService();
  seedStdio();
  await startService();
  await open("light", 820, 690);
  await unlock();
  await page.locator(".record").first().waitFor();
  await shot("timeline");

  await sequence("switch", ".content", () => click("关联"));
  await page.locator("svg").waitFor();
  await shot("graph");
  await page.locator(".graph-node").first().focus();
  await page.keyboard.press("Enter");
  await page.locator(".record").first().waitFor();

  await click("权限");
  await page.locator(".record").first().waitFor();
  await shot("access");
  const revokeButtons = page.getByRole("button", { name: "撤权", exact: true });
  await revokeButtons.first().waitFor();
  assert.equal(await revokeButtons.count(), 2);
  await click("撤权");
  await page.getByText("已撤权", { exact: true }).waitFor();
  assert.equal((await mcp("search", { query: "发布检查" })).length, 0);
  await click("恢复");
  await page.getByText("已撤权", { exact: true }).waitFor({ state: "hidden" });
  assert.ok((await mcp("search", { query: "发布检查" })).length > 0);

  await click("设置");
  await page.getByLabel("每小时预算").waitFor();
  assert.equal(await page.getByLabel("每小时预算").inputValue(), "5312");
  assert.equal(await page.getByLabel("空闲触发（分钟）").inputValue(), "1");
  assert.equal(await page.getByLabel("启用自动提取").isChecked(), false);
  assert.equal(await page.locator(".settings-cmd").count(), 4);
  const airInput = page.getByLabel("Air 接入配置");
  assert.ok((await airInput.inputValue()).trim().length > 0, "Air CLI config must be present");
  await shot("settings");
  await click("配置接口");
  await dlg.getByLabel("对话接口地址").fill("http://invalid.example");
  await dlg.getByRole("button", { name: "保存到本机", exact: true }).click();
  await dlg.locator(".error").filter({ hasText: "检查" }).waitFor();
  await shot("provider", false);
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "hidden" });
  const airRow = page.locator(".settings-cli-row").filter({ has: page.getByLabel("Air 接入配置") });
  await airRow.getByRole("button", { name: "复制", exact: true }).click();
  await page.locator("output").filter({ hasText: "已复制" }).waitFor();
  await shot("copy");

  await open("dark", 420, 810);
  await unlock();
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), "dark");
  await page.locator(".record").first().waitFor();
  await click("设置");
  await page.locator(".settings-cmd").first().waitFor();
  await shot("settings-dark");

  await open("dark", 320, 740);
  await unlock();
  await page.locator(".record").first().waitFor();
  const switchInfo = await page.locator("#switch").evaluate((n) => ({
    title: n.title,
    text: n.textContent,
  }));
  assert.ok(
    switchInfo.title.toLowerCase().includes(project.toLowerCase()),
    "scope switch should keep the full project path in its title",
  );
  await shot("narrow-dark");
  await click("新增");
  await shot("dialog-narrow-dark", false);
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "hidden" });
  await click("关联");
  await page.locator("svg").waitFor();
  await shot("graph-narrow-dark");
  await click("权限");
  await page.locator(".record").first().waitFor();
  await shot("access-narrow-dark");
  await click("设置");
  await page.locator(".settings-cmd").first().waitFor();
  await shot("settings-narrow-dark");

  const runs = await waitDreamRun();
  assert.ok(runs[0].changes.length > 0, "seeded conflict should produce a reviewable change");
  await open("light", 820, 690);
  await unlock();
  await click("做梦日志");
  await page.locator("summary").first().waitFor();
  await page.locator("summary").first().click();
  await shot("dreams");
  await click("回滚本次整理");
  await shot("confirm", false);
  await click("回滚");
  await page.getByText(/已回滚/).first().waitFor();

  await page.emulateMedia({ reducedMotion: "reduce" });
  await click("记忆");
  await page.locator(".record").first().waitFor();
  await click("新增");
  await page.keyboard.press("Tab");
  await shot("reduced-motion", false);
  assert.equal(await page.evaluate(() => document.getAnimations().length), 0);
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "hidden" });

  assert.deepEqual(errors, []);
  console.log("All standalone browser checks passed");
})()
  .catch((e) => {
    console.error(e.stack || e.message);
    process.exitCode = 1;
  })
  .finally(async () => {
    if (browser) await browser.close();
    await stopService();
    console.log("temp:", root);
  });
