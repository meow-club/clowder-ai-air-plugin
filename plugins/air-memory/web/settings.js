/* Settings view: config form, usage status and CLI setup commands. */
function renderSettings(root, state, actor) {
  const cfg = state.config || {};
  const usage = state.usage || { hour: 0, day: 0 };
  const section = el("section", "settings");
  section.appendChild(el("h2", "settings-title", "设置"));
  const meta = el("div", "settings-meta");
  for (const label of [
    state.modelReady ? "远端提取" : "本地提取",
    state.embeddingReady ? "远端向量" : "本地向量",
    "队列 " + state.queue,
    "失败 " + state.failed,
    "本小时 " + usage.hour + " Token",
    "今日 " + usage.day + " Token",
  ]) {
    meta.append(el("span", "", label));
  }
  section.append(meta);
  const provider = state.provider;
  if (provider.external) section.append(el("p", "settings-note", "当前使用启动环境中的模型接口。"));
  else {
    const setup = el("div", "settings-actions");
    if (!state.modelReady) setup.append(el("span", "muted", "本地模式只提取明确的偏好、规则和决定。"));
    setup.append(
      button("配置接口", () => {
        const body = modal("模型接口", "保存到本机", async () => {
          await api("provider", {
            BaseURL: base.value.trim(),
            APIKey: key.value.trim(),
            EmbeddingURL: embedding.value.trim(),
            EmbeddingModel: model.value.trim(),
            EmbeddingKey: embKey.value.trim(),
          });
          toast("模型接口已更新");
        });
        body.append(
          el(
            "small",
            "muted",
            "启用后，提取和整理会发送脱敏对话或记忆。向量接口会收到记忆和检索词。留空地址可停用对应接口。",
          ),
        );
        const base = field(body, "对话接口地址", provider.base);
        base.placeholder = "https://…/v1";
        base.type = "url";
        const key = field(body, "对话 API Key");
        key.type = "password";
        key.autocomplete = "new-password";
        const embedding = field(body, "向量接口地址", provider.embedding);
        embedding.type = "url";
        const model = field(body, "向量模型", provider.model);
        const embKey = field(body, "向量 API Key");
        embKey.type = "password";
        embKey.autocomplete = "new-password";
        body.append(
          el("small", "muted", "密钥保存在本机数据目录的 model.json 中。地址不变时，密钥留空可沿用原值。"),
        );
        base.focus();
      }),
    );
    section.append(setup);
  }
  const form = el("form", "settings-form");
  form.noValidate = true;
  const block = (title, rows, hint) => {
    const box = el("div", "settings-block"),
      group = el("div", "inset-group");
    box.appendChild(el("h3", "settings-h", title));
    rows.forEach((row, i) => {
      if (i) group.appendChild(el("div", "inset-div"));
      group.appendChild(row);
    });
    box.appendChild(group);
    if (hint) box.appendChild(el("p", "settings-hint", hint));
    return box;
  };
  const rowOf = (label, input, cls) => {
    const row = el("label", "inset-row " + cls);
    row.append(el("span", "inset-label", label), input);
    return { node: row, input };
  };
  const toggle = (label, checked) => {
    const input = el("input", "settings-check");
    input.type = "checkbox";
    input.checked = !!checked;
    return rowOf(label, input, "settings-toggle");
  };
  const control = (label, input, placeholder) => {
    input.className = "settings-control";
    if (placeholder) input.placeholder = placeholder;
    return rowOf(label, input, "settings-field");
  };
  const newInput = (props) => Object.assign(el("input"), props);
  const extract = toggle("启用自动提取", cfg.extract);
  const extractModel = control("提取模型", newInput({ type: "text", value: cfg.extractModel || "" }));
  const dream = toggle("启用自动整理", cfg.dream);
  const dreamModel = control(
    "整理模型",
    newInput({ type: "text", value: cfg.dreamModel || "" }),
    "留空使用本地整理",
  );
  form.appendChild(block("自动整理", [extract.node, extractModel.node, dream.node, dreamModel.node]));
  const idle = control(
    "空闲触发（分钟）",
    newInput({
      type: "number",
      min: "1",
      max: "10080",
      step: "1",
      inputMode: "numeric",
      value: String(cfg.idleMinutes ?? ""),
    }),
  );
  const hourly = control(
    "每小时预算",
    newInput({ type: "number", min: "0", step: "1", inputMode: "numeric", value: String(cfg.hourly ?? "") }),
  );
  const daily = control(
    "每日预算",
    newInput({ type: "number", min: "0", step: "1", inputMode: "numeric", value: String(cfg.daily ?? "") }),
  );
  form.appendChild(
    block(
      "预算与频率",
      [idle.node, hourly.node, daily.node],
      "按 Token 预留用量，任一预算为 0 时暂停远端调用。",
    ),
  );
  let saving = false;
  const saveBtn = button("保存设置", () => save(), "btn primary");
  saveBtn.type = "button";
  const actions = el("div", "settings-actions");
  actions.appendChild(saveBtn);
  form.appendChild(actions);
  const setBusy = (busy) => {
    saving = busy;
    saveBtn.disabled = busy;
    saveBtn.textContent = busy ? "保存中…" : "保存设置";
  };
  const check = (label, input, min, max) => {
    const v = input.value.trim() === "" ? NaN : Number(input.value);
    if (!Number.isInteger(v) || v < min || (max != null && v > max)) {
      toast(label + (max != null ? `需为 ${min}–${max} 的整数` : `需为不小于 ${min} 的整数`), true);
      input.focus();
      return null;
    }
    return v;
  };
  async function save() {
    if (saving) return;
    const idleV = check("空闲触发", idle.input, 1, 10080);
    if (idleV === null) return;
    const hourV = check("每小时预算", hourly.input, 0, null);
    if (hourV === null) return;
    const dayV = check("每日预算", daily.input, 0, null);
    if (dayV === null) return;
    const next = {
      extract: extract.input.checked,
      dream: dream.input.checked,
      extractModel: extractModel.input.value.trim(),
      dreamModel: dreamModel.input.value.trim(),
      idleMinutes: idleV,
      hourly: hourV,
      daily: dayV,
    };
    setBusy(true);
    try {
      await api("config", next);
    } catch (e) {
      toast(e && e.message ? "保存失败：" + e.message : "保存失败，请重试", true);
      setBusy(false);
      return;
    }
    setBusy(false);
    toast("设置已保存");
    await refresh();
  }
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    save();
  });
  form.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && e.target.matches('input:not([type="checkbox"])')) {
      e.preventDefault();
      save();
    }
  });
  const cliBlock = el("div", "settings-block");
  cliBlock.appendChild(el("h3", "settings-h", "命令行接入"));
  const cliList = el("div", "inset-group");
  cliBlock.appendChild(cliList);
  cliBlock.appendChild(el("p", "settings-hint", "配置只含本机二进制路径、数据目录和所选身份，不含管理或模型密钥。"));
  async function copyCmd(text, input) {
    if (!text) return;
    try {
      if (
        document.featurePolicy?.allowsFeature("clipboard-write") === false ||
        !navigator.clipboard?.writeText
      )
        throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(text);
      toast("已复制配置");
    } catch (e) {
      input.focus();
      input.select();
      input.setSelectionRange(0, text.length);
      if (document.execCommand?.("copy")) toast("已复制配置");
      else toast("已选中配置，请使用复制快捷键");
    }
  }
  async function loadCli() {
    cliList.replaceChildren(el("div", "inset-row settings-cli-msg"));
    const holder = cliList.firstElementChild;
    holder.appendChild(el("span", "settings-hint", "正在读取配置…"));
    let data;
    try {
      data = await api("cli", actor);
    } catch (e) {
      holder.replaceChildren(el("span", "settings-hint", "配置读取失败"));
      holder.appendChild(button("重试", loadCli, "btn ghost"));
      return;
    }
    cliList.replaceChildren();
    [
      ["Air", data && data.air],
      ["Claude", data && data.claude],
      ["Codex", data && data.codex],
      ["Antigravity", data && data.antigravity],
    ].forEach(([name, cmd], i) => {
      if (i) cliList.appendChild(el("div", "inset-div"));
      const input = Object.assign(el("textarea"), { rows: 2, readOnly: true, value: cmd || "" });
      input.className = "settings-cmd";
      input.setAttribute("aria-label", name + " 接入配置");
      const copy = button("复制", () => copyCmd(cmd || "", input), "btn subtle");
      copy.disabled = !cmd;
      const row = el("div", "inset-row settings-cli-row");
      row.append(el("span", "inset-label", name), input, copy);
      cliList.appendChild(row);
    });
  }
  section.appendChild(form);
  section.appendChild(cliBlock);
  root.appendChild(section);
  loadCli();
}
