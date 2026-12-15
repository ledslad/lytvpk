import { formatSyncBytes } from "./presets.js";
import { createMapProgress } from "./sync-progress.js";
import { createMapCovers } from "./map-covers.js";
import { createPlayLabels } from "./play-progress.js";

const labels = {
  catalog: "待检查",
  syncing: "校验不一致，服务器同步中，请稍后重新检查",
  verified: "校验通过", pending_check: "待校验", checking: "正在校验…", unavailable: "暂无法校验",
  last_verified: "上次校验通过", last_mismatch: "上次校验不一致",
  mismatch: "校验不一致", missing: "未下载", failed: "下载失败",
  removed: "服务器已移除", kept: "服务器已移除 · 本次保留", protected: "已保护",
  manual: "需手动处理", locked: "文件被占用，请退出游戏后重试",
};
const groups = [
  ["all", "全部"], ["attention", "待处理"], ["mismatch", "待核对"], ["missing", "待下载"],
  ["active", "进行中"], ["removed", "待移除"], ["protected", "已保留"], ["normal", "正常"],
];
const statusGroups = {
  catalog: [8, "catalog"],
  locked: [-1, "mismatch"], mismatch: [0, "mismatch"], syncing: [0, "mismatch"], last_mismatch: [0, "mismatch"],
  failed: [1, "missing"], missing: [2, "missing"], active: [3, "active"], checking: [3, "active"],
  removed: [4, "removed"], manual: [5, "mismatch"], unavailable: [5, "mismatch"],
  protected: [6, "protected"], kept: [6, "protected"], pending_check: [7, "active"],
};
const collator = new Intl.Collator("zh-CN", { numeric: true, sensitivity: "base" });

function validWorkshop(id) {
  return /^\d{6,19}$/.test(id) && BigInt(id) >= 100000n && BigInt(id) <= 9223372036854775807n;
}

function partNumber(file) {
  return file.card.part > 0 ? file.card.part : 0;
}

function displayAuthor(value) {
  return (value || '').normalize('NFC').replace(/[\u0300-\u036f]{3,}/gu, '').trim();
}

function mapRows(plan, cleanup, locked) {
  const cards = new Map((plan.catalog || plan.map_cards || []).map(item => [item.id, item]));
  const removed = new Map((plan.removed_cards || []).map(item => [item.filename, item]));
  const replaced = new Map((plan.replacements || []).map(file => [file.name.toLowerCase(), file]));
  const failed = new Set(plan.failed_ids);
  const rows = (plan.missing || []).map(item => {
    const old = replaced.get(`${item.id}.vpk`.toLowerCase());
    return {
      id: item.id, title: item.title || old?.title, filename: old?.name || `${item.id}.vpk`, size: item.size_bytes,
      verification: old ? "mismatch" : failed.has(item.id) ? "failed" : "missing",
      repair: Boolean(old && item.download_url && !plan.allowlist_enabled),
      sizeMismatch: old && !plan.verify_map_contents, workshop: item.workshop_id,
      confirm: item.download_url && !validWorkshop(item.workshop_id),
      source: old ? "" : item.download_url ? "来源：服务器" : "来源：Steam 工坊",
    };
  });
  for (const item of plan.catalog || []) rows.push({ id: item.id, filename: `${item.id}.vpk`, size: item.size, verification: "catalog" });
  for (const item of plan.installed || []) rows.push({ ...item });
  for (const task of plan.in_progress || []) {
    rows.push({ id: task.map_id, title: task.title, filename: task.map_id ? `${task.map_id}.vpk` : task.title,
      verification: "active", task, size: task.total_size });
  }
  for (const item of plan.cleanup || []) {
    const snapshot = removed.get(item.name);
    rows.push({ id: snapshot?.id || item.name.slice(0, -4), filename: item.name, title: item.title, size: item.size, snapshot,
      workshop: item.workshop_id, retired: true, verification: cleanup ? "removed" : "kept" });
  }
  for (const [items, removed] of [[plan.unresolved, false], [plan.protected_cleanup, true]]) {
    for (const item of items || []) {
      rows.push({ id: removed ? item.id.slice(0, -4) : item.id, title: item.title, size: item.size_bytes,
        filename: removed ? item.id : `${item.id}.vpk`, workshop: item.workshop_id, retired: removed,
        verification: item.protection ? "protected" : "manual", protection: item.protection,
        source: [removed && "服务器已移除", item.source_problem].filter(Boolean).join(" · ") });
    }
  }
  for (const row of rows) {
    if (locked && row.filename.toLowerCase() === locked) row.verification = "locked";
    [row.priority, row.group] = statusGroups[row.verification] || [8, "normal"];
    row.card = { ...(row.retired ? row.snapshot : cards.get(row.id)) };
    row.card.workshop = [row.card.workshop, row.workshop, row.id].find(validWorkshop);
    row.term = [row.title, row.filename, row.id, row.workshop, row.card.workshop, row.card.title, row.card.group_id, row.card.group_title, row.card.author_name, ...(row.card.campaigns || [])].filter(Boolean).join(" ").toLowerCase();
    if (row.card.title) row.title = row.card.title;
  }
  return rows.sort((a, b) => {
    if (a.priority !== b.priority && Math.min(a.priority, b.priority) < 7) return a.priority - b.priority;
    if (a.priority === 3) return 0;
    return collator.compare(a.title || a.filename, b.title || b.filename) || collator.compare(a.filename, b.filename);
  });
}

export function createInstalledMaps(element, button, actions) {
  const view = element("section", "safehouse-installed");
  view.hidden = true;
  const header = element("div", "safehouse-installed-header");
  const filters = element("nav", "safehouse-map-filters");
  filters.setAttribute("aria-label", "筛选地图状态");
  const search = element("input", "form-input");
  search.type = "search";
  search.placeholder = "搜索地图、文件名或 ID";
  search.setAttribute("aria-label", "搜索服务器地图");
  const list = element("ul", "safehouse-installed-list");
  list.setAttribute("aria-label", "地图文件");
  const searchBox = element("label", "safehouse-map-search");
  searchBox.append(actions.icon("search"), search);
  const expanded = new Map();
  const toggleAll = button("全部展开", () => {
    const open = toggleAll.dataset.open !== "true";
    for (const entry of campaigns) expanded.set(entry.key, open);
    filter();
  });
  header.append(filters, toggleAll);
  view.append(header, list);
  const progress = createMapProgress(element, button, actions.transfer, actions.cancel);
  const covers = createMapCovers(element, actions);
  const play = createPlayLabels(element);
  let campaigns = [];
  let files = [];
  let selected = "all";
  let busy = false;
  let readOnly = false;
  let buttons = [];
  let scroll = 0;
  let context = "";
  let filtered = false;

  // Preserve the first visible campaign, not just a pixel offset, when a
  // completed check moves problem rows to the front or progress adds lines.
  function anchor() {
    if (!list.scrollTop || !list.getBoundingClientRect) return;
    const top = list.getBoundingClientRect().top;
    for (const row of list.children) {
      const rect = row.getBoundingClientRect();
      if (rect.bottom > top) return { key: row.dataset.anchor, offset: rect.top - top };
    }
  }
  function restore(point) {
    if (!point?.key) return;
    const row = Array.from(list.children).find(node => node.dataset.anchor === point.key);
    if (row) list.scrollTop += row.getBoundingClientRect().top - list.getBoundingClientRect().top - point.offset;
  }

  function filter(reset = false, countsOnly = false) {
    if (!reset && list.children.length) scroll = list.scrollTop || 0;
    const term = search.value.trim().toLowerCase();
    const matches = files.filter(file => file.term.includes(term));
    const belongs = (file, key) => key === "all" || file.group === key ||
      (key === "attention" && ["missing", "removed", "mismatch"].includes(file.group));
    filters.replaceChildren();
    for (const [key, title] of groups) {
      const count = matches.filter(file => belongs(file, key)).length;
      if (key === "attention" && count === matches.length && key !== selected) continue;
      if (!count && key !== "all" && key !== selected) continue;
      const tab = button(`${title} ${count}`, () => { selected = key; filter(true); });
      tab.setAttribute("aria-pressed", String(selected === key));
      filters.append(tab);
    }
    if (countsOnly) return;
    const visible = matches.filter(file => belongs(file, selected));
    const narrowed = visible.length < files.length;
    if (narrowed !== filtered) {
      filtered = narrowed;
      actions.onFilterChange(filtered);
    }
    const visibleSet = new Set(visible);
    const cards = [];
    let opened = false;
    let multi = false;
    for (const campaign of campaigns) {
      const matched = campaign.files.filter(f => visibleSet.has(f));
      if (!matched.length) continue;
      if (!campaign.node) { cards.push(matched[0].node); continue; }
      multi = true;
      const open = expanded.get(campaign.key) ?? (narrowed || campaign.priority < 6);
      campaign.parts.hidden = !open;
      campaign.arrow.setAttribute("aria-expanded", String(open));
      campaign.arrow.setAttribute("aria-label", `${open ? "收起" : "展开"}${campaign.name}`);
      campaign.parts.replaceChildren(...matched.map(file => file.node));
      campaign.node.dataset.open = String(open);
      campaign.expand.textContent = open ? "收起分卷" : "查看分卷";
      const showAction = campaign.action && campaign.targets.every(file => visibleSet.has(file));
      campaign.expand.hidden = Boolean(showAction);
      if (campaign.action) campaign.action.hidden = !showAction;
      opened ||= open;
      cards.push(campaign.node);
    }
    toggleAll.hidden = !multi;
    toggleAll.dataset.open = String(opened);
    toggleAll.textContent = opened ? "全部收起" : "全部展开";
    list.replaceChildren(...cards);
    if (!visible.length) list.append(element("li", "safehouse-installed-empty", "没有符合条件的地图文件"));
    list.scrollTop = reset ? 0 : scroll;
  }

  function artwork(row, file) {
    row.append(covers.create(file.card, file.retired));
    if (file.card.workshop && actions.openWorkshop) {
      const eye = button("", () => actions.openWorkshop(file.card.workshop));
      eye.append(actions.icon("eye"));
      eye.classList.add("safehouse-detail");
      eye.title = `查看工坊详情 · ${file.title || file.filename}`;
      eye.setAttribute("aria-label", eye.title);
      row.append(eye);
    }
  }

  function createRow(file, part) {
    const row = element("li", "safehouse-installed-row");
    const identity = element("div", "safehouse-file-name");
    const name = file.title || file.filename;
    if (part) {
      const badge = element("span", "safehouse-part-type", part);
      badge.dataset.main = String(part === "地图包");
      identity.append(badge, element("strong", "", file.filename));
      identity.title = [name, file.source].filter(Boolean).join(" · ");
    } else {
      identity.append(element("strong", "", name));
    }
    const details = [];
    if (!part && file.card.role === "shared") details.push("共享资源");
    const author = displayAuthor(file.card.author_name);
    if (!part && author) details.push(author);
    if (!part && file.card.chapter_count > 0) details.push(`${file.card.chapter_count} 关`);
    if (!part && name !== file.filename) details.push(file.filename);
    if (file.id && file.filename.toLowerCase() !== `${file.id}.vpk`.toLowerCase()) details.push(`地图 ID：${file.id}`);
    if (details.length) identity.append(element("small", "", details.join(" · ")));
    if (file.source && (!part || file.verification === "manual")) identity.append(element("small", "", file.source));
    const controls = element("span", "safehouse-map-controls");
    const local = element("span", "safehouse-local");
    local.append(element("span", "safehouse-installed-size", file.size ? formatSyncBytes(file.size) : ""));
    row.append(identity, local, controls);
    if (!part) play.attach(row, file);
    if (part) {
      const number = partNumber(file);
      const total = file.card.part_total;
      row.append(element("span", "safehouse-part-number", number ? `PART ${number}${total >= number ? `/${total}` : ""}` : part === "地图包" ? "主文件" : "分卷"));
    }
    else artwork(row, file);
    if (file.task) {
      progress.attach(row, controls, file.task, local);
      return row;
    }
    const state = file.verification;
    const status = element("span", "safehouse-installed-state", state === "mismatch" && file.sizeMismatch ? "大小不一致" : labels[state] || "本机已有");
    status.dataset.state = state || "present";
    file.status = status;
    local.append(status);
    function action(label, handler, title = label) {
      const node = button(label, () => handler(file));
      node.title = `${title} ${file.filename}`;
      node.setAttribute("aria-label", node.title);
      buttons.push(node);
      if (["mismatch", "missing", "failed"].includes(state)) node.prepend(actions.icon("sync"));
      controls.append(node);
    }
    if (state === "mismatch" && file.repair) action("从服务器下载", actions.repair, "从服务器下载，仅替换");
    else if (state === "mismatch") status.textContent += "，需手动核对";
    else if (state === "missing" || state === "failed") action(state === "failed" ? "重试" : "下载", actions.download);
    else if (state === "removed" || state === "kept") action("保留", actions.protect, "加入本机保护名单");
    else if (file.protection === "filename") action("取消保护", actions.unprotect);
    else if (file.protection === "local") action("管理保护", actions.manage);
    return row;
  }

  function buildCampaigns() {
    const grouped = new Map();
    const mains = new Set(files.filter(f => !f.retired && f.card.role === "main" && f.id === f.card.group_id).map(f => f.id));
    for (const file of files) {
      const { group_id, role } = file.card;
      const member = role === "main" ? file.id === group_id : role === "dependency" && file.id !== group_id;
      // A removed dependency can be the only remaining local file. Never
      // attach it to a live download group, even when the main ID is reused.
      let key = file;
      if (member && group_id) {
        if (file.retired && file.card.group_size > 1) key = `removed:${group_id}`;
        if (!file.retired && mains.has(group_id)) key = `active:${group_id}`;
      }
      if (!grouped.has(key)) grouped.set(key, { key, files: [], priority: file.priority });
      grouped.get(key).files.push(file);
    }
    for (const campaign of grouped.values()) {
      const members = campaign.files;
      const first = members[0];
      const retired = first.retired;
      if (campaign.key === first || (!retired && members.length === 1)) {
        first.node = createRow(first);
        first.node.dataset.anchor = `${retired ? "removed" : "map"}:${first.id}`;
        continue;
      }
      const main = members.find(f => f.card.role === "main");
      const original = main?.card || first.card;
      campaign.name = retired ? original.group_title || main?.title || original.group_id : main.card.campaigns?.[0] || main.title || main.filename;
      const header = element("div", "safehouse-campaign-head");
      const toggle = () => {
        expanded.set(campaign.key, campaign.node.dataset.open !== "true");
        filter();
      };
      const arrow = button("", toggle);
      arrow.classList.add("safehouse-fold");
      arrow.append(actions.icon("expand"));
      const copy = element("div", "safehouse-file-name");
      const total = retired ? Math.max(...members.map(f => f.card.group_size)) : members.length;
      const whole = retired && main && members.length === total && new Set(members.map(f => f.id)).size === total;
      const disposition = readOnly ? "暂不可清理" : first.verification === "kept" ? "本次保留" : "待清理";
      const summary = retired ? `删除前共 ${total} 个文件 · 本机${disposition} ${members.length} 个` : [displayAuthor(main.card.author_name),
        main.card.chapter_count > 0 && `${main.card.chapter_count} 关`, `1 个地图包 · ${members.length - 1} 个依赖包`].filter(Boolean).join(" · ");
      copy.append(element("strong", "", campaign.name));
      copy.append(element("small", "", summary));
      const state = element("span", "safehouse-installed-state");
      campaign.state = state;
      if (retired) {
        state.dataset.state = first.verification;
        state.textContent = `${whole ? "整组移除" : "部分移除"} ${members.length}/${total}`;
      } else updateCampaignState(campaign);
      const size = members.every(f => f.size > 0) ? formatSyncBytes(members.reduce((n, f) => n + f.size, 0)) : "";
      const local = element("span", "safehouse-local");
      local.append(element("span", "safehouse-installed-size", size), state);
      header.append(arrow, copy, local);
      if (!retired) play.attach(header, main);
      if (retired) {
        const workshop = [original.group_workshop_id, main?.card.workshop, original.group_id].find(validWorkshop);
        artwork(header, { retired: true, card: { workshop }, title: campaign.name });
      } else artwork(header, main);
      const expand = button("查看分卷", toggle);
      expand.classList.add("safehouse-view-parts");
      header.append(expand);
      campaign.node = element("li", "safehouse-campaign");
      campaign.node.dataset.anchor = campaign.key;
      campaign.parts = element("ul", "safehouse-parts");
      campaign.arrow = arrow;
      campaign.expand = expand;
      members.sort((a, b) => Number(b === main) - Number(a === main) || partNumber(a) - partNumber(b) || collator.compare(a.filename, b.filename));
      const missing = members.filter(f => f.group === "missing");
      const targets = missing.length ? missing : members.filter(f => f.repair);
      if (!retired && !readOnly && (targets.length === 1 || (missing.length > 1 && !members.some(f => f.card.display_only)))) {
        const target = targets[0];
        const action = targets.length > 1
          ? button(`补齐本组 ${targets.length}`, () => actions.downloadGroup(main.id, targets))
          : button(target.repair ? "从服务器下载" : target.verification === "failed" ? "重试" : "补齐分卷",
            () => target.repair ? actions.repair(target) : actions.download(target), target.repair);
        action.title = `仅处理 ${targets.map(f => f.filename).join("、")}`;
        action.prepend(actions.icon("sync"));
        action.classList.add("safehouse-part-action");
        header.append(action);
        buttons.push(action);
        campaign.action = action;
        campaign.targets = targets;
      }
      campaign.node.append(header, campaign.parts);
      for (const file of members) {
        file.node = createRow(file, file === main ? "地图包" : "依赖包");
        file.term += ` ${campaign.name.toLowerCase()}`;
      }
    }
    return [...grouped.values()];
  }
  function updateCampaignState({ files, state }) {
    const first = files.find(f => f.verification === "checking") ||
      files.reduce((a, b) => a.priority <= b.priority ? a : b);
    const count = files.filter(f => f.verification === first.verification).length;
    const label = first.task ? "进行中" : labels[first.verification] || "本机已有";
    state.dataset.state = first.verification || "present";
    state.textContent = `${label} ${count}/${files.length}`;
  }
  function paintVerification(file, state) {
    file.verification = state;
    [file.priority, file.group] = statusGroups[state] || [8, "normal"];
    file.status.dataset.state = state || "present";
    file.status.textContent = labels[state] || "本机已有";
  }
  function updateVerification(id, state) {
    const file = files.find(f => !f.retired && f.id === id);
    if (!file?.status) return;
    const previous = file.group;
    paintVerification(file, state);
    const campaign = campaigns.find(c => c.files.includes(file));
    if (campaign?.state) updateCampaignState(campaign);
    // Keep rows and covers mounted while checks finish; sort only with the final plan.
    if (previous !== file.group) filter(false, true);
  }
  search.addEventListener("input", () => filter(true));
  function draw() {
    progress.clear();
    covers.clear();
    buttons = [];
    campaigns = buildCampaigns();
    setBusy(busy);
    filter();
  }
  function render(plan, cleanup, locked = "") {
    const next = plan && `${plan.server}\n${plan.directory}`;
    const sameContext = next && next === context && !locked && !readOnly;
    const point = sameContext && anchor();
    const rows = plan ? mapRows(plan, cleanup, locked) : [];
    if (sameContext && !plan.id && files.length) {
      // A recheck temporarily turns even mismatches into pending rows. Do not
      // move them down and then back to the top as each hash is resolved.
      const key = row => `${row.retired ? "removed" : "map"}:${row.id}`;
      const order = new Map(files.map((row, i) => [key(row), i]));
      rows.sort((a, b) => (order.get(key(a)) ?? files.length) - (order.get(key(b)) ?? files.length));
    }
    // When only the verification changes there is no reason to detach images,
    // controls, or an expanded group's rows. Actionable changes require a redraw.
    const plain = row => !row.task && !row.retired && !row.protection &&
      [undefined, "", "catalog", "pending_check", "checking", "verified", "unavailable", "last_verified"].includes(row.verification);
    const identity = row => {
      const card = row.card;
      return JSON.stringify([row.id, row.title, row.filename, row.size, card.workshop, card.group_id, card.role,
        card.part, card.part_total, card.author_name, card.chapter_count, card.campaigns, card.artwork, card.display_only, card.cover, card.thumbnail]);
    };
    if (sameContext && files.length && rows.length === files.length && rows.every((row, i) =>
      plain(row) && plain(files[i]) && identity(row) === identity(files[i]))) {
      rows.forEach((row, i) => paintVerification(files[i], row.verification));
      for (const campaign of campaigns) if (campaign.state) updateCampaignState(campaign);
      filter(false, selected === "all");
      restore(point);
      return;
    }
    if (next && next !== context) {
      list.replaceChildren();
      context = next;
      expanded.clear();
      selected = "all";
      search.value = "";
      scroll = 0;
    }
    readOnly = Boolean(locked);
    if (readOnly) {
      list.replaceChildren();
      selected = "all";
      search.value = "";
      scroll = 0;
    }
    files = rows;
    play.reset(plan?.server);
    view.hidden = !files.length;
    draw();
    restore(point);
  }
  function setBusy(value) {
    busy = value;
    for (const action of buttons) action.disabled = busy || readOnly;
    progress.setBusy(busy || readOnly);
  }
  function updatePlay(...args) {
    const point = anchor();
    play.update(...args);
    restore(point);
  }
  return { view, searchBox, render, setBusy, updateVerification, update: progress.update, updatePlay };
}
