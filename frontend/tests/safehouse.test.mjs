import assert from "node:assert/strict";
import test from "node:test";
import { mountSafehouseView } from "../src/js/features/safehouse/safehouse-view.js";
import { playRows } from "../src/js/features/safehouse/play-progress.js";
import { officialCover } from "../src/js/features/safehouse/map-covers.js";

// Small DOM fixture for exercising the page's async actions without Wails.
class Node {
  constructor(tag = "") {
    this.tagName = tag;
    this.children = [];
    this.dataset = {};
    this.listeners = new Map();
    this.className = "";
    this.disabled = false;
    this.value = "";
    this.text = "";
    this.classList = {
      contains: (name) => this.className.split(" ").includes(name),
      add: (name) => { if (!this.classList.contains(name)) this.className += ` ${name}`; },
    };
  }
  get isConnected() { return this.connected || Boolean(this.parent?.isConnected); }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(""); }
  set textContent(text) { this.text = text; this.children = []; }
  append(...nodes) { for (const node of nodes) { node.parent = this; this.children.push(node); } }
  appendChild(node) { this.append(node); return node; }
  prepend(node) { node.parent = this; this.children.unshift(node); }
  replaceChildren(...nodes) { this.children = []; this.text = ""; this.append(...nodes); }
  setAttribute(name, value) { this[name] = value; }
  addEventListener(name, callback) { this.listeners.set(name, [...(this.listeners.get(name) || []), callback]); }
  removeEventListener(name, callback) { this.listeners.set(name, (this.listeners.get(name) || []).filter((item) => item !== callback)); }
  closest(selector) { return this.classList.contains(selector.slice(1)) ? this : this.parent?.closest(selector); }
  async emit(name, event = {}) {
    if (name === "click" && this.disabled) return;
    await Promise.all((this.listeners.get(name) || []).map((callback) => callback(event)));
  }
}

function findAll(node, predicate) {
  return [node, ...node.children.flatMap((child) => findAll(child, predicate))].filter(predicate);
}

async function fixture(t, initialRules = []) {
  const doc = new Node();
  doc.createElement = (tag) => new Node(tag);
  doc.createElementNS = (_namespace, tag) => new Node(tag);
  doc.createTextNode = (text) => { const node = new Node(); node.textContent = text; return node; };
  doc.hidden = false;
  const previousDocument = globalThis.document;
  globalThis.document = doc;
  t.after(() => { globalThis.document = previousDocument; });
  const timer = { callback: null };
  t.mock.method(globalThis, "setInterval", (callback, ms) => { timer.callback = callback; timer.ms = ms; return 1; });
  t.mock.method(globalThis, "clearInterval", () => {});
  const page = new Node("section");
  page.connected = true;
  page.className = "page-view";
  const parent = new Node("div");
  page.append(parent);
  const state = { config: { mapSyncServer: "cd.fastbot.top" }, root: "D:/Game/addons", started: [], previewModes: [], connected: [], statusCalls: 0, cleared: [], confirmation: null };
  let protectedFiles = [...initialRules];
  state.events = {};
  state.checks = [];
  const services = {
    GetSyncMapCover: async id => {
      (state.coverCalls ??= []).push(id);
      return `local-thumbnail:${id}`;
    },
    DownloadServerMapGroup: async (...args) => { state.group = args; return { queued: args[2].length }; },
    EventsOn: (name, fn) => { state.events[name] = fn; return () => delete state.events[name]; },
    StreamServerMapSync: (serverOnly, cached, request, verify) => cached
      ? services.CheckServerMapSync(serverOnly, verify) : services.PreviewServerMapSync(serverOnly, verify),
    CheckServerMapSync: async (...args) => {
      state.checks.push(args);
      return structuredClone(state.plan || { id: "auto", directory: state.root, present: 1 });
    },
    ResumeDownloadTask: async id => { state.resumed = id; },
    PauseDownloadTask: async id => { state.paused = id; },
    CancelDownloadTask: async id => { state.cancelled = id; },
    DownloadServerMap: async (...args) => { state.single = args; return { queued: 1 }; },
    getConfig: () => state.config,
    saveConfig: async (patch) => Object.assign(state.config, patch),
    GetRootDirectory: async () => state.root,
    GetServerMapSyncProtectedFiles: async () => protectedFiles,
    PreviewServerMapSyncProtection: async (value) => state.protectionMatches || [{ value: /^\d+$|\.vpk$/i.test(value) ? value : value + ".vpk", matches: [] }],
    GetServerMapSyncProtectionDetails: async () => state.protectionDetails,
    LookupServerMapSyncProtectionWorkshop: async () => {
      if (state.workshopDetail) return state.workshopDetail;
      throw new Error("not found");
    },
    SetServerMapSyncProtectionRule: async (file, protectedFile, detail) => {
      protectedFiles = protectedFile ? [...protectedFiles, file] : protectedFiles.filter((item) => item !== file);
      state.protectionDetails ??= {};
      if (protectedFile) state.protectionDetails[file] = detail;
      else delete state.protectionDetails[file];
      return protectedFiles;
    },
    GetCommunityMapProgress: async () => state.history,
    GetCommunityServerStatus: async address => {
      state.statusCalls++;
      return address === "cd.fastbot.top" ? { online: true, players: 4, max_players: 8, map_id: "test", map_title: "Test campaign" } : null;
    },
    ConnectToServer: async (address) => state.connected.push(address),
    PreviewServerMapSync: async (serverDownloadOnly, verifyMaps) => {
      state.previewModes.push([serverDownloadOnly, verifyMaps]);
      return state.plan || ({
      id: "preview-1", server: state.config.mapSyncServer, directory: state.root, present: 2, bytes: 1024,
      missing: [{ id: "map", title: "Missing campaign", size_bytes: 1024 }],
      cleanup: [{ name: "old.vpk", title: "Old campaign", size: 512 }], unresolved: [],
      });
    },
    StartServerMapSync: async (...args) => { state.started.push(args); return state.result || { queued: 1, quarantined: 0 }; },
    RepairServerMap: async (...args) => { state.repaired = args; return { queued: 1, quarantined: 1 }; },
    RestoreServerMapSyncTrashAll: async (...args) => { state.restored = args; return { restored: 1, errors: [] }; },
    RestoreServerMapSyncTrashEntry: async (...args) => { state.restored = args; return 1; },
    PreviewServerMapSyncTrash: async () => state.trash || ({
      id: "trash-1", directory: state.root, maps: 2, files: 4, bytes: 1024, batches: 1, skipped: 0,
      entries: [
        { name: "first.vpk", title: "First map", batch: "batch-1", size: 512 },
        { name: "second.vpk", title: "Second map", batch: "batch-1", size: 512 },
      ],
    }),
    ClearServerMapSyncTrash: async (id) => { state.cleared.push(id); return { files: 4, bytes: 1024, errors: [] }; },
    showConfirmModal: (title, message, confirm) => { state.confirmation = { title, message, confirm }; },
    BrowserOpenURL: () => {},
  };
  const mounted = mountSafehouseView(parent, services);
  await mounted.updateContext();
  const button = (label) => findAll(parent, node => node.tagName === "button" && (
    label === "同步地图" ? node.classList.contains("safehouse-apply") :
    label === "预览变更" ? node.classList.contains("safehouse-preview-button") :
    node.textContent === label))[0];
  const source = findAll(parent, (node) => node.id === "safehouse-sync-source")[0];
  const message = findAll(parent, (node) => node.className === "community-sync-message")[0];
  return { parent, page, doc, state, services, mounted, button, source, message, timer };
}

test("catalog appears before history and hashes, keeping the same group through completion", async t => {
  const { services, state, parent, button, mounted } = await fixture(t);
  const history = Promise.withResolvers(), final = Promise.withResolvers();
  services.GetCommunityMapProgress = () => history.promise;
  const polling = mounted.refreshStatuses();
  const items = [{ id: "a", title: "First", group_id: "a", role: "main", size: 10 },
    { id: "b", title: "Second", group_id: "a", role: "dependency", size: 10 }];
  const server = state.config.mapSyncServer, directory = state.root;
  let emit;
  services.StreamServerMapSync = (_, cached, request) => {
    emit = state.events[`map_sync_preview:${request}`];
    emit({ library: { server, directory, items } });
    return final.promise;
  };
  const checking = button("检查地图").emit("click");
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  const group = list.children[0];
  assert.match(group.textContent, /First.*待检查/);
  assert.ok(button("同步地图").disabled);
  await button("查看分卷").emit("click");
  list.scrollTop = 68;
  const plan = { server, directory, map_cards: items, present: 2,
    installed: items.map(({ id, size }) => ({ id, size, filename: `${id}.vpk`, verification: "pending_check" })) };
  emit({ preview: structuredClone(plan) });
  emit({ id: "a", state: "checking" });
  assert.match(group.textContent, /正在校验/);
  history.resolve({ play_progress_available: true, maps: [{ id: "a", play_progress_available: true,
    play_progress: [{ first_map: "ch1", status: "completed" }] }] });
  await polling;
  assert.match(group.textContent, /已通关/);
  for (const file of plan.installed) emit({ id: file.id, state: file.verification = "verified" });
  final.resolve({ ...plan, id: "ready" });
  await checking;
  assert.equal(list.children[0], group);
  assert.equal(list.scrollTop, 68);
  assert.ok(button("收起分卷"));
  assert.match(group.textContent, /校验通过 2\/2/);
});

test("a cached catalog is read-only, excludes local state and never crosses sources", async t => {
  const { services, state, parent, button, source } = await fixture(t);
  const prev = globalThis.window;
  const storage = new Map();
  globalThis.window = { localStorage: { getItem: k => storage.get(k), setItem: (k, v) => storage.set(k, v) } };
  t.after(() => { globalThis.window = prev; });
  const first = { server: state.config.mapSyncServer, directory: state.root,
    items: [{ id: "a", title: "Cached title", cover: "temporary-url", verification: "verified" }] };
  services.StreamServerMapSync = async (_, cached, request) => {
    state.events[`map_sync_preview:${request}`]({ library: first });
    throw new Error("history offline");
  };
  await button("检查地图").emit("click");
  assert.doesNotMatch([...storage.values()][0], /addons|temporary-url|verified/);
  const verify = findAll(parent, n => n.id === "safehouse-verify-maps")[0];
  verify.checked = false;
  await verify.emit("change");
  const response = Promise.withResolvers();
  services.StreamServerMapSync = () => response.promise;
  const pending = button("检查地图").emit("click");
  assert.match(parent.textContent, /上次清单.*Cached title.*待检查/);
  response.reject(new Error("offline"));
  await pending;
  assert.ok(button("同步地图").disabled);
  source.value = "gd.fastbot.top";
  await source.emit("input");
  await button("保存").emit("click");
  await button("检查地图").emit("click");
  assert.doesNotMatch(parent.textContent, /Cached title/);
});

test("streamed preview is searchable and shows only the current check before approval", async t => {
  const { services, state, parent, button } = await fixture(t);
  const draft = { id: "", directory: state.root, server: state.config.mapSyncServer, present: 2,
    map_cards: [{ id: "a", role: "main", group_id: "a", title: "Campaign" }, { id: "b", role: "dependency", group_id: "a" }],
    installed: ["a", "b"].map(id => ({ id, filename: `${id}.vpk`, verification: "pending_check" })),
    missing: [{ id: "missing", size_bytes: 4 }] };
  let send, finish, eventName;
  services.StreamServerMapSync = (serverOnly, cached, request) => {
    assert.deepEqual([serverOnly, cached], [false, false]);
    eventName = `map_sync_preview:${request}`;
    send = state.events[eventName];
    send({ preview: structuredClone(draft) });
    return new Promise(resolve => { finish = resolve; });
  };
  const checking = button("检查地图").emit("click");
  assert.ok(button("进行中 2"));
  assert.ok(button("同步地图").disabled);
  assert.ok(button("下载").disabled);
  const group = findAll(parent, n => n.className === "safehouse-campaign-head")[0];
  send({ id: "b", state: "checking" });
  assert.match(group.textContent, /正在校验… 1\/2/);
  await button("查看分卷").emit("click");
  const rows = findAll(parent, n => n.className === "safehouse-installed-row");
  const row = rows.find(n => n.textContent.includes("b.vpk"));
  assert.match(rows.find(n => n.textContent.includes("a.vpk")).textContent, /待校验/);
  assert.equal(findAll(row, n => n.dataset.state === "checking").length, 1);
  send({ id: "b", state: "verified" });
  assert.match(row.textContent, /校验通过/);
  assert.match(group.textContent, /待校验 1\/2/);
  assert.ok(button("正常 1"));
  assert.ok(button("进行中 1"));
  const search = findAll(parent, n => n["aria-label"] === "搜索服务器地图")[0];
  search.value = "a.vpk";
  await search.emit("input");
  send({ id: "a", state: "checking" });
  assert.ok(button("全部 1"));
  finish({ ...draft, id: "final", installed: draft.installed.map(f => ({ ...f, verification: "verified" })) });
  await checking;
  assert.equal(state.events[eventName], undefined);
  assert.equal(search.value, "a.vpk");
  assert.equal(button("同步地图").disabled, false);
  assert.doesNotMatch(parent.textContent, /正在校验|待校验/);
  await button("同步地图").emit("click");
  assert.equal(state.started[0][0], "final");
});

test("recheck preserves row order and anchors the visible map when priorities change", async t => {
  const { services, state, parent, button } = await fixture(t);
  const plan = { server: state.config.mapSyncServer, directory: state.root, present: 4,
    installed: ["a", "b", "c", "d"].map(id => ({ id, filename: `${id}.vpk`, verification: id === "c" ? "mismatch" : "verified" })) };
  state.plan = { ...plan, id: "old" };
  await button("检查地图").emit("click");
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  const keys = () => list.children.map(n => n.dataset.anchor);
  const before = ["map:c", "map:a", "map:b", "map:d"];
  assert.deepEqual(keys(), before);
  list.getBoundingClientRect = () => ({ top: 100 });
  const replace = list.replaceChildren.bind(list);
  list.replaceChildren = (...nodes) => {
    replace(...nodes);
    nodes.forEach((node, i) => {
      node.getBoundingClientRect = () => ({ top: 100 + 80*i - list.scrollTop, bottom: 180 + 80*i - list.scrollTop });
    });
  };
  list.replaceChildren(...list.children);
  list.scrollTop = 93;
  const result = Promise.withResolvers();
  services.StreamServerMapSync = (_, cached, request) => {
    const send = state.events[`map_sync_preview:${request}`];
    send({ preview: { ...plan, installed: plan.installed.map(item => ({ ...item, verification: "pending_check" })) } });
    send({ id: "b", state: "checking" });
    send({ id: "b", state: "mismatch" });
    return result.promise;
  };
  const check = button("重新检查").emit("click");
  assert.deepEqual(keys(), before);
  assert.equal(list.scrollTop, 93);
  plan.installed[1].verification = "mismatch";
  result.resolve({ ...plan, id: "done" });
  await check;
  assert.deepEqual(keys(), ["map:b", "map:c", "map:a", "map:d"]);
  assert.equal(list.scrollTop, 173);
});

test("changing directories discards late verification events and the old final plan", async t => {
  const { services, mounted, state, parent, button } = await fixture(t);
  const draft = { id: "", directory: state.root, installed: [{ id: "old", filename: "old.vpk", verification: "pending_check" }] };
  let send, finish;
  services.StreamServerMapSync = (_, cached, request) => {
    send = state.events[`map_sync_preview:${request}`];
    send({ preview: draft });
    return new Promise(resolve => { finish = resolve; });
  };
  const checking = button("检查地图").emit("click");
  assert.match(parent.textContent, /old.vpk/);
  state.root = "D:/Other/addons";
  await mounted.updateContext();
  send({ preview: draft });
  send({ id: "old", state: "checking" });
  finish({ ...draft, id: "stale" });
  await checking;
  assert.doesNotMatch(parent.textContent, /old.vpk|正在校验/);
  assert.ok(button("同步地图").disabled);
});

test("local protection can be added and removed and invalidates a sync preview", async (t) => {
  const { parent, button, message } = await fixture(t);
  await button("预览变更").emit("click");
  await button("保护名单").emit("click");
  assert.ok(findAll(parent, (node) => node["aria-label"] === "搜索保护名单")[0].hidden);
  const filename = findAll(parent, (node) => node["aria-label"] === "工坊 ID 或 VPK 文件名")[0];
  filename.value = "private";
  await filename.emit("input");
  assert.equal(button("添加保护").disabled, false);
  await filename.parent.emit("submit", { preventDefault() {} });
  assert.equal(filename.value, "");
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /重新检查地图/);
  const remove = findAll(parent, (node) => node["aria-label"] === "取消保护 private.vpk")[0];
  assert.ok(remove);
  await remove.emit("click");
  assert.match(parent.textContent, /暂未添加保护文件/);
});

test("numeric protection asks which rule to add if a same-name VPK exists", async (t) => {
  const { parent, button, state, services } = await fixture(t);
  state.protectionMatches = [
    { value: "3843973219", matches: ["renamed.vpk"] },
    { value: "3843973219.vpk", matches: ["3843973219.vpk"] },
  ];
  await button("保护名单").emit("click");
  const filename = findAll(parent, (node) => node.id === "safehouse-protection-identifier")[0];
  filename.value = "3843973219";
  await filename.emit("input");
  await filename.parent.emit("submit", { preventDefault() {} });
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), []);
  assert.ok(button("仍然保存"));
  await button("按文件名").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), ["3843973219.vpk"]);
});

test("Workshop protection displays the lookup result and saves only on confirmation", async (t) => {
  const { parent, button, state, services } = await fixture(t);
  state.workshopDetail = { title: "Land of oblivion", filename: "campaign.vpk" };
  await button("保护名单").emit("click");
  const filename = findAll(parent, (node) => node.id === "safehouse-protection-identifier")[0];
  filename.value = "1844063615";
  await filename.emit("input");
  await filename.parent.emit("submit", { preventDefault() {} });
  assert.match(parent.textContent, /Land of oblivion.*campaign\.vpk/);
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), []);
  await button("确认保存").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), ["1844063615"]);
  assert.deepEqual(state.protectionDetails["1844063615"], state.workshopDetail);
});

test("local protection search covers all pages and removal clamps the page", async (t) => {
  const rules = Array.from({ length: 16 }, (_, index) => `map-${String(index + 1).padStart(2, "0")}.vpk`);
  const { parent, button } = await fixture(t, rules);
  const rows = () => findAll(parent, (node) => node["aria-label"]?.startsWith("取消保护 "));
  await button("保护名单").emit("click");
  assert.equal(rows().length, 15);
  await button("下一页").emit("click");
  assert.equal(rows()[0]["aria-label"], "取消保护 map-16.vpk");
  await rows()[0].emit("click");
  assert.equal(rows().length, 15);
  const search = findAll(parent, (node) => node["aria-label"] === "搜索保护名单")[0];
  search.value = "map-14";
  await search.emit("input");
  assert.equal(rows().length, 1);
  assert.equal(rows()[0]["aria-label"], "取消保护 map-14.vpk");
});

test("sync always previews the full file list including resource parts", async (t) => {
  const { parent, button, state, message } = await fixture(t);
  assert.equal(findAll(parent, (node) => node["aria-label"] === "同步范围").length, 0);
  state.plan = { id: "full", server: state.config.mapSyncServer, directory: state.root,
    missing: [{ id: "campaign" }, { id: "resource-part" }] };
  await button("预览变更").emit("click");
  assert.deepEqual(state.previewModes, [[false, true]]);
  assert.match(parent.textContent, /campaign.*resource-part/s);
  assert.doesNotMatch(message.textContent, /战役分组/);
});

test("server allowlist disables the existing cleanup choice", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  state.plan = { id: "approved", server: "cd.fastbot.top", directory: state.root, allowlist_enabled: true, missing: [{ id: "map" }] };
  await button("预览变更").emit("click");
  assert.equal(findAll(parent, (node) => node.type === "checkbox")[0].disabled, true);
  assert.match(parent.textContent, /服务器已启用同步白名单/);
  await button("同步地图").emit("click");
  assert.deepEqual(state.started, [["approved", false, false]]);
});

test("removed files appear inline and opting out only keeps them for this sync", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  assert.equal(button("同步地图").disabled, true);
  await button("同步地图").emit("click");
  assert.equal(state.started.length, 0);
  await button("预览变更").emit("click");
  assert.equal(button("同步地图").disabled, false);
  assert.ok(button("下载 1 个，清理 1 个旧图"));
  const details = findAll(parent, (node) => node.tagName === "details");
  assert.equal(details.length, 0);
  assert.match(parent.textContent, /Old campaign.*old\.vpk.*512 B.*服务器已移除/);
  assert.match(parent.textContent, /Missing campaign.*未下载/);
  const cleanup = findAll(parent, (node) => node.type === "checkbox")[0];
  cleanup.checked = false;
  await cleanup.emit("change");
  assert.match(parent.textContent, /服务器已移除 · 本次保留/);
  await button("下载 1 个文件").emit("click");
  assert.equal(state.confirmation, null);
  assert.deepEqual(state.started, [["preview-1", false, false]]);
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /已提交 1 个下载任务/);
});

test("sync confirmation captures cleanup choice and refuses a changed preview", async (t) => {
  const { state, button, source, message } = await fixture(t);
  state.plan = {
    id: "web-plan", server: "cd.fastbot.top", directory: state.root, requires_confirmation: true,
    missing: [{ id: "manual", download_url: "https://l4d2.fastbot.top/d/manual.vpk", size_bytes: 200 }],
    cleanup: [], unresolved: [],
  };
  await button("预览变更").emit("click");
  await button("同步地图").emit("click");
  source.value = "gd.fastbot.top";
  await source.emit("input");
  await state.confirmation.confirm();
  assert.deepEqual(state.started, []);
  assert.match(message.textContent, /预览已改变/);
});

test("website updates have a separate preview and failure download guidance", async (t) => {
  const { state, button, parent } = await fixture(t);
  state.plan = {
    id: "web-plan", server: "cd.fastbot.top", directory: state.root, requires_confirmation: true,
    missing: [{ id: "Frozen", download_url: "https://l4d2.fastbot.top/d/Frozen.vpk", size_bytes: 200 }],
    replacements: [{ name: "Frozen.vpk", size: 100 }], cleanup: [], unresolved: [],
  };
  await button("预览变更").emit("click");
  assert.match(parent.textContent, /Frozen.vpk.*大小不一致.*从服务器下载/);
  await button("下载并替换").emit("click");
  assert.match(state.confirmation.message, /1 个从网站下载/);
  assert.match(state.confirmation.message, /先隔离/);
  assert.match(state.confirmation.message, /取消旧图清理也仍会隔离/);
  assert.match(state.confirmation.message, /下载失败不会自动还原/);
  assert.deepEqual(state.started, []);
  await state.confirmation.confirm();
  assert.deepEqual(state.started, [["web-plan", true, true]]);
  const link = findAll(parent, (node) => node.tagName === "a" && node.href === "https://l4d2.fastbot.top/");
  assert.equal(link.length, 1);
});

test("server download checkbox invalidates the old preview and adds Workshop maps without confirmation", async (t) => {
  const { state, parent, button } = await fixture(t);
  await button("预览变更").emit("click");
  const checkbox = findAll(parent, (node) => node.id === "safehouse-server-download")[0];
  checkbox.checked = true;
  await checkbox.emit("change");
  assert.equal(button("同步地图").disabled, true);
  state.plan = {
    id: "server-only", server: "cd.fastbot.top", directory: state.root,
    missing: [{ id: "123456789", workshop_id: "123456789", download_url: "https://l4d2.fastbot.top/d/123456789.vpk" }],
  };
  await button("预览变更").emit("click");
  assert.deepEqual(state.previewModes, [[false, true], [true, true]]);
  await button("同步地图").emit("click");
  assert.equal(state.confirmation, null);
  assert.deepEqual(state.started, [["server-only", true, false]]);
});

test("verification defaults on without forcing server downloads and changes invalidate previews", async (t) => {
  const { state, parent, button } = await fixture(t);
  await button("预览变更").emit("click");
  const checkbox = findAll(parent, (node) => node.id === "safehouse-verify-maps")[0];
  assert.equal(checkbox.checked, true);
  checkbox.checked = false;
  await checkbox.emit("change");
  assert.equal(button("同步地图").disabled, true);
  await button("预览变更").emit("click");
  assert.deepEqual(state.previewModes, [[false, true], [false, false]]);
});

test("editing the source invalidates the preview until the new source is saved", async (t) => {
  const { state, source, button, parent } = await fixture(t);
  const verify = findAll(parent, node => node.id === "safehouse-verify-maps")[0];
  const link = findAll(parent, node => node.className === "safehouse-map-link")[0];
  assert.equal(verify.parent.textContent, "自动校验地图内容");
  assert.equal(link.hidden, false);
  await button("预览变更").emit("click");
  source.value = "https://example.org";
  await source.emit("input");
  assert.equal(button("同步地图").disabled, true);
  assert.equal(button("预览变更").disabled, true);
  await button("保存").emit("click");
  assert.equal(state.config.mapSyncServer, "example.org");
  assert.equal(button("预览变更").disabled, false);
  assert.equal(button("同步地图").disabled, true);
  assert.equal(link.hidden, true);
  assert.equal(verify.checked, true);
  assert.equal(verify.disabled, false);
  await button("预览变更").emit("click");
  verify.checked = false;
  await verify.emit("change");
  assert.equal(button("同步地图").disabled, true);
  await button("预览变更").emit("click");
  assert.deepEqual(state.previewModes, [[false, true], [false, true], [false, false]]);
});

test("source presets and manual entry invalidate the old preview and keep verification enabled", async t => {
  const { parent, source, state, button } = await fixture(t);
  const select = findAll(parent, n => n["aria-label"] === "选择同步来源")[0];
  const only = findAll(parent, n => n.id === "safehouse-server-download")[0];
  assert.equal(select.value, "cd");
  only.checked = true;
  await button("检查地图").emit("click");
  select.value = "gd";
  await select.emit("change");
  assert.equal(source.value, "gd.fastbot.top");
  assert.equal(button("同步地图").disabled, true);
  await button("保存").emit("click");
  assert.equal(state.config.mapSyncServer, "gd.fastbot.top");
  assert.equal(only.checked, false);
  await button("检查地图").emit("click");
  assert.deepEqual(state.previewModes.at(-1), [false, true]);
  select.value = "custom";
  await select.emit("change");
  await button("保存").emit("click");
  assert.equal(state.config.mapSyncServer, "gd.fastbot.top");
  source.value = "https://maps.example.test/";
  await source.emit("input");
  await button("保存").emit("click");
  assert.equal(state.config.mapSyncServer, "maps.example.test");
});

test("grouping follows explicit parents, preserves scroll and targets only the mismatching part", async t => {
  const { parent, state, button } = await fixture(t);
  const main = "2274787444", part = "2621559814";
  state.plan = { id: "group", directory: state.root, verify_map_contents: true,
    map_cards: [{ id: main, group_id: main, role: "main", workshop: main }, { id: part, group_id: main, role: "dependency", workshop: part }],
    installed: [{ id: main, title: "深埋", filename: main+".vpk", verification: "verified" },
      { id: "other", title: "深埋", filename: "other.vpk" }],
    missing: [{ id: part, title: "深埋 Part 2", workshop_id: part, download_url: "https://example.test/part" }],
    replacements: [{ name: part+".vpk" }] };
  await button("检查地图").emit("click");
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  assert.equal(list.children.length, 2);
  list.scrollTop = 77;
  await button("全部收起").emit("click");
  assert.equal(list.scrollTop, 77);
  assert.equal(findAll(parent, n => n["aria-label"] === "手动输入地图").length, 0);
  assert.equal(button("查找地图"), undefined);
  const search = findAll(parent, n => n["aria-label"] === "搜索服务器地图")[0];
  search.value = part+".vpk";
  await search.emit("input");
  await button("全部展开").emit("click");
  assert.equal(findAll(list, n => n.className === "safehouse-parts")[0].hidden, false);
  assert.doesNotMatch(list.textContent, /other.vpk/);
  await button("从服务器下载").emit("click");
  assert.match(state.confirmation.message, /2621559814.vpk/);
  assert.deepEqual(state.started, []);
  assert.equal(state.previewModes.length, 1);
});

test("authors are normalized only on display for both campaign headers and singles", async t => {
  const { state, parent, button } = await fixture(t);
  const raw = " Gnome \u031a\u034b\u0312\u0300\u034b\u0342  ";
  state.plan = { id: "authors", missing: [{id:"a"},{id:"b"},{id:"c"},{id:"d"}], map_cards: [
    {id:"a", group_id:"a", role:"main", author_name:raw}, {id:"b", group_id:"a", role:"dependency"},
    {id:"c", role:"single", author_name:raw}, {id:"d", role:"single", author_name:" Jose\u0301 "},
  ] };
  await button("检查地图").emit("click");
  assert.equal(parent.textContent.match(/Gnome/g).length, 2);
  assert.doesNotMatch(parent.textContent, /[\u0300-\u036f]{3,}/u);
  assert.match(parent.textContent, /José/u);
  assert.equal(state.plan.map_cards[0].author_name, raw);
  assert.equal(state.plan.map_cards[2].author_name, raw);
});

function removedFixture(ids) {
  return {id:"history", directory:"test", cleanup: ids.map(id => ({name:`${id}.vpk`, workshop_id:id === "part" ? "123456789" : "", size:120})),
    removed_cards: ids.map(id => ({filename:`${id}.vpk`, id, group_id:"main", group_title:"原战役", group_workshop_id:"987654321",
      group_size:2, part_total:2, role:id === "main" ? "main" : "dependency", part:id === "main" ? 1 : 2}))};
}

test("a whole retired campaign stays grouped; legacy entries stay single and opting out preserves both", async t => {
  const {state, parent, button} = await fixture(t);
  state.plan = removedFixture(["part", "main"]);
  state.plan.cleanup.push({name:"legacy.vpk", title:"原战役"});
  await button("检查地图").emit("click");
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  assert.equal(list.children.length, 2);
  const group = list.children.find(n => n.className === "safehouse-campaign");
  assert.match(group.textContent, /原战役.*整组移除 2\/2.*地图包main.vpk.*依赖包part.vpk/s);
  assert.doesNotMatch(group.textContent, /legacy|下载|补齐/);
  assert.equal(findAll(group, n => n.tagName === "button" && n.textContent === "保留").length, 2);
  const cleanup = findAll(parent, n => n.type === "checkbox")[0];
  cleanup.checked = false;
  await cleanup.emit("change");
  assert.match(list.textContent, /本次保留 2 个/);
  assert.equal(button("同步地图").hidden, true);
  assert.deepEqual(state.started, []);
});

test("only the removed main or a single dependency keeps its historical parent, excluding protected files", async t => {
  const {state, parent, button, services} = await fixture(t);
  for (const id of ["main", "part"]) {
    state.plan = removedFixture([id]);
    state.plan.protected_cleanup = [{id:"protected.vpk",protection:"local", title:"hidden"}];
    await button("预览变更").emit("click");
    const group = findAll(parent,n => n.className === "safehouse-campaign")[0];
    assert.match(group.textContent,/原战役.*部分移除 1\/2/);
    assert.match(group.textContent,id === "main" ? /地图包main.vpk/ : /依赖包part.vpk/);
    assert.doesNotMatch(parent.textContent,/protected.vpk|hidden|补齐/);
    await button("全部收起").emit("click");
    await button("全部展开").emit("click");
  }
  state.plan = {id:"protected", protected_cleanup:[{id:"part.vpk", protection:"local"}]};
  await button("保留").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), ["123456789"]);
  assert.doesNotMatch(parent.textContent,/原战役|part.vpk/);
});

test("retired groups never leak into a reinstalled campaign or its group download", async t => {
  const {state, parent, button} = await fixture(t);
  state.plan = {...removedFixture(["part"]), missing:[{id:"main"},{id:"new"}], map_cards:[
    {id:"main", group_id:"main", role:"main", title:"新战役"}, {id:"new", group_id:"main", role:"dependency"},
  ]};
  await button("检查地图").emit("click");
  const groups = findAll(parent, n => n.className === "safehouse-campaign");
  assert.equal(groups.length, 2);
  assert.doesNotMatch(groups[0].textContent,/原战役|part.vpk/);
  assert.doesNotMatch(groups[1].textContent,/新战役|补齐/);
  await button("补齐本组 2").emit("click");
  assert.deepEqual(state.group,["history", "main", ["main", "new"], false]);
  assert.deepEqual(state.started, []);
});

test("removed maps use local Workshop IDs, reusing covers across rechecks", async t => {
  const previous = globalThis.IntersectionObserver;
  const observed = new Set();
  let intersect;
  globalThis.IntersectionObserver = class {
    constructor(fn) { intersect = fn; }
    observe(node) { observed.add(node); }
    unobserve(node) { observed.delete(node); }
    disconnect() { observed.clear(); }
  };
  t.after(() => { globalThis.IntersectionObserver = previous; });
  const { state, parent, button } = await fixture(t);
  state.plan = { id: "removed", directory: state.root, cleanup: [
    { name: "3478461158.vpk", title: "虚伪黎明 PART1" },
    { name: "renamed.vpk", workshop_id: "3478934394", title: "虚伪黎明 PART2" },
    { name: "2859914637.vpk", title: "WASHER" }, { name: "not-a-workshop-map.vpk" },
  ] };
  for (let i = 0; i < 2; i++) {
    await button("预览变更").emit("click");
    assert.equal(observed.size, 3);
    intersect([...observed].map(target => ({ target, isIntersecting: true })));
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(findAll(parent, n => n.tagName === "img").length, 3);
  }
  assert.deepEqual(state.coverCalls.sort(), ["2859914637", "3478461158", "3478934394"]);
});

test("Next controls grouping and part order, without Workshop or title inference", async t => {
  const { state, parent, button } = await fixture(t);
  const dark = ["575658578", "575665201", "575670582", "575676711", "947357881"];
  const deep = ["2274787444", "2621559814"];
  const ids = [dark[3], deep[1], dark[1], dark[4], dark[2], dark[0], deep[0], "121086524"];
  state.plan = { id: "actual", directory: state.root,
    missing: ids.map(id => ({ id, title: id, workshop_id: id })),
    map_cards: ids.map(id => {
      const group = dark.includes(id) ? dark : deep.includes(id) ? deep : [id];
      return { id, group_id: group[0], workshop: "99999999", part: group.indexOf(id)+1, part_total: group.length,
        role: group.length === 1 ? "single" : id === group[0] ? "main" : "dependency",
        chapter_count: 5, title: dark.includes(id) ? "Dark Wood Part 9" : deep.includes(id) ? "Buried Deep" : "Urban Flight" };
    }) };
  await button("检查地图").emit("click");
  await new Promise(resolve => setImmediate(resolve));
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  assert.equal(list.children.length, 3);
  const wood = list.children.find(n => n.textContent.includes("Dark Wood"));
  assert.deepEqual(findAll(wood, n => n.className === "safehouse-part-number").map(n => n.textContent), dark.map((_, i) => `PART ${i+1}/5`));
  assert.match(list.textContent, /Buried Deep.*PART 1.*PART 2/s);
  assert.equal(findAll(list, n => n.className === "safehouse-installed-row").length, 8);
  await button("补齐本组 5").emit("click");
  assert.deepEqual(state.group, ["actual", dark[0], dark, false]);
  assert.equal(state.confirmation, null);
  assert.equal(state.started.length, 0);
});

test("a scoped group confirms manual files and excludes repairs, shared resources and hidden targets", async t => {
  const { state, parent, button } = await fixture(t);
  state.plan = { id: "scope", directory: state.root,
    missing: [{ id: "chapter", workshop_id: "123456789" }, { id: "resource", download_url: "https://example.test/resource" },
      { id: "replace", download_url: "https://example.test/replace" }, { id: "shared" }],
    replacements: [{name:"replace.vpk"}], cleanup: [{name:"old.vpk"}],
    map_cards: ["chapter", "resource", "replace", "shared"].map(id => ({ id, group_id: "chapter", title: "Same name",
      role: id === "chapter" ? "main" : id === "shared" ? "shared" : "dependency" })) };
  await button("检查地图").emit("click");
  const search = findAll(parent, n => n["aria-label"] === "搜索服务器地图")[0];
  search.value = "resource.vpk";
  await search.emit("input");
  assert.equal(button("补齐本组 2").hidden, true);
  search.value = "";
  await search.emit("input");
  assert.equal(button("补齐本组 2").hidden, false);
  await button("补齐本组 2").emit("click");
  assert.equal(state.group, undefined);
  assert.match(state.confirmation.message, /chapter.vpk.*resource.vpk/);
  assert.doesNotMatch(state.confirmation.message, /replace.vpk|shared.vpk|old.vpk/);
  await state.confirmation.confirm();
  assert.deepEqual(state.group, ["scope", "chapter", ["chapter", "resource"], true]);
  assert.deepEqual(state.started, []);
});

test("display-only parts share local artwork without authorizing a batch", async t => {
  const { state, parent, button, mounted } = await fixture(t);
  const artwork = "/map-covers/" + "a".repeat(64);
  state.plan = { id: "display", server: "cd.fastbot.top", directory: state.root,
    missing: [{ id: "test" }, { id: "part" }],
    map_cards: ["test", "part"].map((id, index) => ({
      id, group_id: "test", role: index ? "dependency" : "main",
      display_only: true, title: "Campaign", artwork, thumbnail: "network",
    })) };
  await button("检查地图").emit("click");
  await mounted.refreshStatuses();
  assert.match(parent.textContent, /1 个地图包 · 1 个依赖包/);
  assert.doesNotMatch(parent.textContent, /补齐本组/);
  const images = findAll(parent, n => n.tagName === "img");
  assert.ok(images.length >= 2);
  assert.ok(images.every(img => img.src === artwork));
});

test("current map artwork falls back to its own server and never queries retired covers", async t => {
  const { state, parent, button, mounted } = await fixture(t);
  const thumbnail = "https://cd.fastbot.top/api/public/maps/test/thumbnail?v=1";
  state.plan = { id: "covers", server: "cd.fastbot.top", directory: state.root,
    missing: [{ id: "test", workshop_id: "123456789" }],
    map_cards: [{ id: "test", role: "single", title: "Test campaign", author_name: "Tester", chapter_count: 3, cover: "local-thumbnail:test", thumbnail }] };
  await button("检查地图").emit("click");
  await mounted.refreshStatuses();
  assert.match(parent.textContent, /Tester.*3 关/);
  const images = findAll(parent, n => n.tagName === "img");
  assert.equal(images.length, 2);
  for (const image of images) {
    assert.equal(image.src, "local-thumbnail:test");
    await image.emit("error");
    assert.equal(image.src, thumbnail);
    await image.emit("error");
    assert.equal(image.hidden, true);
  }
  assert.equal(state.coverCalls, undefined);
});

test("changing addons directory invalidates the previous preview", async (t) => {
  const { state, mounted, button } = await fixture(t);
  await button("预览变更").emit("click");
  state.root = "E:/OtherGame/addons";
  await mounted.updateContext();
  assert.equal(button("同步地图").disabled, true);
});

test("restoring all current entries clears the old plan and reports the restored count", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  await button("预览变更").emit("click");
  await button("回收站").emit("click");
  await button("全部恢复").emit("click");
  assert.deepEqual(state.restored, ["trash-1"]);
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /已恢复 1 张地图/);
  assert.equal(findAll(parent, (node) => node.tagName === "details").length, 0);
});

test("the recycle bin filters maps and restores the selected VPK", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  await button("回收站").emit("click");
  const search = findAll(parent, (node) => node["aria-label"] === "搜索回收站")[0];
  search.value = "second";
  await search.emit("input");
  assert.equal(findAll(parent, (node) => node["aria-label"] === "恢复 first.vpk").length, 0);
  await findAll(parent, (node) => node["aria-label"] === "恢复 second.vpk")[0].emit("click");
  assert.deepEqual(state.restored, ["trash-1", "batch-1", "second.vpk"]);
  assert.match(message.textContent, /已恢复 second.vpk/);
});

test("emptying the map recycle bin requires explicit confirmation and invalidates the preview", async (t) => {
  const { state, button, message } = await fixture(t);
  await button("预览变更").emit("click");
  await button("回收站").emit("click");
  await button("清空回收站").emit("click");
  assert.deepEqual(state.cleared, []);
  assert.match(state.confirmation.message, /永久删除 2 个地图 VPK/);
  assert.match(state.confirmation.message, /无法恢复/);
  await state.confirmation.confirm();
  assert.deepEqual(state.cleared, ["trash-1"]);
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /已清理 4 个文件/);
});

test("an empty recycle bin does not ask for deletion confirmation", async (t) => {
  const { parent, state, button } = await fixture(t);
  state.trash = { id: "empty", batches: 0, files: 0, skipped: 1 };
  await button("回收站").emit("click");
  await button("清空回收站").emit("click");
  assert.deepEqual(state.cleared, []);
  assert.equal(state.confirmation, null);
  assert.match(parent.textContent, /没有可安全清理的文件/);
  assert.match(parent.textContent, /已保留 1 个/);
});

test("status refresh belongs to the safehouse page and server connections remain separate", async (t) => {
  const { parent, doc, page, state, timer } = await fixture(t);
  assert.equal(state.statusCalls, 0);
  await doc.emit("app:page-change", { detail: { page: "servers" } });
  assert.equal(state.statusCalls, 0);
  page.className = "page-view active";
  await doc.emit("app:page-change", { detail: { page: "safehouse" } });
  await Promise.resolve();
  assert.equal(state.statusCalls, 2);
  assert.equal(timer.ms, 15000);
  page.className = "page-view";
  timer.callback();
  assert.equal(state.statusCalls, 2);
  const connect = findAll(parent, (node) => node.tagName === "button" && node.textContent === "加入服务器");
  assert.equal(connect.length, 2);
  assert.ok(connect.every(node => node.classList.contains("btn-primary")));
  await connect[0].emit("click");
  await connect[1].emit("click");
  assert.deepEqual(state.connected, ["cd.fastbot.top", "gd.fastbot.top"]);
});

test("official covers use the local game handler, never an arbitrary path", () => {
  for (const [i, chapter] of ["hotel", "highway", "plankcountry", "milltown_a", "waterfront", "riverbank", "docks", "apartment", "alleys", "caves", "greenhouse", "hilltop", "alpinecreek", "junkyard"].entries()) {
    const url = officialCover(`C${i + 1}M1_${chapter}`);
    assert.equal(url, `/campaigns/c${i + 1}.jpg`);
  }
  for (const code of ["c2m1_custom", "../c1m1_hotel", "c1m1_hotel.vtf", "", null]) assert.equal(officialCover(code), undefined);
});

test("server scenery reuses the campaign, fades only on load and ignores late arrivals", async t => {
  const { services, parent, mounted } = await fixture(t);
  const previous = globalThis.window;
  globalThis.window = { matchMedia: () => ({ matches: false }) };
  t.after(() => { globalThis.window = previous; });
  const images = () => findAll(parent, n => n.tagName === "img");
  let live = { online: true, map: "c2m4_barns", players: 0, max_players: 16, chapter: 4, chapter_count: 5 };
  services.GetCommunityServerStatus = async address => {
    if (address.startsWith("cd.")) throw new Error("unreachable");
    return live;
  };
  await mounted.refreshStatuses();
  const [first] = images();
  assert.equal(first.src, "/campaigns/c2.jpg");
  await first.emit("load");
  live = { ...live, map: "c2m5_concert", chapter: 5 };
  await mounted.refreshStatuses();
  assert.equal(images()[0], first);
  assert.match(parent.textContent, /第 5 \/ 5 关/);
  live.map = "c1m1_hotel";
  await mounted.refreshStatuses();
  const delayed = images()[1];
  assert.equal(delayed.dataset.ready, "false");
  live.map = "c14m2_lighthouse";
  await mounted.refreshStatuses();
  await delayed.emit("load");
  assert.deepEqual(images().map(n => n.src), ["/campaigns/c2.jpg", "/campaigns/c14.jpg"]);
  const incoming = images()[1];
  let finish;
  incoming.animate = (_, options) => {
    assert.equal(options.duration, 300);
    return { finished: new Promise(resolve => { finish = resolve; }) };
  };
  await incoming.emit("load");
  assert.equal(images().length, 2);
  finish();
  await Promise.resolve();
  assert.deepEqual(images().map(n => n.src), ["/campaigns/c14.jpg"]);
  live = { ...live, map: "c1m1_hotel", map_id: "a" };
  await mounted.refreshStatuses();
  const third = images()[1];
  assert.equal(third.src, "/map-current/gd.fastbot.top/a");
  globalThis.window.matchMedia = () => ({ matches: true });
  await third.emit("load");
  assert.equal(images()[0], third);
  live.map = "custom2";
  await mounted.refreshStatuses();
  assert.equal(images()[0], third);
  live.map_id = "b";
  await mounted.refreshStatuses();
  await images()[1].emit("error");
  assert.equal(images().length, 0);
  assert.match(parent.textContent, /状态查询失败/);
});

test("live and history only update the active group, without rebuilding its rows or rechecking files", async t => {
  const { state, parent, button, mounted, services, timer, page, doc } = await fixture(t);
  state.plan = { id: "p", server: state.config.mapSyncServer, directory: state.root,
    map_cards: [{ id: "test", role: "main", group_id: "test", title: "Map" }, { id: "b", role: "dependency", group_id: "test" }],
    installed: ["test", "b"].map(id => ({ id, filename: `${id}.vpk`, verification: "verified" })) };
  state.history = { play_progress_available: true, maps: [{ id: "test", play_progress_available: true,
    play_progress: [{ first_map: "first", status: "playing", completed_chapters: 1, best_chapter: 3, best_completed_chapters: 3,
      total_chapters: 3, last_completed_at: "2026-12-12T14:17:21Z" }] }] };
  await button("检查地图").emit("click");
  await button("查看分卷").emit("click");
  const live = { online: true, map_id: "test", players: 2, max_players: 8, chapter: 2, chapter_count: 3, campaign_first_map: "first" };
  services.GetCommunityServerStatus = async () => live;
  await mounted.refreshStatuses();
  const labels = () => findAll(parent, n => n.className === "safehouse-play-label");
  assert.equal(labels().length, 1);
  const label = labels()[0];
  assert.equal(label.parent.className, "safehouse-campaign-head");
  assert.match(label.textContent, /正在游玩.*当前 2 \/ 3 关.*历史已通关.*22:17/);
  const steps = () => findAll(label, n => n.dataset.step).map(n => n.dataset.step);
  assert.deepEqual(steps(), ["done", "current", "pending"]);
  const track = label.children[0];
  await mounted.refreshStatuses();
  assert.equal(label.children[0], track);
  page.className = "page-view active";
  live.players = 0;
  timer.callback();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(labels()[0], label);
  assert.match(label.textContent, /游玩未结束.*最远 3 \/ 3 关/);
  assert.doesNotMatch(label.textContent, /正在游玩/);
  assert.deepEqual(steps(), ["done", "done", "done"]);
  assert.equal(state.checks.length, 0);
  assert.ok(button("收起分卷"));
  state.history.play_progress_available = false;
  await mounted.refreshStatuses();
  assert.equal(label.hidden, true);
  doc.hidden = true;
  let polls = 0;
  services.GetCommunityMapProgress = async () => { polls++; };
  timer.callback();
  assert.equal(polls, 0);
});

test("per-campaign records distinguish first map, historical wins and unavailable data", () => {
  const entry = { play_progress_available: true, play_progress: [
    { first_map: "a", status: "completed", total_chapters: 3 },
    { first_map: "b", status: "interrupted", total_chapters: 4, best_chapter: 3, best_completed_chapters: 2 },
  ] };
  const live = { online: true, players: 2, map_id: "x", campaign_first_map: "B", chapter: 1, chapter_count: 4 };
  const rows = playRows("x", entry, live, {});
  assert.deepEqual(rows.map(r => [r.state, r.completed]), [["live", 0], ["done", 3]]);
  assert.deepEqual(playRows("other", entry, live, {}).map(r => r.state), ["done", "paused"]);
  assert.deepEqual(playRows("x", { play_progress_available: false }, null, {}), []);
  assert.equal(playRows("x", { play_progress_available: true, play_progress: [] }, null, { chapter_count: 4 })[0].caption, "共 4 关");
});

test("multi-campaign summary counts the full catalog and leaves skipped chapters unfilled", async t => {
  const { state, button, parent, mounted } = await fixture(t);
  state.plan = { id: "p", server: state.config.mapSyncServer, directory: state.root,
    map_cards: [{ id: "x", role: "single", title: "Campaigns", campaigns: ["A", "B", "C"] }],
    missing: [{ id: "x", size_bytes: 10 }] };
  state.history = { play_progress_available: true, maps: [{ id: "x", play_progress_available: true, play_progress: [
    { first_map: "a", status: "completed", total_chapters: 2 },
    { first_map: "b", status: "skipped", total_chapters: 3, best_chapter: 2, best_completed_chapters: 0 },
  ] }] };
  await button("检查地图").emit("click");
  await mounted.refreshStatuses();
  const label = findAll(parent, n => n.className === "safehouse-play-label")[0];
  assert.match(label.textContent, /已通关 1\/3 个战役.*已跳过.*最远 2 \/ 3 关/);
  assert.deepEqual(findAll(label, n => n.dataset.step).map(n => n.dataset.step), ["done", "done", "pending", "current", "pending"]);
  assert.ok(button("下载"));
});

test("recycle bin reports skipped batches without claiming success or touching manual disabled files", async (t) => {
  const { state, button, message } = await fixture(t);
  state.trash = { id: "partial", batches: 1, files: 2, maps: 1, skipped: 1, skipped_reasons: ["server-sync-broken: 无效的地图恢复记录"] };
  await button("回收站").emit("click");
  await button("清空回收站").emit("click");
  assert.deepEqual(state.cleared, []);
  assert.match(state.confirmation.message, /手动禁用的文件不受影响/);
  assert.match(state.confirmation.message, /server-sync-broken/);
  await state.confirmation.confirm();
  assert.equal(message.dataset.state, "error");
  assert.match(message.textContent, /无效的地图恢复记录/);
});

for (const [name, missing] of [["no downloads", []], ["Workshop only", [{ id: "workshop", workshop_id: "123456789" }]]]) {
  test(`sync confirms isolation for ${name} with cleanup`, async (t) => {
    const { state, button, message } = await fixture(t);
    state.plan = {
      id: "plain-plan", server: "cd.fastbot.top", directory: state.root,
      missing, cleanup: [{ name: "old.vpk" }], present: 4,
      unresolved: [{ id: "manual", size_bytes: 200 }],
    };
    state.result = { queued: missing.length, quarantined: 1 };
    await button("预览变更").emit("click");
    await button(missing.length ? "下载 1 个，清理 1 个旧图" : "清理旧图").emit("click");
    assert.deepEqual(state.started, []);
    assert.match(state.confirmation.message, /先隔离 1 个旧图/);
    await state.confirmation.confirm();
    assert.deepEqual(state.started, [["plain-plan", true, true]]);
    assert.match(message.textContent, /已隔离 1 个文件/);
    if (!missing.length) {
      assert.doesNotMatch(state.confirmation.title + state.confirmation.message + message.textContent, /下载/);
    }
  });
}

test("safehouse checks on entry, follows the queue and rechecks on completion", async t => {
  const { parent, state, doc, page, button } = await fixture(t);
  state.plan = { id: "live", directory: state.root, in_progress: [
    { id: "a", title: "主图", status: "downloading" }, { id: "b", title: "分卷", status: "pending" },
  ] };
  page.className = "page-view active";
  await doc.emit("app:page-change", { detail: { page: "safehouse" } });
  assert.deepEqual(state.checks, [[false, true]]);
  assert.deepEqual(state.started, []);
  assert.match(parent.textContent, /下载中 1 · 排队中 1/);
  assert.equal(button("同步地图").hidden, true);
  assert.equal(button("查看下载任务"), undefined);
  state.events.task_progress({ id: "a", status: "downloading", progress: 50, downloaded_size: 1048576, total_size: 2097152, speed: "1 MB/s" });
  assert.match(parent.textContent, /50%.*1 MB\/s.*约 1 秒/);
  await button("暂停").emit("click");
  assert.equal(state.paused, "a");
  state.events.task_updated({ id: "a", status: "paused", progress: 50 });
  await button("继续").emit("click");
  assert.equal(state.resumed, "a");
  state.plan = { id: "done", directory: state.root, present: 2 };
  state.events.task_updated({ id: "a", status: "completed" });
  state.events.task_updated({ id: "b", status: "completed" });
  await new Promise(resolve => setTimeout(resolve, 380));
  assert.deepEqual(state.checks, [[false, true], [false, true]]);
  assert.match(parent.textContent, /地图文件已齐全/);
  assert.equal(button("同步地图").hidden, true);
  assert.deepEqual(state.started, []);
});

test("installed map rows show real names, sizes and verification, never just a match count", async t => {
  const { parent, state, button } = await fixture(t);
  state.plan = { id: "installed", directory: state.root, present: 1, installed: [
    { id: "2396847377", title: "广州增城Lv8.06", filename: "my-map.vpk", size: 867196936 },
  ] };
  await button("检查地图").emit("click");
  assert.match(parent.textContent, /广州增城Lv8.06.*my-map.vpk.*2396847377.*827.0 MB.*本机已有/);
  assert.doesNotMatch(parent.textContent, /已匹配|校验通过/);
  state.plan.verify_map_contents = true;
  state.plan.installed[0].verification = "verified";
  await button("重新检查").emit("click");
  assert.match(parent.textContent, /校验通过/);
  state.plan = { id: "empty", directory: state.root, present: 0 };
  await button("重新检查").emit("click");
  assert.match(parent.textContent, /服务器地图清单为空/);
  assert.doesNotMatch(parent.textContent, /地图已同步|广州增城/);
});

test("cloud sync waits for the affected version without offering a repair", async t => {
  const { parent, button, state } = await fixture(t);
  state.plan = { id: "sync", directory: state.root, present: 2, installed: [
    { id: "a", filename: "a.vpk", verification: "verified" },
    { id: "b", filename: "b.vpk", verification: "syncing" },
  ] };
  await button("检查地图").emit("click");
  const rows = findAll(parent, node => node.className === "safehouse-installed-row");
  assert.match(rows[0].textContent, /b.vpk.*服务器同步中.*重新检查/);
  assert.match(parent.textContent, /服务器同步中 1/);
  assert.doesNotMatch(parent.textContent, /从服务器下载|地图文件已齐全|需手动核对/);
});

test("a hash mismatch is local to the affected row and never triggers a replacement", async t => {
  const { parent, button, state } = await fixture(t);
  state.plan = { id: "hash", directory: state.root, present: 3, installed: [
    { id: "a", filename: "a.vpk", size: 12, verification: "verified" },
    { id: "b", filename: "b.vpk", size: 12, verification: "mismatch" },
    { id: "c", filename: "c.vpk", size: 12, verification: "unavailable" },
  ] };
  await button("检查地图").emit("click");
  const rows = findAll(parent, node => node.className === "safehouse-installed-row");
  assert.match(rows[0].textContent, /b.vpk.*校验不一致，需手动核对/);
  assert.match(rows[1].textContent, /c.vpk.*暂无法校验/);
  assert.match(rows[2].textContent, /a.vpk.*校验通过/);
  assert.doesNotMatch(parent.textContent, /地图已同步/);
  assert.deepEqual(state.started, []);
});

test("searching installed parts only filters the visible rows", async t => {
  const { parent, state, button } = await fixture(t);
  state.plan = { id: "parts", directory: state.root, present: 10, installed: Array.from({length:10}, (_, i) => ({
    id: String(100000000 + i), title: "同名地图", filename: `part-${i}.vpk`, size: 1024,
  })) };
  await button("检查地图").emit("click");
  const search = findAll(parent, node => node["aria-label"] === "搜索服务器地图")[0];
  for (const term of ["PART-5", "100000005"]) {
    search.value = term;
    await search.emit("input");
    assert.match(parent.textContent, /part-5.vpk/);
    assert.doesNotMatch(parent.textContent, /part-1.vpk/);
  }
  assert.equal(state.previewModes.length, 1);
  assert.deepEqual(state.started, []);
});

test("retry shows the server source and starts only the checked plan", async t => {
  const { parent, state, button } = await fixture(t);
  state.plan = { id: "server-retry", directory: state.root, failed_ids: ["part"],
    missing: [{ id: "part", workshop_id: "123456789", download_url: "https://example.test/d/part.vpk" }] };
  await button("预览变更").emit("click");
  assert.equal(button("同步地图").textContent, "重试服务器下载 1 个文件");
  assert.match(parent.textContent, /part.vpk.*来源：服务器/);
  assert.deepEqual(state.started, []);
  await button("同步地图").emit("click");
  assert.deepEqual(state.started, [["server-retry", true, false]]);
});

test("automatic verification can be turned off without starting failed downloads", async t => {
  const { parent, state, doc, page, button } = await fixture(t);
  page.className = "page-view active";
  state.plan = { id: "retry", directory: state.root, failed_ids: ["part"], missing: [{ id: "part" }] };
  await doc.emit("app:page-change", { detail: { page: "safehouse" } });
  assert.equal(button("同步地图").textContent, "重试下载 1 个文件");
  const verify = findAll(parent, node => node.id === "safehouse-verify-maps")[0];
  verify.checked = false;
  await verify.emit("change");
  await doc.emit("app:page-change", { detail: { page: "safehouse" } });
  assert.deepEqual(state.previewModes, []);
  assert.deepEqual(state.checks, [[false, true], [false, false]]);
  assert.deepEqual(state.started, []);
});

test("one sorted list, one confirmed repair, no bulk download or cleanup", async t => {
  const { parent, state, button } = await fixture(t);
  state.plan = { id: "mixed", directory: state.root, verify_map_contents: true,
    installed: [{ id: "ok", filename: "ok.vpk", size: 42, verification: "verified" },
      { id: "nohash", filename: "nohash.vpk", size: 42, verification: "unavailable" }],
    missing: [{ id: "new", size_bytes: 50 }, { id: "part2", size_bytes: 42, download_url: "https://example.test/d/part2.vpk" }],
    replacements: [{ name: "Part2.vpk", size: 42 }], cleanup: [{ name: "old.vpk" }] };
  await button("检查地图").emit("click");
  assert.equal(button("下载任务"), undefined);
  assert.ok(button("重新检查"));
  const rows = findAll(parent, node => node.className === "safehouse-installed-row");
  assert.equal(rows.length, 5);
  assert.match(rows[0].textContent, /Part2.vpk.*校验不一致.*从服务器下载/);
  assert.match(rows[1].textContent, /new.vpk.*Steam.*未下载/);
  assert.match(rows[2].textContent, /old.vpk.*服务器已移除/);
  assert.match(rows[3].textContent, /nohash.vpk.*暂无法校验/);
  assert.match(rows[4].textContent, /ok.vpk.*校验通过/);
  await button("从服务器下载").emit("click");
  assert.match(state.confirmation.title, /从服务器下载并替换/);
  assert.equal(state.repaired, undefined);
  assert.match(state.confirmation.message, /仅替换.*Part2.vpk.*回收站/);
  await state.confirmation.confirm();
  assert.deepEqual(state.repaired, ["mixed", "part2", true]);
  assert.deepEqual(state.started, []);
  await button("检查地图").emit("click");
  assert.deepEqual(state.previewModes.at(-1), [false, true]);
});

test("unrelated downloads allow single repair but consent cannot outlive the preview", async t => {
  const { state, button } = await fixture(t);
  state.plan = { id: "before", busy_downloads: true, missing: [{ id: "map", download_url: "https://example.test/d/map.vpk" }], replacements: [{ name: "map.vpk" }] };
  await button("检查地图").emit("click");
  assert.equal(button("从服务器下载").disabled, false);
  await button("从服务器下载").emit("click");
  assert.match(state.confirmation.message, /仅替换.*map.vpk/);
  state.plan = { id: "after" };
  await button("重新检查").emit("click");
  await state.confirmation.confirm();
  assert.equal(state.repaired, undefined);
});

test("one searchable list keeps filters and scroll, including hidden queue updates", async t => {
  const { parent, state, button } = await fixture(t);
  state.plan = { id: "mix", directory: state.root,
    missing: [{ id: "part10", title: "地图 Part 10" }, { id: "part2", title: "地图 Part 2" }, { id: "failed" }], failed_ids: ["failed"],
    in_progress: [{ id: "task", map_id: "queued", title: "下载地图", status: "pending" }],
    cleanup: [{ name: "old.vpk", title: "旧地图", workshop_id: "987654321" }],
    installed: [{ id: "ok", filename: "ok.vpk", verification: "verified" }] };
  await button("检查地图").emit("click");
  const rows = () => findAll(parent, n => n.className === "safehouse-installed-row");
  assert.deepEqual(rows().map(row => row.children[0].children[0].textContent), ["failed.vpk", "地图 Part 2", "地图 Part 10", "下载地图", "旧地图", "ok.vpk"]);
  await button("取消").emit("click");
  assert.equal(state.cancelled, "task");
  await button("待移除 1").emit("click");
  assert.ok(button("全部：下载 3 个，清理 1 个旧图"));
  await button("同步地图").emit("click");
  assert.match(state.confirmation.message, /筛选结果之外/);
  const search = findAll(parent, n => n["aria-label"] === "搜索服务器地图")[0];
  search.value = "987654321";
  await search.emit("input");
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  list.scrollTop = 84;
  await button("重新检查").emit("click");
  assert.equal(list.scrollTop, 84);
  assert.equal(search.value, "987654321");
  assert.equal(button("待移除 1")["aria-pressed"], "true");
  assert.equal(rows().length, 1);
  assert.match(rows()[0].textContent, /旧地图.*服务器已移除/);
  state.events.task_progress({ id: "task", status: "downloading", progress: 72 });
  search.value = "";
  await search.emit("input");
  await button("进行中 1").emit("click");
  assert.match(rows()[0].textContent, /queued.vpk.*72%/);
  assert.equal(button("取消").hidden, true);
  assert.deepEqual(state.started, []);
});

test("keep defaults to Workshop ID; retired protected files only appear in protection", async t => {
  const { parent, state, button, services } = await fixture(t);
  const name = "renamed.vpk";
  state.plan = { id: "before", cleanup: [{ name, title: "WASHER", workshop_id: "2859914637" }] };
  await button("检查地图").emit("click");
  state.plan = { id: "protected", present: 2, installed: [1, 2].map(i => ({ id: `part${i}`, filename: `part${i}.vpk`, verification: "verified" })),
    protected_cleanup: [{ id: name, title: "WASHER", protection: "local" }, { id: "other.vpk", protection: "filename" }] };
  await button("保留").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), ["2859914637"]);
  assert.doesNotMatch(parent.textContent, /WASHER|renamed.vpk|other.vpk|已保留|部分文件已跳过/);
  assert.match(parent.textContent, /地图校验通过.*全部 2.*正常 2/);
  assert.equal(button("同步地图").hidden, true);
  await button("保护名单").emit("click");
  assert.match(parent.textContent, /WASHER.*按工坊 ID.*2859914637.*renamed.vpk/);
  state.plan = { id: "after", cleanup: [{ name }] };
  await button("取消保护").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), []);
  await button("同步概览").emit("click");
  await button("检查地图").emit("click");
  assert.ok(button("清理旧图"));
  assert.deepEqual(state.started, []);
});

test("keep falls back to the filename, while active protected maps and pending cleanup conflicts remain visible", async t => {
  const { state, button, services, parent } = await fixture(t);
  state.plan = { id: "before", cleanup: [{ name: "local.vpk", workshop_id: "invalid" }] };
  await button("检查地图").emit("click");
  state.plan = { id: "after", unresolved: [{ id: "current", protection: "local" }], protected_cleanup: [
    { id: "local.vpk", protection: "filename" }, { id: "blocked.vpk", source_problem: "任务占用" }, { id: "server.vpk", protection: "server" }] };
  await button("保留").emit("click");
  assert.deepEqual(await services.GetServerMapSyncProtectedFiles(), ["local.vpk"]);
  assert.doesNotMatch(parent.textContent, /local.vpk/);
  assert.match(parent.textContent, /current.vpk.*管理保护/);
  assert.match(parent.textContent, /blocked.vpk.*任务占用/);
  assert.match(parent.textContent, /server.vpk.*已保护/);
  assert.equal(button("取消保护"), undefined);
});

test("download and retry are scoped to the selected file and manual source needs confirmation", async t => {
  const { state, button } = await fixture(t);
  state.plan = { id: "plan", cleanup: [{ name: "old.vpk" }], failed_ids: ["steam"], missing: [
    { id: "steam", workshop_id: "123456789" }, { id: "web", download_url: "https://example.test/web.vpk" }] };
  await button("检查地图").emit("click");
  await button("重试").emit("click");
  assert.deepEqual(state.single, ["plan", "steam", false]);
  await button("检查地图").emit("click");
  await button("下载").emit("click");
  assert.match(state.confirmation.message, /仅从服务器下载 web.vpk/);
  await state.confirmation.confirm();
  assert.deepEqual(state.single, ["plan", "web", true]);
  assert.deepEqual(state.started, []);
});

test("a changed preview keeps the library while refreshing and never replays a download", async t => {
  const { services, state, button, parent, message } = await fixture(t);
  state.plan = { id: "before", directory: state.root, missing: [{ id: "part" }, { id: "other" }] };
  await button("检查地图").emit("click");
  const search = findAll(parent, n => n["aria-label"] === "搜索服务器地图")[0];
  const list = findAll(parent, n => n.className === "safehouse-installed-list")[0];
  search.value = "part";
  await search.emit("input");
  list.scrollTop = 67;
  const original = list.children[0];
  let attempts = 0;
  services.DownloadServerMap = async () => {
    attempts++;
    throw "SYNC_PREVIEW_CHANGED: 服务器清单、本机文件或待处理任务已改变，请重新检查后执行";
  };
  const refresh = Promise.withResolvers();
  services.CheckServerMapSync = () => refresh.promise;
  const action = button("下载").emit("click");
  await Promise.resolve();
  assert.equal(list.children[0], original);
  assert.match(list.textContent, /part.vpk/);
  assert.ok(button("下载").disabled);
  assert.notEqual(message.dataset.state, "error");
  refresh.resolve({ ...state.plan, id: "after", missing: [{ id: "part", title: "New version" }] });
  await action;
  assert.equal(attempts, 1);
  assert.equal(search.value, "part");
  assert.equal(list.scrollTop, 67);
  assert.match(list.textContent, /New version/);
  assert.equal(button("下载").disabled, false);
  assert.match(message.textContent, /本次未执行/);
  assert.notEqual(message.dataset.state, "error");
});

test("failed refresh or submission keeps the last rows read-only, successful queueing keeps them too", async t => {
  const { services, state, button, parent, message } = await fixture(t);
  state.plan = { id: "ready", directory: state.root, missing: [{ id: "part" }] };
  await button("检查地图").emit("click");
  await button("下载").emit("click");
  assert.ok(button("下载").disabled);
  assert.match(parent.textContent, /part.vpk/);
  await button("检查地图").emit("click");
  services.DownloadServerMap = async () => { throw new Error("SYNC_PREVIEW_CHANGED: 预览已过期"); };
  services.CheckServerMapSync = async () => { throw new Error("网络超时"); };
  await button("下载").emit("click");
  assert.match(message.textContent, /网络超时/);
  assert.match(parent.textContent, /part.vpk/);
  assert.ok(button("下载").disabled);
  await button("检查地图").emit("click");
  services.DownloadServerMap = async () => { throw new Error("解析工坊缺图失败"); };
  await button("下载").emit("click");
  assert.match(message.textContent, /解析工坊缺图失败/);
  assert.match(parent.textContent, /part.vpk/);
  assert.ok(button("下载").disabled);
});

test("a locked sidecar marks the affected VPK and blocks stale actions until recheck", async t => {
  const { parent, state, button, services, message } = await fixture(t);
  services.RepairServerMap = async () => { throw new Error("文件「part.meta」正在被占用。请退出游戏"); };
  state.plan = { id: "lock", missing: [{ id: "part", download_url: "https://example.test/part.vpk" }], replacements: [{ name: "Part.vpk" }] };
  await button("检查地图").emit("click");
  await button("从服务器下载").emit("click");
  await state.confirmation.confirm();
  assert.match(message.textContent, /part.meta/);
  assert.match(parent.textContent, /Part.vpk.*文件被占用/);
  assert.equal(button("同步地图").disabled, true);
  await button("检查地图").emit("click");
  assert.equal(button("从服务器下载").disabled, false);
});

test("a paused download does not hide cleanup or a repair of another file", async t => {
  const { button, state, parent } = await fixture(t);
  state.plan = { id: "independent", busy_downloads: true, cleanup: [{ name: "old.vpk" }],
    in_progress: [{ id: "a", title: "主图", status: "paused" }],
    missing: [{ id: "part", download_url: "https://example.test/d/part.vpk" }], replacements: [{ name: "part.vpk" }] };
  await button("检查地图").emit("click");
  assert.ok(button("下载、替换并清理旧图"));
  assert.match(parent.textContent, /待替换 1 · 待移除 1 · 已暂停 1/);
  await button("继续").emit("click");
  assert.equal(state.resumed, "a");
  await button("从服务器下载").emit("click");
  await state.confirmation.confirm();
  assert.deepEqual(state.repaired, ["independent", "part", true]);
  assert.deepEqual(state.started, []);
});

test("queue controls and summary track progress-only transitions, retry and terminal states", async t => {
  const { button, state, parent } = await fixture(t);
  state.plan = { id: "queue", in_progress: [{ id: "a", title: "主图", status: "pending" }] };
  await button("检查地图").emit("click");
  const headline = findAll(parent, n => n.className === "safehouse-sync-headline")[0];
  assert.equal(headline.textContent, "排队中 1");
  await button("暂停").emit("click");
  assert.equal(state.paused, "a");
  state.events.task_updated({ id: "a", status: "paused" });
  await button("继续下载").emit("click");
  assert.equal(state.resumed, "a");
  state.events.task_progress({ id: "a", status: "downloading", progress: 32 });
  assert.equal(headline.textContent, "下载中 1");
  assert.equal(button("同步地图").hidden, true);
  state.events.task_updated({ id: "a", status: "downloading", notice: "正在重试", speed: "1 MB/s" });
  assert.equal(headline.textContent, "正在重试 1");
  assert.doesNotMatch(parent.textContent, /1 MB\/s|undefined/);
  for (const [status, label] of [["finalizing", "正在完成"], ["completed", "正在核对"], ["failed", "下载失败"], ["cancelled", "已取消"]]) {
    state.events.task_updated({ id: "a", status });
    assert.equal(headline.textContent, label + " 1");
    assert.equal(button("暂停").hidden, true);
  }
  assert.deepEqual(state.started, []);
});

test("post-download checks are not a download action or proof of verification", async t => {
  const { button, state, parent } = await fixture(t);
  const file = { id: "map", filename: "map.vpk" };
  state.plan = { id: "check", present: 1, installed: [file] };
  const headline = findAll(parent, n => n.className === "safehouse-sync-headline")[0];
  for (const [status, label] of [["checking", "正在校验 1"], ["unavailable", "本机已有，部分文件暂无法校验"],
    ["last_verified", "地图文件已齐全"], ["last_mismatch", "上次校验不一致 1"],
    ["", "地图文件已齐全"], ["verified", "地图校验通过"]]) {
    file.verification = status;
    await button("预览变更").emit("click");
    assert.equal(headline.textContent, label);
    if (status === "last_verified") assert.match(parent.textContent, /上次校验通过/);
    assert.equal(button("同步地图").hidden, true);
    assert.equal(button("从服务器下载"), undefined);
  }
  assert.deepEqual(state.started, []);
});
