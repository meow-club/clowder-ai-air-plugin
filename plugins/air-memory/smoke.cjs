const { chromium } = require("playwright-core"),
  { spawn, spawnSync } = require("child_process"),
  fs = require("fs"),
  path = require("path"),
  http = require("http"),
  assert = require("assert/strict");
process.chdir(__dirname);
const os = { win32: "windows", linux: "linux", darwin: "darwin" }[process.platform];
const arch = process.arch === "x64" ? "amd64" : process.arch;
const out = path.resolve("dist/proof"),
  bundle = path.resolve("dist", os + "-" + arch, "bundled-plugins/air-memory");
const dir = fs.mkdtempSync(path.resolve("dist/smoke-")),
  bin = path.join(bundle, os === "windows" ? "air-memory.exe" : "air-memory");
fs.mkdirSync(out, { recursive: true });
const port = 47863,
  base = "http://127.0.0.1:" + port,
  project = path.join(dir, "Air");
const env = {
  SystemRoot: process.env.SystemRoot,
  TEMP: dir,
  TMP: dir,
  CLOWDER_PLUGIN_ID: "air-memory",
  CLOWDER_PLUGIN_DATA_DIR: dir,
  CLOWDER_PROJECT_PATH: project,
  CLOWDER_AGENT_ID: "Mochi",
  PORT: "" + port,
};
const child = spawn(bin, ["serve"], { cwd: bundle, windowsHide: true, env });
const start = new Promise((ok, no) => {
  child.once("exit", (code) => no(new Error("early exit " + code)));
  child.stderr.once("data", (b) => (b.toString().includes("http://") ? ok() : no(Error(b.toString()))));
});
const host = http.createServer((req, res) => {
  res.setHeader("Content-Type", "text/html; charset=utf-8");
  if (req.url.startsWith("/surface/")) {
    res.setHeader(
      "Content-Security-Policy",
      "sandbox allow-scripts allow-forms; default-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:",
    );
    return res.end(
      fs.readFileSync(
        path.join(bundle, req.url.startsWith("/surface/settings.html") ? "settings.html" : "memory.html"),
      ),
    );
  }
  res.end(
    '<!doctype html><meta charset="utf-8"><style>body{margin:0}iframe{display:block;border:0;width:100vw;height:100vh}</style><iframe sandbox="allow-scripts allow-forms" referrerpolicy="no-referrer" src="/surface/' +
      (req.url.includes("settings") ? "settings" : "memory") +
      ".html?theme=" +
      (req.url.includes("dark") ? "dark" : "light") +
      '"></iframe>',
  );
});
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function send(route, body) {
  const req = await fetch(base + route, {
    method: "POST",
    headers: {
      "content-type": "application/json",
      "X-Clowder-Project-Path": project,
      "X-Clowder-Agent-ID": "Mochi",
    },
    body: JSON.stringify(body),
  });
  if (!req.ok) throw Error(route + " " + req.status);
  return req.status === 202 ? null : req.json();
}
function call(name, args = {}) {
  return { jsonrpc: "2.0", method: "tools/call", id: 1, params: { name: "memory_" + name, arguments: args } };
}
async function tool(name, args) {
  const x = await send("/mcp", call(name, args));
  if (!x.result || x.result.isError) throw Error(JSON.stringify(x));
  return JSON.parse(x.result.content[0].text);
}
let browser;
(async () => {
  await start;
  await new Promise((ok) => host.listen(0, "127.0.0.1", ok));
  const url = "http://127.0.0.1:" + host.address().port;

  const st = spawnSync(bin, ["stdio"], {
    input:
      [
        call("context"),
        call("save", { scope: "agent", text: "Always review this checklist." }),
        call("search"),
      ]
        .map((x) => JSON.stringify(x))
        .join("\n") + "\n",
    windowsHide: true,
    encoding: "utf8",
    env,
  });
  assert.equal(st.status, 0);
  let replies = st.stdout.trim().split("\n").map(JSON.parse);
  assert.equal(replies.length, 3);
  assert.match(replies[2].result.content[0].text, /checklist/);
  const saved = JSON.parse(replies[1].result.content[0].text);
  assert.equal((await tool("search", { query: "checklist" }))[0].id, saved.id);
  await tool("forget", { id: saved.id });
  const forgotten = spawnSync(bin, ["stdio"], {
    input: JSON.stringify(call("forget", { id: saved.id })) + "\n",
    env,
    windowsHide: true,
    encoding: "utf8",
  });
  assert.equal(JSON.parse(forgotten.stdout).result.isError, true);
  console.log("stdio -> HTTP, real parent peer, shared DB OK");
  browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      {
        win32: "C:/Program Files/Google/Chrome/Application/chrome.exe",
        linux: "/usr/bin/google-chrome",
        darwin: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
      }[process.platform],
    headless: true,
    args: ["--force-device-scale-factor=2", "--disable-background-networking", "--disable-component-update"],
  });
  const page = await browser.newPage({ viewport: { width: 820, height: 690 }, deviceScaleFactor: 2 });
  page.setDefaultTimeout(4000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));

  async function frame(path, w, h) {
    await page.setViewportSize({ width: w, height: h });
    await page.goto(url + "/" + path);
    await page.frameLocator("iframe").locator("#unlock").waitFor();
    return page.frames()[1];
  }
  let f = await frame("light", 820, 690);
  // Inspect the real Web Animations timeline; never replace the frame DOM.
  async function sequence(name, selector, action) {
    await f.evaluate((sel) => {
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
    await f.waitForFunction(() => window.capture.length > 0);
    for (const part of [0, 0.5, 1]) {
      await f.evaluate((p) => {
        for (const a of window.capture) a.currentTime = a.effect.getTiming().duration * p;
      }, part);
      await page.screenshot({ path: path.join(out, name + "-" + part + ".png") });
    }
    await f.evaluate(() => {
      for (const a of window.capture) a.finish();
      delete window.capture;
    });
  }
  const shot = async (name) => {
    await f.evaluate(async () => {
      await document.fonts.ready;
      await new Promise((ok) => requestAnimationFrame(() => requestAnimationFrame(ok)));
      await Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {})));
    });
    const v = await f.evaluate(() => [
      innerWidth,
      document.documentElement.scrollWidth,
      document.fonts.check('14px "Noto Sans SC Variable"', "记忆"),
    ]);
    console.log(name, v);
    assert.equal(v[0], page.viewportSize().width);
    assert.equal(v[0], v[1]);
    assert(v[2]);
    if (await f.locator("nav").isVisible()) {
      const current = f.locator("nav [aria-current=page]");
      assert.equal(await current.count(), 1);
      assert.notEqual(await current.evaluate((n) => getComputedStyle(n).backgroundColor), "rgba(0, 0, 0, 0)");
    }
    await page.screenshot({ path: path.join(out, name + ".png") });
    await page.screenshot({ path: path.join(out, name + "-sm.png"), scale: "css" });
  };
  const click = async (text) => f.getByRole("button", { name: text, exact: true }).first().click();
  async function unlock() {
    await f.locator("#keyFile").setInputFiles(path.join(dir, "admin.token"));
    await f.locator("nav").waitFor();
  }
  await f.locator("#key").fill("bad");
  await click("解锁");
  await f.locator(".error").filter({ hasText: "不正确" }).waitFor();
  await shot("error");
  await sequence("enter", ".content", unlock);
  await f.locator(".empty").waitFor();
  await shot("empty");
  const sample = [
    ["发布检查需要包含离线覆盖安装与回退测试。", "rule", ["交付", "Windows", "回归"]],
    ["接口文档统一使用中文，代码示例保留英文。", "preference", ["文档", "API"]],
    ["部署端口: 4701", "fact", ["部署", "Go"]],
    ["部署端口: 4791", "fact", ["部署", "Go"]],
    ["设计稿与组件复查记录放在工作区的验收目录。", "reference", ["设计", "交付"]],
  ];
  for (const [text, kind, tags] of sample) await tool("save", { text, kind, tags, scope: "project" });
  const ev = { topicId: "sample", agentId: "Mochi", projectPaths: [project] };
  await send("/hooks/turn.after", {
    ...ev,
    turnMessages: [{ role: "user", content: "我喜欢简短的发布说明。" }],
  });
  await send("/hooks/topic.sealed", { ...ev, reason: "archived" });
  for (let i = 0; i < 50; i++) {
    if ((await tool("search")).some((x) => x.topic === "sample")) break;
    await sleep(100);
  }
  const response = await send("/hooks/turn.before", { ...ev, userMessage: "发布说明" });
  assert.match(response.injectedMarkdown, /简短/);
  console.log("automatic after/sealed/before OK");
  await click("记忆");
  await f.locator(".record").first().waitFor();
  await shot("timeline");
  await sequence("open", "dialog", () => click("新增"));
  const dlg = f.locator("dialog");
  await dlg.locator("textarea").fill("已保存的会话可以从时间线打开。");
  await dlg.getByText("保存", { exact: true }).click();
  await f.getByText("已保存的会话可以从时间线打开。", { exact: true }).waitFor();
  await click("编辑");
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "hidden" });
  await click("编辑");
  await dlg.locator("textarea").fill("禁止保存 token=secret1234");
  await click("保存");
  await dlg.locator(".error").filter({ hasText: "敏感" }).waitFor();
  assert((await dlg.locator("textarea").inputValue()).includes("禁止保存"));
  await dlg.locator("textarea").fill("可以在时间线恢复会话。");
  await click("保存");
  await f.getByText("可以在时间线恢复会话。", { exact: true }).waitFor();
  await click("遗忘");
  await dlg.getByRole("button", { name: "遗忘" }).click();
  await dlg.waitFor({ state: "hidden" });
  await f.locator("#view").getByText("可以在时间线恢复会话。", { exact: true }).waitFor({ state: "hidden" });
  await sequence("switch", ".content", () => click("关联"));
  await f.locator("svg").waitFor();
  await shot("graph");
  await f.locator(".graph-node").first().focus();
  await page.keyboard.press("Enter");
  await f.locator(".record").first().waitFor();
  await click("做梦日志");
  await f.locator("summary").first().click();
  await shot("dreams");
  await click("回滚本次整理");
  await shot("confirm");
  await click("回滚");
  await f
    .getByText(/已回滚/)
    .first()
    .waitFor();
  await f.locator("#switch").click();
  const projectField = dlg.getByLabel("项目绝对路径");
  await projectField.fill("relative/path");
  await click("切换");
  await dlg.locator(".error").filter({ hasText: "检查" }).waitFor();
  await projectField.fill(project + path.sep + ".");
  await click("切换");
  await dlg.waitFor({ state: "hidden" });
  await click("权限");
  const revokeButtons = f.getByRole("button", { name: "撤权", exact: true });
  await revokeButtons.first().waitFor();
  assert.equal(await revokeButtons.count(), 2);
  await click("撤权");
  await f.getByText("已撤权", { exact: true }).waitFor();
  assert.equal((await tool("search")).length, 0);
  await click("恢复");
  await f.getByText("可访问").first().waitFor();
  f = await frame("settings-dark", 420, 810);
  await unlock();
  await f.locator(".settings-cmd").first().waitFor();
  await shot("settings");
  await click("配置接口");
  await shot("provider");
  await f.getByLabel("对话接口地址").fill("http://invalid.example");
  await click("保存到本机");
  await f.locator("dialog .error").filter({ hasText: "检查" }).waitFor();
  await page.keyboard.press("Escape");
  await f.getByLabel("每小时预算").fill("5312");
  await click("保存设置");
  await f.getByText("设置已保存").waitFor();
  await click("记忆");
  await click("设置");
  await f.getByLabel("每小时预算").waitFor();
  assert.equal(await f.getByLabel("每小时预算").inputValue(), "5312");
  await click("复制");
  await f.locator("output").filter({ hasText: /复制/ }).waitFor();
  await shot("copy");
  await tool("save", {
    scope: "project",
    text: "接口兼容测试路径 " + "VeryLongIdentifier".repeat(9),
    tags: ["交付", "自动化检查流程与回退事项"],
  });
  f = await frame("dark", 320, 740);
  await unlock();
  await f.locator(".record").first().waitFor();
  await shot("narrow-dark");
  await click("新增");
  await shot("dialog");
  await page.keyboard.press("Escape");
  await click("关联");
  await f.locator("svg").waitFor();
  await shot("graph-narrow");
  await click("权限");
  await f.locator(".record").first().waitFor();
  await shot("access");
  await click("设置");
  await f.locator(".settings-cmd").first().waitFor();
  await shot("settings-narrow");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await click("记忆");
  await f.locator(".record").first().waitFor();
  await click("新增");
  await page.keyboard.press("Tab");
  await shot("reduced-motion");
  assert.equal(await f.evaluate(() => document.getAnimations().length), 0);
  assert.deepEqual(errors, []);
  console.log("All browser checks passed");
})()
  .catch((e) => {
    console.error(e.message.slice(0, 600));
    process.exitCode = 1;
  })
  .finally(async () => {
    if (browser) await browser.close();
    child.kill();
    host.close();
  });
