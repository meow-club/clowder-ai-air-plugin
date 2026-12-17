/* 实体关系：以最强概念为中心的 SVG 星图 + 全部关系列表。 */
const GRAPH_NS = "http://www.w3.org/2000/svg";
function graphNode(tag, attrs, text) {
  const n = document.createElementNS(GRAPH_NS, tag);
  if (attrs) for (const k in attrs) n.setAttribute(k, attrs[k]);
  if (text !== undefined) n.textContent = text;
  return n;
}
const graphWeight = (w) => String(+w.toFixed(3) || +w.toPrecision(2));
function graphFit(text, max) {
  const chars = [...text];
  const w = (ch) =>
    ch.codePointAt(0) > 0x2e7f ? 1 : ch === " " ? 0.32 : ch >= "A" && ch <= "Z" ? 0.9 : 0.58;
  let total = 0,
    out = "",
    used = 0;
  for (const ch of chars) total += w(ch);
  if (total <= max) return text;
  for (const ch of chars) {
    if (used + w(ch) > max - 1) break;
    used += w(ch);
    out += ch;
  }
  return out + "…";
}
function renderGraph(root, edges, onSearch) {
  if (!root) return;
  const old = root.querySelector(".graph-panel");
  if (old) old.remove();
  const panel = el("div", "graph-panel");
  const search = (name) => {
    if (typeof onSearch === "function") onSearch(name);
  };
  const rel = (Array.isArray(edges) ? edges : [])
    .map((e, i) => {
      const from = String(e?.from ?? "").trim(),
        to = String(e?.to ?? "").trim();
      const w = Number(e?.weight);
      return { from, to, weight: Number.isFinite(w) ? Math.max(0, w) : 0, i };
    })
    .filter((r) => r.from && r.to && r.from !== r.to)
    .sort((a, b) => b.weight - a.weight || a.i - b.i);
  if (!rel.length) {
    const empty = el("div", "inset-group graph-empty");
    empty.append(
      el("div", "graph-empty-title", "还没有实体关联"),
      el("div", "graph-empty-sub", "给记忆加上标签，它们就会在这里连起来。"),
    );
    panel.append(empty);
    root.append(panel);
    return;
  }
  const totals = new Map();
  for (const r of rel) {
    totals.set(r.from, (totals.get(r.from) || 0) + r.weight);
    totals.set(r.to, (totals.get(r.to) || 0) + r.weight);
  }
  let center = rel[0].from,
    best = -1;
  for (const r of rel)
    for (const name of [r.from, r.to]) {
      const total = totals.get(name);
      if (total > best) {
        best = total;
        center = name;
      }
    }
  const around = new Map();
  for (const r of rel) {
    const other = r.from === center ? r.to : r.to === center ? r.from : "";
    if (other && (!around.has(other) || r.weight > around.get(other))) around.set(other, r.weight);
  }
  const spokes = [...around.entries()].sort((a, b) => b[1] - a[1]).slice(0, 4);
  const svg = graphNode("svg", {
    viewBox: "0 0 300 200",
    class: "graph-svg",
    role: "group",
    "aria-label": `实体关系图：以「${center}」为中心，展示最强 ${spokes.length} 条关联`,
  });
  const slots = {
    1: [[43, 100]],
    2: [
      [43, 100],
      [257, 100],
    ],
    3: [
      [43, 100],
      [257, 54],
      [257, 146],
    ],
    4: [
      [43, 48],
      [257, 48],
      [43, 152],
      [257, 152],
    ],
  }[spokes.length];
  const maxW = Math.max(...spokes.map((s) => s[1]), 0);
  spokes.forEach(([, weight], i) => {
    const [x, y] = slots[i];
    svg.append(
      graphNode("line", {
        x1: 150,
        y1: 100,
        x2: x,
        y2: y,
        class: "graph-edge",
        "stroke-width": (1.2 + (maxW > 0 ? weight / maxW : 0) * 2).toFixed(2),
      }),
    );
  });
  const addNode = (name, x, y, isCenter, weight = 0) => {
    const w = isCenter ? 100 : 80,
      h = isCenter ? 34 : 28;
    const g = graphNode("g", {
      class: "graph-node",
      role: "button",
      tabindex: "0",
      "aria-label": isCenter
        ? `${name}，中心实体，检索相关记忆`
        : `${name}，权重 ${graphWeight(weight)}，检索相关记忆`,
    });
    const pick = () => search(name);
    g.addEventListener("click", pick);
    g.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        pick();
      }
    });
    g.append(graphNode("title", null, isCenter ? name : `${name} · 权重 ${graphWeight(weight)}`));
    g.append(
      graphNode("rect", {
        class: isCenter ? "graph-pill is-center" : "graph-pill",
        x: x - w / 2,
        y: y - h / 2,
        width: w,
        height: h,
        rx: isCenter ? 10 : 8,
      }),
    );
    g.append(
      graphNode(
        "text",
        {
          class: isCenter ? "graph-label is-center" : "graph-label",
          x,
          y,
          "text-anchor": "middle",
          "dominant-baseline": "central",
          "aria-hidden": "true",
        },
        graphFit(name, isCenter ? 6.2 : 5.2),
      ),
    );
    if (!isCenter)
      g.append(
        graphNode(
          "text",
          {
            class: "graph-weight",
            x,
            y: y <= 100 ? y + 26 : y - 20,
            "text-anchor": "middle",
            "aria-hidden": "true",
          },
          `权重 ${graphWeight(weight)}`,
        ),
      );
    svg.append(g);
  };
  addNode(center, 150, 100, true);
  spokes.forEach(([name, weight], i) => addNode(name, slots[i][0], slots[i][1], false, weight));
  panel.append(svg);
  const relations = el("div", "graph-relations");
  const head = el("div", "graph-list-head");
  head.append(el("span", "", "全部关系"), el("span", "graph-count", `共 ${rel.length} 条`));
  const group = el("div", "inset-group graph-list");
  rel.forEach((r, i) => {
    if (i) group.append(el("div", "inset-div"));
    const row = el("div", "inset-row graph-rel");
    const pair = el("div", "graph-pair");
    pair.append(
      button(r.from, () => search(r.from), "btn ghost btn-sm graph-entity"),
      el("span", "graph-join", "与"),
      button(r.to, () => search(r.to), "btn ghost btn-sm graph-entity"),
    );
    row.append(pair, el("span", "inset-effort-tag graph-weight-tag", `权重 ${graphWeight(r.weight)}`));
    group.append(row);
  });
  relations.append(head, group);
  panel.append(relations);
  root.append(panel);
}
