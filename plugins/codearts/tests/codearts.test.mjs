import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  acpBlocksToOpenCodeParts,
  createTurnEventTranslator,
  mapToolKind,
  splitModelId,
} from "../acp-bridge.mjs";
import { ClowderCodeArtsProviders } from "../codearts-provider-hook.mjs";
import { handle } from "../hook.mjs";
import { parseCodeartsModelsOutput } from "../lib/config.mjs";
import { fetchCodeArtsQuota, isSignedHostUrl, mapUsageToQuota, signFor } from "../lib/signer.mjs";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const PLUGIN_DIR = path.resolve(__dirname, "..");

test("manifest schema and required assets are valid", () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(PLUGIN_DIR, "clowder-plugin.json"), "utf8"));
  assert.equal(manifest.schemaVersion, 1);
  assert.equal(manifest.id, "codearts");
  assert.equal(manifest.kind, "cli-harness");
  assert.equal(manifest.runtime.protocol, "acp");
  assert.equal(manifest.library.mcpFormat, "opencode");
  assert.equal(manifest.accounts.acceptsApiProviders, true);
  assert.equal(manifest.usage.mode, "direct");
  assert.ok(fs.existsSync(path.join(PLUGIN_DIR, manifest.icon)));
  assert.ok(fs.existsSync(path.join(PLUGIN_DIR, manifest.catCafe.avatar)));
});

test("codearts-provider-hook exports only functions and restores enabled_providers", async () => {
  const mod = await import("../codearts-provider-hook.mjs");
  for (const [k, v] of Object.entries(mod)) {
    assert.equal(typeof v, "function", `CodeArts plugin export "${k}" must be a function`);
  }
  const plugin = await ClowderCodeArtsProviders();
  const cfg = {
    provider: { "clowder-deepseek": { name: "DeepSeek" }, magpie: { name: "magpie" } },
    enabled_providers: ["huaweicloud-maas"],
  };
  await plugin.config(cfg);
  assert.deepEqual(cfg.enabled_providers, ["huaweicloud-maas", "clowder-deepseek", "magpie"]);
});

test("signer enforces strict SIGNED_HOSTS allowlist and produces SDK-HMAC-SHA256 header", () => {
  assert.equal(isSignedHostUrl("https://snap-access.cn-north-4.myhuaweicloud.com/snap-manager/v1/statistics/plugin"), true);
  assert.equal(isSignedHostUrl("https://opengw.developer.huaweicloud.com/api/v1/user/tokens/balance"), true);
  assert.equal(isSignedHostUrl("https://evil.example.com/steal"), false);
  assert.equal(isSignedHostUrl("http://snap-access.cn-north-4.myhuaweicloud.com/insecure"), false);

  const cred = { access_key_id: "AKTEST", secret_access_key: "SKTEST", security_token: "TOKTEST" };
  const headers = signFor(cred, "GET", "https://snap-access.cn-north-4.myhuaweicloud.com/snap-manager/v1/statistics/plugin");
  const auth = headers.get("authorization") || "";
  assert.match(auth, /^SDK-HMAC-SHA256 Access=AKTEST,SignedHeaders=.*Signature=[0-9a-f]{64}$/);
  assert.equal(headers.get("x-security-token"), "TOKTEST");
  assert.throws(() => signFor(cred, "GET", "https://example.com/leak"), /refusing to sign/);
});

test("mapUsageToQuota maps credit buckets and daily free pool into Clowder windows", () => {
  const stats = {
    code: 0,
    data: {
      package: { package_name_cn: "专业版" },
      end_date: "2026-12-31 23:59:59",
      metrics: [
        { name: "usageBasicPackageCredit", package_credit_amount: 10000, package_credit_remain: 6000 },
        { name: "usageTotalPackageCredit", package_credit_amount: 15000, package_credit_remain: 9000, package_credit_expiring_amount: 500 },
        { name: "usageBonusPackageCredit", package_credit_amount: 5000, package_credit_remain: 3000 },
      ],
    },
  };
  const benefit = { result: { daily_token_limit: 200000, daily_tokens_used: 50000 } };
  const q = mapUsageToQuota(stats, benefit, { now: Date.parse("2026-12-21T02:00:00Z") });
  assert.equal(q.plan, "专业版");
  assert.equal(q.balance, "剩余 9000 积分");
  assert.equal(q.windows.length, 4);
  assert.equal(q.windows[0].name, "总积分");
  assert.equal(q.windows[0].usedPercent, 40);
  assert.match(q.windows[0].display, /500 即将过期/);
  assert.equal(q.windows[3].name, "每日免费额度");
  assert.equal(q.windows[3].usedPercent, 25);
});

test("fetchCodeArtsQuota calls snap-access & opengw via mocked fetcher and handles 401", async () => {
  const cred = {
    access_key_id: "AK1",
    secret_access_key: "SK1",
    security_token: "ST1",
    expires_at: new Date(Date.now() + 3600_000).toISOString(),
  };
  const okRes = await fetchCodeArtsQuota(cred, async (url) => {
    if (String(url).includes("statistics/plugin")) {
      return new Response(
        JSON.stringify({
          code: 0,
          data: {
            package: { package_name_cn: "企业版" },
            metrics: [{ name: "usageTotalPackageCredit", package_credit_amount: 1000, package_credit_remain: 250 }],
          },
        }),
        { status: 200 },
      );
    }
    return new Response(JSON.stringify({ data: { daily_token_limit: 100000, daily_tokens_used: 10000 } }), { status: 200 });
  });
  assert.equal(okRes.markLapsed, false);
  assert.equal(okRes.plan, "企业版");
  assert.equal(okRes.windows.length, 2);

  const lapsedRes = await fetchCodeArtsQuota(cred, async () => new Response("Unauthorized", { status: 401 }));
  assert.equal(lapsedRes.markLapsed, true);
  assert.match(lapsedRes.error, /HTTP 401/);
});

test("ACP bridge event translator handles text deltas, thinking, tool calls, usage, and completion", () => {
  const updates = [];
  const perms = [];
  let doneCount = 0;
  let errText = "";
  const tr = createTurnEventTranslator({
    sessionID: "ses_1",
    modelID: "magpie/glm-5.3",
    emitUpdate: (u) => updates.push(u),
    onPermission: (pid) => perms.push(pid),
    onDone: () => { doneCount += 1; },
    onError: (e) => { errText = e; },
  });

  // User echo should be filtered out
  tr.handleEvent({ type: "message.updated", properties: { info: { id: "u1", role: "user", sessionID: "ses_1" } } });
  tr.handleEvent({ type: "message.part.updated", properties: { part: { id: "p0", messageID: "u1", sessionID: "ses_1", type: "text", text: "hi" } } });
  // Assistant thinking + delta + deduped full text
  tr.handleEvent({ type: "message.part.updated", properties: { part: { id: "p_r", messageID: "a1", sessionID: "ses_1", type: "reasoning", text: "" } } });
  tr.handleEvent({ type: "message.part.delta", properties: { sessionID: "ses_1", messageID: "a1", partID: "p_r", field: "text", delta: "plan" } });
  tr.handleEvent({ type: "message.part.updated", properties: { part: { id: "p_r", messageID: "a1", sessionID: "ses_1", type: "reasoning", text: "plan" } } });
  // Tool call lifecycle
  tr.handleEvent({
    type: "message.part.updated",
    properties: {
      part: { id: "p_t", messageID: "a1", sessionID: "ses_1", type: "tool", tool: "read", callID: "call_1", state: { status: "running", input: { filePath: "a.txt" } } },
    },
  });
  tr.handleEvent({
    type: "message.part.updated",
    properties: {
      part: { id: "p_t", messageID: "a1", sessionID: "ses_1", type: "tool", tool: "read", callID: "call_1", state: { status: "completed", input: { filePath: "a.txt" }, output: "ok" } },
    },
  });
  // Permission request
  tr.handleEvent({ type: "permission.asked", properties: { id: "perm_1", sessionID: "ses_1" } });
  // Text delta + step-finish + idle
  tr.handleEvent({ type: "message.part.updated", properties: { part: { id: "p_txt", messageID: "a1", sessionID: "ses_1", type: "text", text: "" } } });
  tr.handleEvent({ type: "message.part.delta", properties: { sessionID: "ses_1", messageID: "a1", partID: "p_txt", field: "text", delta: "DONE" } });
  tr.handleEvent({
    type: "message.part.updated",
    properties: {
      part: { id: "p_fin", messageID: "a1", sessionID: "ses_1", type: "step-finish", tokens: { input: 100, output: 20, reasoning: 5, cache: { read: 50, write: 0 } }, cost: 0.01 },
    },
  });
  tr.handleEvent({ type: "session.status", properties: { sessionID: "ses_1", status: { type: "idle" } } });

  assert.equal(errText, "");
  assert.equal(doneCount, 1);
  assert.deepEqual(perms, ["perm_1"]);
  assert.deepEqual(updates.map((u) => u.sessionUpdate), [
    "agent_thought_chunk",
    "tool_call",
    "tool_call_update",
    "agent_message_chunk",
    "usage_update",
  ]);
  assert.equal(updates[0].content.text, "plan");
  assert.equal(updates[3].content.text, "DONE");
  assert.equal(updates[4].inputTokens, 100);
  assert.equal(updates[4].cacheReadTokens, 50);
  assert.equal(mapToolKind("bash"), "execute");
  assert.deepEqual(splitModelId("magpie/group/glm-5.3"), { providerID: "magpie", modelID: "group/glm-5.3" });
  assert.equal(acpBlocksToOpenCodeParts([{ type: "image", mimeType: "image/png", data: "AAAA" }])[0].type, "file");
});

test("hook sync_providers writes provider + whitelist hook and preserves user providers", async () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "clowder-ca-test-"));
  try {
    const cfgPath = path.join(tmpDir, "codearts_cli.json");
    fs.writeFileSync(cfgPath, JSON.stringify({ provider: { magpie: { name: "magpie" } }, model: "magpie/auto/glm-5.3" }));

    const res1 = await handle({
      action: "sync_providers",
      configDir: tmpDir,
      pluginDir: PLUGIN_DIR,
      payload: {
        targetId: "codearts",
        prevOwned: [],
        providers: [
          {
            id: "p1",
            preset: "deepseek",
            name: "DeepSeek",
            protocol: "openai-completions",
            baseUrl: "https://api.deepseek.com/v1",
            models: ["deepseek-chat"],
            targets: { codearts: true },
            keys: [{ id: "k1", apiKey: "sk-test-123", active: true }],
          },
        ],
      },
    });
    assert.deepEqual(res1.owned, ["clowder-deepseek"]);
    const after1 = JSON.parse(fs.readFileSync(cfgPath, "utf8"));
    assert.ok(after1.provider.magpie);
    assert.equal(after1.provider["clowder-deepseek"].options.apiKey, "sk-test-123");
    assert.ok(Array.isArray(after1.plugin) && after1.plugin.some((p) => p.endsWith("codearts-provider-hook.mjs")));

    // Removing the target cleans up only Clowder-owned provider while keeping magpie intact
    const res2 = await handle({
      action: "sync_providers",
      configDir: tmpDir,
      pluginDir: PLUGIN_DIR,
      payload: { targetId: "codearts", prevOwned: res1.owned, providers: [] },
    });
    assert.deepEqual(res2.owned, []);
    const after2 = JSON.parse(fs.readFileSync(cfgPath, "utf8"));
    assert.ok(after2.provider.magpie);
    assert.equal(after2.provider["clowder-deepseek"], undefined);
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

test("parseCodeartsModelsOutput extracts model IDs and labels cleanly", () => {
  const sample = [
    "model_id                                   model_name",
    "-----------------------------------------------------",
    "huaweicloud-maas/GLM-5.2                   GLM-5.2",
    "huaweicloud-maas/speed                     智速模式",
  ].join("\n");
  const parsed = parseCodeartsModelsOutput(sample);
  assert.equal(parsed.length, 2);
  assert.equal(parsed[0].id, "huaweicloud-maas/GLM-5.2");
  assert.equal(parsed[1].label, "智速模式");
});
