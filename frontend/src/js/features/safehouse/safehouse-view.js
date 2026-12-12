import { COMMUNITY_SERVER_PRESETS, formatSyncBytes, normalizeSyncSource } from "./presets.js";
import { createSyncProtectionPanel } from "./sync-protection.js";
import { createMapProgress, transferSummary } from "./sync-progress.js";
import { createInstalledMaps } from "./installed-maps.js";

const COMMUNITY_GUIDE_PAGE = "https://l4d2.fastbot.top/server-guide";
const COMMUNITY_MAP_WEBSITE = "https://l4d2.fastbot.top/";
const mountedViews = new WeakMap();

function element(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

const ICON_PATHS = {
  home: ["m3 10 9-7 9 7", "M5 9v11h14V9", "M9 20v-7h6v7"],
  server: ["M4 4h16v6H4z", "M4 14h16v6H4z", "M8 7h.01", "M8 17h.01"],
  refresh: ["M20 7v5h-5", "M4 17v-5h5", "M6.1 8a7 7 0 0 1 11.6-2L20 8", "M4 16l2.3 2A7 7 0 0 0 18 16"],
  external: ["M15 3h6v6", "m21 3-9 9", "M10 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-5"],
  arrow: ["M4 12h16", "m14 6 6 6-6 6"],
  sync: ["M12 3v12", "m7 10 5 5 5-5", "M4 16v5h16v-5"],
  folder: ["M3 7V5h6l2 2h10v13H3z"],
  restore: ["M3 5v6h6", "M3 11a9 9 0 1 1 2.5 8", "M12 7v5l3 2"],
  trash: ["M3 6h18", "M9 6V3h6v3", "M5 6l1 15h12l1-15", "M10 10v7", "M14 10v7"],
  shield: ["m12 3 8 3v6c0 5-8 9-8 9s-8-4-8-9V6z", "m8 12 3 3 5-6"],
};

function icon(name) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  node.setAttribute("viewBox", "0 0 24 24");
  node.setAttribute("fill", "none");
  node.setAttribute("stroke", "currentColor");
  node.setAttribute("stroke-width", "1.7");
  node.setAttribute("stroke-linecap", "round");
  node.setAttribute("stroke-linejoin", "round");
  node.setAttribute("aria-hidden", "true");
  node.setAttribute("class", "safehouse-icon");
  for (const d of ICON_PATHS[name] || []) {
    const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
    path.setAttribute("d", d);
    node.appendChild(path);
  }
  return node;
}

function withIcon(node, name) {
  node.prepend(icon(name));
  return node;
}

function button(text, action, primary = false) {
  const node = element("button", primary ? "btn btn-primary" : "btn btn-secondary", text);
  node.type = "button";
  node.addEventListener("click", action);
  return node;
}

function showList(container, title, entries, describe, open = false) {
  if (!entries.length) return;
  const group = element("details", "community-sync-list");
  group.open = open;
  const summary = element("summary", "", `${title}（${entries.length}）`);
  const list = element("ul");
  for (const item of entries) list.appendChild(element("li", "", describe(item)));
  group.append(summary, list);
  container.appendChild(group);
}

function statusPayload(value) {
  if (typeof value === "string") return JSON.parse(value);
  return value;
}

function isVisible(view) {
  return view.closest(".page-view")?.classList.contains("active") && !document.hidden;
}

function createCommunityView(parent, services) {
  const {
    ConnectToServer, GetCommunityServerStatuses, GetRootDirectory,
    PreviewServerMapSync, StartServerMapSync, RestoreServerMapSyncTrashAll, RestoreServerMapSyncTrashEntry,
    PreviewServerMapSyncTrash, ClearServerMapSyncTrash, showConfirmModal,
    getConfig, saveConfig, BrowserOpenURL,
  } = services;
  const view = element("section", "community-sync-view");
  const heading = element("header", "safehouse-page-header");
  const brand = element("div", "safehouse-brand");
  const brandMark = element("div", "safehouse-brand-mark");
  brandMark.appendChild(icon("home"));
  brand.append(brandMark, element("h2", "", "麻衣安全屋"));
  const statusActions = element("div", "community-sync-actions safehouse-header-actions");
  const refresh = withIcon(button("刷新状态", () => refreshStatuses()), "refresh");
  statusActions.append(refresh, withIcon(button("服务器说明", () => BrowserOpenURL(COMMUNITY_GUIDE_PAGE)), "external"));
  heading.append(brand, statusActions);
  const cards = element("div", "community-server-cards");
  const statusViews = new Map();
  for (const preset of COMMUNITY_SERVER_PRESETS) {
    const card = element("article", "community-server-card");
    const cardHeading = element("div", "community-server-heading");
    const identity = element("div", "community-server-identity");
    const serverMark = element("div", "community-server-symbol");
    serverMark.appendChild(icon("server"));
    const serverCopy = element("div", "community-server-copy");
    serverCopy.append(element("strong", "", preset.name));
    card.title = preset.address;
    identity.append(serverMark, serverCopy);
    const state = element("span", "community-server-state", "等待查询");
    const body = element("div", "community-server-body");
    const map = element("div", "community-server-map", "等待查询地图");
    body.append(map);
    const footer = element("div", "community-server-footer");
    const address = element("div", "community-server-address");
    const info = element("div", "community-server-info", "");
    address.append(element("span", "community-server-mode", preset.mode), info);
    const connect = button("加入服务器", async () => {
      connect.disabled = true;
      try { await ConnectToServer(preset.address); }
      catch (error) { info.textContent = `连接失败：${String(error?.message || error)}`; }
      finally { connect.disabled = false; }
    });
    withIcon(connect, "arrow");
    cardHeading.append(identity, state);
    footer.append(address, connect);
    card.append(cardHeading, body, footer);
    statusViews.set(preset.id, { state, map, info, card });
    cards.appendChild(card);
  }
  view.append(heading, cards);

  const sync = element("section", "community-map-sync");
  const syncHeading = element("div", "safehouse-section-heading");
  const syncMark = element("div", "safehouse-section-mark");
  syncMark.appendChild(icon("sync"));
  const syncCopy = element("div");
  const sourceSummary = element("div", "safehouse-source-summary");
  syncCopy.append(element("h3", "", "服务器地图"), sourceSummary);
  syncHeading.append(syncMark, syncCopy);
  const sourceField = element("div", "safehouse-source-field");
  const sourceRow = element("div", "map-sync-source-row");
  const sourceLabel = element("label", "", "同步来源");
  sourceLabel.htmlFor = "safehouse-sync-source";
  const source = element("input", "form-input community-sync-source");
  source.id = "safehouse-sync-source";
  source.type = "text";
  source.placeholder = "cd.fastbot.top";
  source.autocomplete = "off";
  source.spellcheck = false;
  source.addEventListener("input", () => {
    invalidatePlan();
    preview.disabled = sourceIsDirty();
    message.textContent = preview.disabled ? "请先保存同步来源。" : "请重新检查地图。";
    message.dataset.state = "";
  });
  const settings = button("保存", () => saveSource());
  settings.setAttribute("aria-label", "保存同步来源");
  sourceRow.append(source, settings);
  sourceField.append(sourceLabel, sourceRow);
  const directoryRow = element("div", "safehouse-directory");
  const directory = element("p", "community-sync-directory");
  directoryRow.append(icon("folder"), directory);
  const toolbar = element("div", "safehouse-sync-toolbar");
  const actions = element("div", "community-sync-actions");
  const secondaryActions = element("div", "community-sync-actions safehouse-secondary-actions");
  const preview = withIcon(button("检查地图", () => previewSync()), "refresh");
  preview.classList.add("safehouse-preview-button");
  const apply = button("", () => primaryAction(), true);
  apply.classList.add("safehouse-apply");
  apply.disabled = true;
  const restore = withIcon(button("全部恢复", () => restoreSync()), "restore");
  const emptyTrash = withIcon(button("清空回收站", () => clearTrash()), "trash");
  emptyTrash.classList.add("safehouse-empty-trash");
  actions.append(preview, apply);
  secondaryActions.append(restore, emptyTrash);
  const headline = element("div", "safehouse-sync-headline");
  toolbar.append(headline, actions);
  const cleanupLabel = element("label", "community-sync-checkbox");
  const cleanup = element("input");
  cleanup.type = "checkbox";
  cleanup.checked = true;
  cleanupLabel.append(cleanup, element("span", "", "清理服务器已删除的旧图（可恢复）"));
  const cleanupOptions = element("div", "safehouse-cleanup-options");
  const serverDownloadLabel = element("label", "community-sync-checkbox");
  const serverDownload = element("input");
  serverDownload.type = "checkbox";
  serverDownload.checked = false;
  serverDownload.id = "safehouse-server-download";
  serverDownloadLabel.append(serverDownload, element("span", "", "下载来源仅用服务器（跳过 Steam 工坊）"));
  const verifyLabel = element("label", "community-sync-checkbox");
  const verifyMaps = element("input");
  verifyMaps.type = "checkbox";
  verifyMaps.checked = true;
  verifyMaps.id = "safehouse-verify-maps";
  verifyLabel.append(verifyMaps, element("span", "", "检查时校验地图内容（SHA-256，仅成都服）"));
  function invalidateSourcePreview() {
    invalidatePlan();
    message.textContent = "同步选项已更改，请重新检查。";
    message.dataset.state = "";
  }
  serverDownload.addEventListener("change", invalidateSourcePreview);
  verifyMaps.addEventListener("change", invalidateSourcePreview);
  cleanupOptions.append(cleanupLabel, serverDownloadLabel, verifyLabel);
  const message = element("p", "community-sync-message");
  message.setAttribute("role", "status");
  message.setAttribute("aria-live", "polite");
  const lists = element("div", "community-sync-lists");
  const totals = element("div", "safehouse-sync-totals");
  const progress = createMapProgress(element, button, controlTransfer);
  const installed = createInstalledMaps(element, button, repairMap);
  const protection = createSyncProtectionPanel(services, (rules) => {
    services.onProtectionChanged?.(rules);
    invalidatePlan();
    message.textContent = "本机保护白名单已更新，请重新检查地图。";
    message.dataset.state = "success";
  });
  const downloadLink = element("a", "safehouse-map-link", "打开地图下载站");
  downloadLink.href = COMMUNITY_MAP_WEBSITE;
  downloadLink.addEventListener("click", (event) => {
    event.preventDefault();
    BrowserOpenURL(COMMUNITY_MAP_WEBSITE);
  });
  const syncHeader = element("header", "safehouse-sync-header");
  const settingsPanel = element("div", "safehouse-sync-settings");
  settingsPanel.hidden = true;
  settingsPanel.id = "safehouse-options";
  const options = button("同步选项", () => {
    settingsPanel.hidden = !settingsPanel.hidden;
    options.setAttribute("aria-expanded", String(!settingsPanel.hidden));
  });
  options.setAttribute("aria-controls", settingsPanel.id);
  options.setAttribute("aria-expanded", "false");
  const tools = element("div", "community-sync-actions");
  tools.append(options);
  syncHeader.append(syncHeading, tools);
  settingsPanel.append(sourceField, directoryRow, cleanupOptions, downloadLink);
  const previewPanel = element("div", "safehouse-sync-preview");
  const changes = element("section", "safehouse-preview-pane");
  changes.append(toolbar, totals, progress.list, lists, installed.view);
  const recycle = element("section", "safehouse-preview-pane");
  const trashList = element("ul", "safehouse-trash-list");
  const trashSummary = element("p", "safehouse-trash-summary");
  const trashFilter = element("input", "form-input safehouse-trash-search");
  trashFilter.type = "search";
  trashFilter.placeholder = "搜索地图名称或文件名";
  trashFilter.setAttribute("aria-label", "搜索回收站");
  trashFilter.addEventListener("input", () => renderTrash());
  const trashToolbar = element("div", "safehouse-trash-toolbar");
  const refreshTrash = withIcon(button("刷新", () => loadTrash(true)), "refresh");
  refreshTrash.setAttribute("aria-label", "刷新回收站");
  const trashControls = element("div", "community-sync-actions");
  trashControls.append(refreshTrash, secondaryActions);
  trashToolbar.append(trashFilter, trashControls);
  recycle.append(trashToolbar, trashSummary, trashList);
  const tabs = element("nav", "safehouse-preview-tabs");
  tabs.setAttribute("aria-label", "地图同步预览");
  const tabEntries = [
    [withIcon(button("同步概览", () => activateTab(0)), "sync"), changes],
    [withIcon(button("保护名单", () => activateTab(1)), "shield"), protection.panel],
    [withIcon(button("回收站", () => activateTab(2)), "trash"), recycle],
  ];
  for (const [index, [tab, panel]] of tabEntries.entries()) {
    panel.id = "safehouse-preview-" + index;
    panel.hidden = index !== 0;
    tab.setAttribute("aria-controls", panel.id);
    tab.setAttribute("aria-pressed", String(index === 0));
    tabs.append(tab);
  }
  previewPanel.append(tabs, message, changes, protection.panel, recycle);
  const workspace = element("div", "safehouse-sync-workspace");
  workspace.append(settingsPanel, previewPanel);
  sync.append(syncHeader, workspace);
  view.appendChild(sync);
  parent.prepend(view);

  let currentPlan = null;
  let currentTrash = null;
  let trashRequest = 0;
  let trashLoading = false;
  let activeTab = 0;
  let busy = false;
  let statusBusy = false;
  let requestSequence = 0;
  let lastStatusAt = 0;
  let planSequence = 0;
  let contextSequence = 0;
  let refreshTimer;
  let pendingCheck = false;
  let transferBusy = false;
  let primaryMode = "sync";
  updateApplyButton();
  renderTrash();

  function sourceIsDirty() {
    return source.value.trim() !== (getConfig().mapSyncServer || "cd.fastbot.top");
  }

  function setBusy(value) {
    busy = value;
    preview.disabled = value || sourceIsDirty();
    renderTrash();
    settings.disabled = value;
    source.disabled = value;
    cleanup.disabled = value || Boolean(currentPlan?.allowlist_enabled);
    serverDownload.disabled = value;
    verifyMaps.disabled = value || !supportsVerification();
    installed.setBusy(value);
    updateApplyButton();
    if (!value && pendingCheck) scheduleCheck();
  }

  function updateApplyButton() {
    const active = currentPlan?.in_progress || [];
    const missing = currentPlan?.missing?.length || 0;
    const replacements = currentPlan?.replacements?.length || 0;
    const oldCount = cleanup.checked && !currentPlan?.allowlist_enabled ? currentPlan?.cleanup?.length || 0 : 0;
    const failed = currentPlan?.failed_ids?.length || 0;
    let label = "";
    primaryMode = "sync";
    if (replacements) label = oldCount ? "下载、替换并清理旧图" : "下载并替换";
    else if (oldCount) label = missing ? "下载并清理旧图" : "清理旧图";
    else if (missing) label = `${failed === missing ? "重试下载" : "下载"} ${missing} 个文件`;
    else if (active.length === 1 && active[0].status === "paused") primaryMode = "resume";
    if (primaryMode === "resume") label = "继续下载";
    apply.textContent = label;
    apply.hidden = !label;
    apply.disabled = busy || !label || transferBusy;
    preview.textContent = currentPlan ? "重新检查" : "检查地图";
    withIcon(preview, "refresh");
    if (currentPlan) {
      const files = currentPlan.installed || [];
      const manual = files.filter(file => file.verification === "mismatch").length;
      const previous = files.filter(file => file.verification === "last_mismatch").length;
      const checking = files.filter(file => file.verification === "checking").length;
      const summary = [
        missing && `待下载 ${missing}`, oldCount && `待清理 ${oldCount}`,
        transferSummary(active), checking && `正在校验 ${checking}`,
        manual && `校验不一致，需手动核对 ${manual}`,
        previous && `上次校验不一致 ${previous}`,
      ].filter(Boolean).join(" · ");
      headline.textContent = summary || (
        currentPlan.unresolved?.length || currentPlan.protected_cleanup?.length ? "部分文件已跳过" :
        files.some(file => file.verification === "unavailable") ? "本机已有，部分文件暂无法校验" :
        currentPlan.cleanup?.length ? "已保留本机旧图" :
        !currentPlan.present ? "服务器地图清单为空" :
        files.length && files.every(file => file.verification === "verified") ? "地图校验通过" : "地图文件已齐全");
    }
  }

  function primaryAction() {
    if (primaryMode === "resume") return controlTransfer(currentPlan.in_progress[0].id, true);
    return applySync();
  }

  async function controlTransfer(id, resume, confirmed = false) {
    const task = currentPlan?.in_progress?.find(item => item.id === id);
    if (transferBusy || !task || (resume ? task.status !== "paused" : !["pending", "selecting_ip", "downloading"].includes(task.status))) return;
    transferBusy = true;
    progress.setBusy(true);
    updateApplyButton();
    try {
      if (resume) await services.ResumeDownloadTask(id);
      else if (confirmed) await services.ConfirmPauseDownloadTask(id);
      else await services.PauseDownloadTask(id);
    } catch (error) {
      if (!confirmed && String(error).includes("DOWNLOAD_PAUSE_CONFIRMATION_REQUIRED")) {
        const warning = String(error).includes("DOWNLOAD_PAUSE_CONFIRMATION_REQUIRED_KNOWN")
          ? "服务器未提供可靠的文件标识，暂停将清空已下载进度，继续时需重新下载。"
          : "此文件暂时无法确认是否支持续传，暂停可能丢失已下载进度。";
        showConfirmModal("确认暂停下载？", warning, () => controlTransfer(id, false, true));
      } else fail(error);
    } finally { transferBusy = false; progress.setBusy(false); updateApplyButton(); }
  }
  cleanup.addEventListener("change", updateApplyButton);

  async function activateTab(index) {
    activeTab = index;
    updateApplyButton();
    for (const [i, [tab, panel]] of tabEntries.entries()) {
      panel.hidden = i !== index;
      tab.setAttribute("aria-pressed", String(i === index));
    }
    message.hidden = index === 1 && !busy;
    if (index === 0 && isVisible(view)) await autoCheck();
    if (index === 1) await protection.refresh();
    if (index === 2) await loadTrash();
  }

  function invalidatePlan() {
    planSequence++;
    if (currentPlan) {
      message.textContent = "预览已失效，请重新检查地图。";
      message.dataset.state = "";
    }
    currentPlan = null;
    headline.textContent = "";
    progress.render([]);
    installed.render(null);
    updateApplyButton();
    apply.disabled = true;
    cleanup.disabled = busy;
    totals.replaceChildren();
    lists.replaceChildren();
  }

  function fail(error) {
    message.textContent = String(error?.message || error || "操作失败，请稍后重试");
    message.dataset.state = "error";
  }

  async function saveSource() {
    if (busy) return;
    const previous = getConfig().mapSyncServer || "cd.fastbot.top";
    invalidatePlan();
    setBusy(true);
    try {
      const server = normalizeSyncSource(source.value);
      await saveConfig({ mapSyncServer: server });
      source.value = server;
      source.dataset.source = server;
      updateSource(server);
      message.textContent = "同步来源已保存，请重新检查地图。";
      message.dataset.state = "success";
      pendingCheck = true;
    } catch (error) {
      try { await saveConfig({ mapSyncServer: previous }); } catch { /* Keep the original error. */ }
      fail(error);
    } finally { setBusy(false); }
  }

  function supportsVerification() {
    return source.dataset.source === "cd.fastbot.top";
  }

  function updateSource(server) {
    verifyMaps.disabled = busy || !supportsVerification();
    const preset = COMMUNITY_SERVER_PRESETS.find(item => item.address === server);
    sourceSummary.textContent = preset ? `${preset.name} · ${server}` : server;
    for (const [id, output] of statusViews) output.card.dataset.syncSource = String(preset?.id === id);
  }

  function updateDirectory(root) {
    directory.title = root || "";
    const parts = root?.split(/[\\/]/) || [];
    directory.textContent = root ? `本机目录：${parts.length > 3 ? "… / " + parts.slice(-3).join(" / ") : root}` : "本机目录：尚未选择 addons 目录";
  }

  async function updateContext(check = false) {
    const generation = ++contextSequence;
    const original = planSequence;
    const configured = getConfig().mapSyncServer || "cd.fastbot.top";
    if (source.dataset.source !== configured) {
      source.dataset.source = configured;
      source.value = configured;
      updateSource(configured);
      invalidatePlan();
    }
    try {
      const root = await GetRootDirectory();
      if (generation !== contextSequence) return;
      if (directory.dataset.directory !== root) {
        directory.dataset.directory = root;
        updateDirectory(root);
        invalidatePlan();
        currentTrash = null;
        if (activeTab === 2) await loadTrash(true);
      }
      if (check || original !== planSequence) await autoCheck();
    } catch (error) {
      if (generation !== contextSequence) return;
      directory.dataset.directory = "";
      directory.textContent = `本机目录读取失败：${String(error?.message || error)}`;
      invalidatePlan();
    }
  }

  async function refreshStatuses() {
    if (statusBusy) return;
    statusBusy = true;
    refresh.disabled = true;
    const sequence = ++requestSequence;
    try {
      const data = statusPayload(await GetCommunityServerStatuses());
      if (!Array.isArray(data?.servers)) throw new Error("服务器状态数据无效");
      if (sequence !== requestSequence) return;
      for (const preset of COMMUNITY_SERVER_PRESETS) {
        const output = statusViews.get(preset.id);
        const server = data.servers.find((item) => item.id === preset.id);
        const available = server?.online === true;
        if (available) {
          output.state.replaceChildren(element("span", "", "在线"), element("strong", "community-server-count", `${Number(server.players) || 0}/${Number(server.max_players) || 0}`));
        } else {
          output.state.textContent = "暂不可用";
        }
        output.state.dataset.state = available ? "online" : "offline";
        output.map.title = server?.server_name || "";
        const chapter = server?.chapter && server?.chapter_count ? ` ${server.chapter}/${server.chapter_count}` : "";
        const title = server?.map_title || server?.map || "未知地图";
        const parts = title.match(/^(.+?)\s+[（(]([^（）()]+)[)）]$/);
        output.map.textContent = available ? `${parts?.[1] || title}${chapter}` : "暂无地图信息";
        if (available && parts) output.map.append(element("small", "", parts[2]));
        const ping = Number(server?.ping_ms);
        output.info.textContent = available ? (ping > 0 ? `${ping} ms` : "延迟未知") : "可尝试直接连接";
        output.info.dataset.ping = !available || !(ping > 0) ? "" : ping < 80 ? "fast" : ping < 160 ? "medium" : "slow";
      }
      lastStatusAt = Date.now();
    } catch (error) {
      for (const preset of COMMUNITY_SERVER_PRESETS) {
        const output = statusViews.get(preset.id);
        output.state.textContent = "状态查询失败";
        output.state.dataset.state = "error";
        output.map.title = "";
        output.map.textContent = "暂无地图信息";
        output.info.textContent = String(error?.message || error);
      }
    } finally {
      statusBusy = false;
      refresh.disabled = false;
    }
  }

  function scheduleCheck() {
    clearTimeout(refreshTimer);
    pendingCheck = busy;
    if (!busy && isVisible(view) && activeTab === 0) refreshTimer = setTimeout(autoCheck, 300);
  }

  async function autoCheck() {
    if (!view.isConnected || !isVisible(view) || activeTab !== 0 || sourceIsDirty() || !directory.dataset.directory) return;
    if (busy) { pendingCheck = true; return; }
    await previewSync(true);
  }

  async function previewSync(passive = false) {
    if (busy) return;
    if (sourceIsDirty()) {
      message.textContent = "请先保存同步来源，再检查地图。";
      return;
    }
    clearTimeout(refreshTimer);
    pendingCheck = false;
    if (!passive) invalidatePlan();
    const sequence = planSequence;
    setBusy(true);
    const verify = verifyMaps.checked && supportsVerification();
    if (!currentPlan) headline.textContent = verify ? "正在校验本机地图 SHA-256…" : "正在检查地图…";
    if (!passive || message.dataset.state !== "result") message.textContent = "";
    try {
      const plan = passive ? await services.CheckServerMapSync(serverDownload.checked, verify) : await PreviewServerMapSync(serverDownload.checked, verify);
      if (sequence !== planSequence) return;
      if (!plan?.id) throw new Error("未获得有效的同步预览");
      currentPlan = plan;
      updateDirectory(plan.directory);
      totals.replaceChildren();
      lists.replaceChildren();
      progress.render(plan.in_progress || []);
      progress.setBusy(transferBusy);
      installed.render(plan);
      const cleanupItems = Array.isArray(plan.cleanup) ? plan.cleanup : [];
      const unresolved = [...(plan.unresolved ?? []), ...(plan.protected_cleanup ?? [])];
      const replacements = Array.isArray(plan.replacements) ? plan.replacements : [];
      const counts = [
        ["待替换", replacements.length],
        ["跳过或手动处理", unresolved.length],
      ];
      for (const [label, value] of counts) {
        if (value) totals.append(element("span", "", `${label} ${value}`));
      }
      if (plan.bytes > 0) totals.append(element("span", "", `需下载 ${formatSyncBytes(plan.bytes)}`));
      if (plan.allowlist_enabled) totals.append(element("span", "", "服务器已启用同步白名单，仅补图并保留本机文件。"));
      if (message.dataset.state === "result" && !plan.in_progress?.length && !message.textContent.includes("已隔离") && !message.textContent.includes("问题：")) message.textContent = "";
      showList(lists, "待清理（可恢复）", cleanupItems, (item) => `${item.title || "名称未知"} · ${item.name} · ${formatSyncBytes(item.size)}`);
      showList(lists, "已跳过或需手动处理", unresolved, (item) => {
        const label = item.title && item.id ? `${item.title} · ${item.id}` : item.title || item.id;
        return item.source_problem ? `${label} · ${item.source_problem}` : label;
      });
    } catch (error) {
      if (sequence === planSequence) { invalidatePlan(); fail(error); }
    }
    finally { setBusy(false); }
  }

  async function applySync() {
    if (busy || !currentPlan) return;
    const id = currentPlan.id;
    const cleanupRequested = cleanup.checked && !currentPlan.allowlist_enabled;
    const missing = Array.isArray(currentPlan.missing) ? currentPlan.missing : [];
    const websiteDownloads = missing.filter((item) => item.download_url);
    const replacements = currentPlan.replacements || [];
    const oldCount = cleanupRequested ? currentPlan.cleanup?.length || 0 : 0;
    if (!currentPlan.requires_confirmation && !replacements.length && !oldCount) {
      await executeSync(id, cleanupRequested, false);
      return;
    }
    showConfirmModal(
      missing.length ? "确认下载地图文件？" : "确认清理旧图？",
      [
        missing.length && `将下载 ${missing.length} 个文件${websiteDownloads.length ? `，其中 ${websiteDownloads.length} 个从网站下载` : ""}。`,
        oldCount || replacements.length ? `先隔离${[oldCount && ` ${oldCount} 个旧图`, replacements.length && ` ${replacements.length} 个待替换文件`].filter(Boolean).join("和")}。` : "",
        replacements.length ? "取消旧图清理也仍会隔离待替换文件。" : "",
        oldCount || replacements.length ? `${missing.length ? "下载失败不会自动还原，" : ""}可从同步回收站恢复。` : "",
        websiteDownloads.length && `手动下载地址 ${COMMUNITY_MAP_WEBSITE}`,
      ].filter(Boolean).join(" "),
      () => executeSync(id, cleanupRequested, true),
    );
  }

  function repairMap(file) {
    if (busy || !currentPlan) return;
    const id = currentPlan.id;
    showConfirmModal("从服务器下载并替换此文件？",
      `仅替换 ${file.title || file.id}（${file.filename}）。先将原文件移入回收站，再从服务器下载。下载失败不会自动还原，可从回收站恢复。手动下载地址 ${COMMUNITY_MAP_WEBSITE}`,
      () => executeSync(id, false, true, file.id));
  }

  async function executeSync(id, cleanupRequested, confirmed, repairID = "") {
    if (busy) return false;
    if (currentPlan?.id !== id) {
      fail("预览已改变，请重新检查地图并确认。");
      return;
    }
    setBusy(true);
    message.hidden = false;
    message.dataset.state = "pending";
    const downloading = Boolean(currentPlan.missing?.length);
    message.textContent = downloading ? "正在核对文件并提交下载任务…" : "正在核对并清理旧图…";
    try {
      const result = repairID ? await services.RepairServerMap(id, repairID, confirmed) : await StartServerMapSync(id, cleanupRequested, confirmed);
      invalidatePlan();
      currentTrash = null;
      const actions = [
        result.quarantined && `已隔离 ${result.quarantined} 个文件，可从回收站恢复`,
        result.queued && `已提交 ${result.queued} 个下载任务`,
        result.already_queued && `${result.already_queued} 项已在队列`,
      ];
      message.textContent = (actions.filter(Boolean).join("；") || "未执行变更") + "。";
      message.dataset.state = "result";
      pendingCheck = true;
      if (Array.isArray(result.errors) && result.errors.length) {
        message.textContent += ` 问题：${result.errors.join("；")}`;
      }
    } catch (error) {
      invalidatePlan();
      fail(error);
    } finally {
      setBusy(false);
      if (activeTab === 2) await loadTrash(true, true);
    }
  }

  function renderTrash() {
    const entries = currentTrash?.entries ?? [];
    const query = trashFilter.value.trim().toLowerCase();
    const filtered = entries.filter(({ title, name }) => title?.toLowerCase().includes(query) || name.toLowerCase().includes(query));
    restore.disabled = busy || trashLoading || !entries.length;
    emptyTrash.disabled = busy || trashLoading || !currentTrash?.batches;
    refreshTrash.disabled = busy || trashLoading;
    trashFilter.disabled = !entries.length;
    trashList.replaceChildren();
    if (trashLoading) {
      trashSummary.textContent = "正在读取回收站…";
      return;
    }
    if (!currentTrash) {
      trashSummary.textContent = "暂无回收站预览";
      return;
    }
    const skipped = currentTrash.skipped ? ` · 已保留 ${currentTrash.skipped} 个异常批次` : "";
    trashSummary.textContent = currentTrash.batches
      ? `${query ? `匹配 ${filtered.length} 条 · ` : ""}${currentTrash.maps || 0} 个 VPK · ${formatSyncBytes(currentTrash.bytes)}${skipped}`
      : currentTrash.skipped ? `没有可安全清理的文件${skipped}` : "回收站为空";
    if (currentTrash.skipped_reasons?.length) {
      const reasons = element("details", "safehouse-trash-skipped");
      reasons.append(element("summary", "", "查看异常批次"), element("p", "", currentTrash.skipped_reasons.join("；")));
      trashList.append(element("li"));
      trashList.children[0].append(reasons);
    }
    for (const item of filtered) {
      const row = element("li", "safehouse-trash-row");
      const copy = element("div", "safehouse-protection-rule");
      const date = item.folder_date ? new Date(item.folder_date).toLocaleString() : item.batch;
      const details = [item.title ? item.name : "", formatSyncBytes(item.size), date].filter(Boolean);
      copy.append(element("strong", "", item.title || item.name), element("span", "", details.join(" · ")));
      const restoreFile = button("恢复", () => restoreSync(item));
      restoreFile.setAttribute("aria-label", `恢复 ${item.name}`);
      restoreFile.disabled = busy;
      row.append(copy, restoreFile);
      trashList.append(row);
    }
  }

  async function loadTrash(force = false, keepMessage = false) {
    if (busy || (trashLoading && !force) || (currentTrash && !force)) return;
    const request = ++trashRequest;
    trashLoading = true;
    renderTrash();
    if (!keepMessage) {
      message.textContent = "";
      message.dataset.state = "";
    }
    try {
      const snapshot = await PreviewServerMapSyncTrash();
      if (request !== trashRequest) return;
      if (!snapshot?.id) throw new Error("未获得有效的回收站预览");
      currentTrash = snapshot;
    } catch (error) {
      if (request !== trashRequest) return;
      currentTrash = null;
      fail(error);
    } finally {
      if (request === trashRequest) {
        trashLoading = false;
        renderTrash();
      }
    }
  }

  async function restoreSync(item) {
    const trash = currentTrash;
    if (busy || !trash?.id || !trash.entries?.length) return;
    setBusy(true);
    try {
      invalidatePlan();
      if (item) {
        await RestoreServerMapSyncTrashEntry(trash.id, item.batch, item.name);
        message.textContent = `已恢复 ${item.name}`;
        message.dataset.state = "success";
      } else {
        const result = await RestoreServerMapSyncTrashAll(trash.id);
        const errors = result.errors ?? [];
        message.textContent = `已恢复 ${result.restored} 张地图${errors.length ? `，${errors.length} 张未恢复：${errors.join("；")}` : ""}`;
        message.dataset.state = errors.length ? "error" : "success";
      }
    } catch (error) { fail(error); }
    finally {
      currentTrash = null;
      setBusy(false);
      await loadTrash(true, true);
    }
  }

  function clearTrash() {
    const trash = currentTrash;
    if (busy || !trash?.batches) return;
    const skipped = trash.skipped ? ` 已保留 ${trash.skipped} 个无法确认内容的目录。` : "";
    const reasons = trash.skipped_reasons?.join("；") || "";
    showConfirmModal(
      "清空地图同步回收站？",
      `将永久删除 ${trash.maps || 0} 个地图 VPK 及关联文件（共 ${trash.files || 0} 个文件，约 ${formatSyncBytes(trash.bytes)}）。范围：${trash.directory}/disabled/server-sync-* 中有有效恢复记录的同步备份。清空后无法恢复，手动禁用的文件不受影响。${skipped}${reasons}`,
      async () => {
        if (busy) return false;
        setBusy(true);
        invalidatePlan();
        try {
          const result = await ClearServerMapSyncTrash(trash.id);
          const errors = result.errors ?? [];
          message.textContent = `已清理 ${result.files || 0} 个文件，释放约 ${formatSyncBytes(result.bytes)}。${skipped}${reasons}${errors.length ? ` 部分文件未清理：${errors.join("；")}` : ""}`;
          message.dataset.state = errors.length || trash.skipped ? "error" : "success";
        } catch (error) {
          fail(error);
        } finally {
          currentTrash = null;
          setBusy(false);
          await loadTrash(true, true);
        }
      },
    );
  }

  const subscriptions = [
    services.EventsOn("task_progress", task => {
      if (progress.update(task)) updateApplyButton();
    }),
    services.EventsOn("task_updated", task => {
      const changed = progress.update(task);
      if (changed) updateApplyButton();
      if (changed === undefined || ["completed", "failed", "cancelled"].includes(task.status)) scheduleCheck();
    }),
    services.EventsOn("tasks_cleared", scheduleCheck),
  ];
  const pageChanged = (event) => {
    if (event.detail?.page !== "safehouse") return;
    const checked = updateContext(true);
    if (activeTab === 1) void protection.refresh();
    if (activeTab === 2) void loadTrash(true, true);
    if (Date.now() - lastStatusAt >= 30000) refreshStatuses();
    return checked;
  };
  const visibilityChanged = () => { if (isVisible(view)) void updateContext(true); };
  document.addEventListener("visibilitychange", visibilityChanged);
  document.addEventListener("app:page-change", pageChanged);
  const interval = setInterval(() => {
    if (!view.isConnected) {
      clearInterval(interval);
      clearTimeout(refreshTimer);
      for (const unsubscribe of subscriptions) unsubscribe();
      document.removeEventListener("visibilitychange", visibilityChanged);
      document.removeEventListener("app:page-change", pageChanged);
      return;
    }
    if (isVisible(view)) {
      if (Date.now() - lastStatusAt >= 30000) refreshStatuses();
      if (!busy) updateContext();
    }
  }, 30000);
  updateContext();
  if (isVisible(view)) refreshStatuses();
  return { view, updateContext, refreshStatuses };
}

export function mountSafehouseView(parent, services) {
  if (!parent) return;
  const existing = mountedViews.get(parent);
  if (existing?.view.isConnected) {
    existing.updateContext();
    return existing;
  }
  const result = createCommunityView(parent, services);
  mountedViews.set(parent, result);
  return result;
}
