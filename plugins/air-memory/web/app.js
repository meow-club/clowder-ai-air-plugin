"use strict";
const $ = (selector) => document.querySelector(selector);
const tabs = { memories: "记忆", graph: "关联", dreams: "做梦日志", access: "权限", settings: "设置" };
const scopes = { global: "全局", project: "项目", agent: "成员" };
const query = { query: "", scope: "all", kind: "", archived: false, limit: 50, offset: 0 };
let token = "",
  actor,
  state,
  revision = 0,
  timer;
let tab = location.hash === "#settings" ? "settings" : "memories";
const dark = matchMedia("(prefers-color-scheme: dark)");
function theme() {
  const opts = new URLSearchParams(location.search);
  document.documentElement.dataset.theme = opts.get("theme") || (dark.matches ? "dark" : "light");
  document.documentElement.dataset.uiStyle = opts.get("uiStyle") === "catcafe" ? "catcafe" : "";
}
dark.addEventListener("change", theme);
theme();

function el(tag, className = "", text = "") {
  const node = document.createElement(tag);
  node.className = className;
  node.textContent = text;
  return node;
}
function button(label, click, className = "btn subtle") {
  const node = el("button", className, label);
  node.type = "button";
  node.addEventListener("click", click);
  return node;
}
function toast(text, isError = false) {
  const out = $("output");
  out.hidden = false;
  out.textContent = text;
  out.className = isError ? "error" : "";
  clearTimeout(timer);
  timer = setTimeout(() => (out.hidden = true), 3600);
}
async function api(action, body = {}) {
  const resp = await fetch("/api/" + action, {
    method: "POST",
    credentials: "omit",
    redirect: "error",
    headers: { "Content-Type": "application/json", Authorization: "Bearer " + token },
    body: JSON.stringify(body),
  }).catch(() => {
    throw Error("无法连接记忆服务，请确认 air-memory 服务正在运行。");
  });
  if (resp.status === 401) throw Error("管理令牌不正确，请重新选择 admin.token。");
  const data = await resp.json();
  if (!resp.ok) throw Error(data.error || "请求未完成，请重试。");
  return data;
}
$("#choose").onclick = () => $("#keyFile").click();
$("#keyFile").onchange = async (e) => {
  const file = e.target.files[0];
  if (!file) return;
  if (file.name !== "admin.token" || file.size > 128) {
    $("#unlock .error").textContent = "请选择 admin.token 文件。";
    return;
  }
  $("#key").value = (await file.text()).trim();
  e.target.value = "";
  $("#unlock").requestSubmit();
};
$("#unlock").onsubmit = async (e) => {
  e.preventDefault();
  token = $("#key").value.trim();
  const submit = $("#unlock .primary");
  submit.disabled = true;
  try {
    state = await api("state");
    $("#key").value = "";
    $("#unlock").hidden = true;
    $("nav").hidden = $("#switch").hidden = false;
    actor = state.actors.find((a) => a.agent && a.project) || state.actors[0] || { agent: "", project: "" };
    await refresh(false);
  } catch (err) {
    $("#unlock .error").textContent = err.message;
    $("#key").focus();
  } finally {
    submit.disabled = false;
  }
};
for (const [id, title] of Object.entries(tabs)) {
  const b = button(
    title,
    () => {
      $("output").hidden = true;
      tab = id;
      refresh();
    },
    "btn ghost",
  );
  b.dataset.tab = id;
  $("nav").append(b);
}
function blocked() {
  return state.revoked.some((r) => actor[r.scope] === r.owner);
}
async function refresh(reload = true) {
  const id = ++revision,
    view = $("#view");
  for (const item of $("nav").children)
    item.setAttribute("aria-current", item.dataset.tab === tab ? "page" : "false");
  view.replaceChildren(el("p", "muted", "正在读取…"));
  try {
    const info = reload ? await api("state") : state;
    if (id !== revision) return;
    state = info;
    const scope = [actor.agent, actor.project.split(/[\\/]/).at(-1)].filter(Boolean).join(" · ") || "全局";
    $("#switch").textContent = "切换范围 · " + scope;
    $("#switch").title = [actor.agent, actor.project].filter(Boolean).join(" · ") || scope;
    const target = el("div", "content");
    if (tab === "access") renderAccess(target);
    else if (tab === "settings") renderSettings(target, state, { ...actor });
    else if (blocked()) {
      target.append(
        el("p", "muted", "当前范围已撤权，记忆和自动召回均已停用。"),
        button("查看权限", () => {
          tab = "access";
          refresh();
        }),
      );
    } else {
      const action = { memories: "list", dreams: "runs", graph: "graph" }[tab];
      const rows = await api(action, tab === "memories" ? { ...actor, ...query } : actor);
      if (id !== revision) return;
      if (tab === "memories") renderMemories(target, rows);
      if (tab === "dreams") renderDreams(target, rows);
      if (tab === "graph")
        renderGraph(target, rows, (term) => {
          Object.assign(query, { query: term, offset: 0, archived: false, scope: "all", kind: "" });
          tab = "memories";
          refresh();
        });
    }
    view.replaceChildren(target);
  } catch (e) {
    if (id === revision)
      view.replaceChildren(
        el("p", "error", e.message),
        button("重试", () => refresh()),
      );
  }
}
function field(parent, label, value = "", tag = "input", choices = null) {
  const wrap = el("label", "field", label),
    input = el(tag);
  if (choices) for (const [val, name] of Object.entries(choices)) input.add(new Option(name, val));
  input.value = value;
  wrap.append(input);
  parent.append(wrap);
  return input;
}
function modal(title, primary, submit) {
  const dlg = $("dialog"),
    form = el("form"),
    body = el("div", "form-body"),
    bar = el("div", "bar end");
  const heading = el("h2", "", title);
  heading.id = "dialog-heading";
  const err = el("div", "error");
  err.setAttribute("role", "alert");
  const go = el("button", "btn primary", primary);
  bar.append(
    button("取消", () => dlg.close(), "btn ghost"),
    go,
  );
  form.append(heading, body, err, bar);
  dlg.replaceChildren(form);
  form.onsubmit = async (e) => {
    e.preventDefault();
    if (go.disabled) return;
    go.disabled = true;
    try {
      await submit();
      dlg.close();
      await refresh();
    } catch (error) {
      err.textContent = error.message;
    } finally {
      go.disabled = false;
    }
  };
  dlg.showModal();
  return body;
}
$("#switch").onclick = () => {
  const body = modal("切换记忆范围", "切换", async () => {
    actor = await api("identity", { agent: agent.value.trim(), project: project.value.trim() });
    query.offset = 0;
  });
  const agent = field(body, "成员 ID", actor.agent);
  const project = field(body, "项目绝对路径", actor.project);
  for (const [name, node] of [
    ["agent", agent],
    ["project", project],
  ]) {
    const list = el("datalist");
    list.id = name;
    for (const x of new Set(state.actors.map((a) => a[name]).filter(Boolean))) list.append(new Option(x, x));
    node.setAttribute("list", name);
    body.append(list);
  }
  body.append(el("small", "muted", "两项都留空时只显示全局记忆。"));
  agent.focus();
};
function renderAccess(root) {
  for (const scope of ["project", "agent"]) {
    root.append(el("h2", "", scopes[scope]));
    const names = new Set(
      [
        actor[scope],
        ...state.actors.map((a) => a[scope]),
        ...state.revoked.filter((r) => r.scope === scope).map((r) => r.owner),
      ].filter(Boolean),
    );
    if (!names.size) root.append(el("p", "muted", "还没有关联的" + scopes[scope] + "，可在上方切换范围。"));
    for (const owner of names) {
      const revoked = state.revoked.some((r) => r.scope === scope && r.owner === owner);
      const row = el("div", "record");
      row.append(
        el("span", "grow", owner),
        el("small", "muted", revoked ? "已撤权" : "可访问"),
        button(
          revoked ? "恢复" : "撤权",
          async (e) => {
            e.currentTarget.disabled = true;
            try {
              await api("revoke", { scope, owner, revoked: !revoked });
              await refresh();
              toast(revoked ? "已恢复访问" : "已停止查询、召回和后台任务");
            } catch (err) {
              toast(err.message, true);
              await refresh();
            }
          },
          revoked ? "btn subtle" : "btn danger",
        ),
      );
      root.append(row);
    }
  }
}
