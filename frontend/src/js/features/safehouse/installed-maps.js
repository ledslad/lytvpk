import { formatSyncBytes } from "./presets.js";

const labels = {
  verified: "校验通过", checking: "正在校验…", unavailable: "暂无法校验",
  last_verified: "上次校验通过", last_mismatch: "上次校验不一致",
  mismatch: "校验不一致", missing: "未下载", failed: "下载失败",
};

function mapRows(plan) {
  const replaced = new Map((plan.replacements || []).map(file => [file.name.toLowerCase(), file]));
  const failed = new Set(plan.failed_ids);
  const rows = (plan.missing || []).map(item => {
    const old = replaced.get(`${item.id}.vpk`.toLowerCase());
    return {
      id: item.id, title: item.title || old?.title, filename: old?.name || `${item.id}.vpk`, size: item.size_bytes,
      verification: old ? "mismatch" : failed.has(item.id) ? "failed" : "missing",
      repair: Boolean(old && item.download_url && !plan.allowlist_enabled),
      sizeMismatch: old && !plan.verify_map_contents,
      source: old ? "" : item.download_url ? "来源：服务器" : "来源：Steam 工坊",
    };
  });
  rows.push(...(plan.installed || []));
  const rank = { mismatch: 0, last_mismatch: 0, failed: 1, missing: 1, unavailable: 2, checking: 2 };
  return rows.sort((a, b) => (rank[a.verification] ?? 3) - (rank[b.verification] ?? 3));
}

export function createInstalledMaps(element, button, repairMap) {
  const view = element("section", "safehouse-installed");
  view.hidden = true;
  const header = element("div", "safehouse-installed-header");
  const count = element("h4");
  const search = element("input", "form-input");
  search.type = "search";
  search.placeholder = "搜索地图、文件名或 ID";
  search.setAttribute("aria-label", "搜索服务器地图");
  const list = element("ul", "safehouse-installed-list");
  header.append(count, search);
  view.append(header, list);
  let files = [];
  let busy = false;
  let repairButtons = [];

  function filter() {
    const term = search.value.trim().toLowerCase();
    const matches = term ? files.filter(file => [file.title, file.filename, file.id].some(value => value?.toLowerCase().includes(term))) : files;
    count.textContent = `地图文件（${term ? `${matches.length} / ` : ""}${files.length}）`;
    repairButtons = [];
    list.replaceChildren();
    if (!matches.length) list.append(element("li", "safehouse-installed-empty", "没有符合条件的地图文件"));
    for (const file of matches) {
      const row = element("li", "safehouse-installed-row");
      const identity = element("div");
      const name = file.title || file.filename;
      identity.append(element("strong", "", name));
      const details = [];
      if (name !== file.filename) details.push(file.filename);
      if (file.filename.toLowerCase() !== `${file.id}.vpk`.toLowerCase()) details.push(`地图 ID：${file.id}`);
      if (details.length) identity.append(element("small", "", details.join(" · ")));
      if (file.source) identity.append(element("small", "", file.source));
      const state = file.verification;
      const status = element("span", "safehouse-installed-state", file.sizeMismatch ? "大小不一致" : labels[state] || "本机已有");
      status.dataset.state = state || "present";
      const controls = element("span", "safehouse-map-controls");
      controls.append(status);
      if (file.repair) {
        const repair = button("从服务器下载", () => repairMap(file));
        repair.disabled = busy;
        repair.title = `从服务器下载，仅替换 ${file.filename}`;
        repair.setAttribute("aria-label", repair.title);
        repairButtons.push(repair);
        controls.append(repair);
      } else if (state === "mismatch") {
        status.textContent += "，需手动核对";
      }
      row.append(identity, element("span", "safehouse-installed-size", file.size ? formatSyncBytes(file.size) : ""), controls);
      list.append(row);
    }
  }
  search.addEventListener("input", filter);
  function render(plan) {
    files = plan ? mapRows(plan) : [];
    view.hidden = !files.length;
    search.hidden = files.length < 8;
    if (search.hidden) search.value = "";
    if (view.hidden) { list.replaceChildren(); repairButtons = []; }
    else filter();
  }
  function setBusy(value) {
    busy = value;
    for (const action of repairButtons) action.disabled = busy;
  }
  return { view, render, setBusy };
}
