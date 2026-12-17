"use strict";
const kinds = {
  profile: "资料",
  preference: "偏好",
  rule: "规则",
  reference: "参考",
  fact: "事实",
  procedure: "流程",
  episode: "经历",
};
const formatTime = (ms) =>
  new Date(ms).toLocaleString("zh-CN", {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });

function editMemory(m = {}) {
  const body = modal(m.id ? "编辑记忆" : "新增记忆", "保存", async () => {
    await api("save", {
      ...actor,
      input: {
        id: m.id,
        text: text.value,
        scope: scope.value,
        kind: kind.value,
        tags: tags.value
          .split(/[,，]/)
          .map((s) => s.trim())
          .filter(Boolean),
        why: why.value,
      },
    });
    Object.assign(query, { offset: 0, query: "", scope: "all", kind: "", archived: false });
    toast("已保存记忆");
  });
  const text = field(body, "内容", m.text, "textarea");
  text.required = true;
  text.rows = 4;
  text.focus({ focusVisible: true });
  const bar = el("div", "bar");
  body.append(bar);
  const allowed = { global: scopes.global };
  if (actor.project) allowed.project = scopes.project;
  if (actor.agent) allowed.agent = scopes.agent;
  const scope = field(
    bar,
    "范围",
    m.scope || (actor.project ? "project" : actor.agent ? "agent" : "global"),
    "select",
    allowed,
  );
  scope.disabled = !!m.id;
  const kind = field(bar, "类别", m.kind || "fact", "select", kinds);
  const tags = field(body, "标签（逗号分隔）", (m.tags || []).join("，"));
  const why = field(body, "依据", m.why);
}

function renderMemories(root, rows) {
  const filters = el("form", "bar filters");
  const search = el("input", "grow");
  search.type = "search";
  search.value = query.query;
  search.placeholder = "搜索记忆、标签和实体";
  search.setAttribute("aria-label", "搜索记忆");
  filters.append(
    search,
    el("button", "btn subtle", "搜索"),
    button("新增", () => editMemory(), "btn primary"),
  );
  const options = el("div", "bar filters");
  const apply = () => {
    Object.assign(query, {
      query: search.value.trim(),
      scope: scope.value,
      kind: kind.value,
      archived: archived.checked,
      offset: 0,
    });
    refresh();
  };
  filters.onsubmit = (e) => {
    e.preventDefault();
    apply();
  };
  const scope = field(options, "", query.scope, "select", { all: "全部范围", ...scopes });
  const kind = field(options, "", query.kind, "select", { "": "全部类别", ...kinds });
  scope.setAttribute("aria-label", "范围");
  kind.setAttribute("aria-label", "类别");
  const box = el("label", "archive"),
    archived = el("input");
  archived.type = "checkbox";
  archived.checked = query.archived;
  box.append(archived, "已归档");
  options.append(box);
  scope.onchange = kind.onchange = archived.onchange = apply;
  root.append(filters, options);
  if (!rows.length) {
    const filtered = query.query || query.kind || query.offset || query.scope !== "all" || query.archived;
    const empty = el("div", "empty");
    empty.append(el("h2", "", filtered ? "没有匹配的记忆" : "还没有记忆"));
    if (filtered)
      empty.append(
        button("清除筛选", () => {
          Object.assign(query, { offset: 0, scope: "all", kind: "", query: "", archived: false });
          refresh();
        }),
      );
    else empty.append(el("p", "muted", "对话后自动提炼的事实会出现在这里，也可以手动新增。"));
    root.append(empty);
  }
  for (const m of rows) {
    const row = el("article", "record"),
      left = el("div", "grow"),
      actions = el("div", "bar");
    const meta = el("div", "meta");
    meta.append(
      el("strong", "", kinds[m.kind]),
      el("span", "", scopes[m.scope]),
      el("time", "", formatTime(m.updated)),
    );
    if (m.archived)
      meta.append(
        el(
          "span",
          "",
          { forgotten: "已遗忘", duplicate: "已合并", superseded: "已过时" }[m.archived] || "已归档",
        ),
      );
    left.append(meta, el("div", "fact", m.text));
    if (m.tags?.length) left.append(el("small", "muted", m.tags.join(" · ")));
    if (m.why || m.topic) {
      const more = el("details");
      more.append(el("summary", "", "来源"), el("p", "muted", [m.why, m.topic].filter(Boolean).join(" · ")));
      left.append(more);
    }
    if (!m.archived)
      actions.append(
        button("编辑", () => editMemory(m), "btn ghost"),
        button(
          "遗忘",
          () => {
            const body = modal("遗忘这条记忆？", "遗忘", async () => {
              await api("forget", { ...actor, id: m.id });
              toast("已移到归档");
            });
            body.append(el("p", "fact", m.text), el("p", "muted", "归档后不再用于检索和自动召回。"));
          },
          "btn ghost",
        ),
      );
    row.append(left, actions);
    root.append(row);
  }
  if (query.offset || rows.length === query.limit) {
    const pages = el("div", "bar end");
    if (query.offset)
      pages.append(
        button("上一页", () => {
          query.offset -= query.limit;
          refresh();
        }),
      );
    if (rows.length === query.limit)
      pages.append(
        button("下一页", () => {
          query.offset += query.limit;
          refresh();
        }),
      );
    root.append(pages);
  }
}
function renderDreams(root, runs) {
  if (!runs.length) root.append(el("p", "empty", "暂无做梦记录。话题归档或空闲后会自动整理记忆。"));
  for (const run of runs) {
    const details = el("details", "run"),
      summary = el("summary");
    const kind = { idle: "空闲整理", archived: "话题归档", correction: "偏好纠正" }[run.reason] || "自动整理";
    summary.textContent = [
      formatTime(run.at),
      kind,
      scopes[run.scope],
      run.rolledBack ? "已回滚" : run.changes.length + " 项变更",
    ].join(" · ");
    details.append(summary);
    for (const change of run.changes) {
      const label =
        { superseded: "过时", merge: "合并", duplicate: "去重", pattern: "高频关联" }[change.action] ||
        "更新";
      details.append(
        el("h3", "", label),
        el("div", "fact", change.before),
        el("div", "muted", "整理后 · " + change.after),
      );
    }
    if (!run.rolledBack && run.changes.length)
      details.append(
        button("回滚本次整理", () => {
          const body = modal("回滚本次整理？", "回滚", async () => {
            await api("rollback", { ...actor, id: run.id });
            toast("已恢复整理前的记录");
          });
          body.append(
            el("p", "", "将恢复 " + run.changes.length + " 项变更。若记录已被修改，本次回滚会取消。"),
          );
        }),
      );
    root.append(details);
  }
}
