import assert from "node:assert/strict";
import test from "node:test";
import { mountSafehouseView } from "../src/js/features/safehouse/safehouse-view.js";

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
  t.mock.method(globalThis, "setInterval", (callback) => { timer.callback = callback; return 1; });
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
    EventsOn: (name, fn) => { state.events[name] = fn; return () => delete state.events[name]; },
    CheckServerMapSync: async (...args) => {
      state.checks.push(args);
      return structuredClone(state.plan || { id: "auto", directory: state.root, present: 1 });
    },
    ResumeDownloadTask: async id => { state.resumed = id; },
    PauseDownloadTask: async id => { state.paused = id; },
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
    GetCommunityServerStatuses: async () => {
      state.statusCalls++;
      return { servers: [{ id: "cd", online: true, players: 4, max_players: 8, map_title: "Test campaign" }] };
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

test("safehouse requires a preview and keeps cleanup optional with folded details", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  assert.equal(button("同步地图").disabled, true);
  await button("同步地图").emit("click");
  assert.equal(state.started.length, 0);
  await button("预览变更").emit("click");
  assert.equal(button("同步地图").disabled, false);
  assert.ok(button("下载并清理旧图"));
  const details = findAll(parent, (node) => node.tagName === "details");
  assert.equal(details.length, 1);
  assert.equal(details[0].open, false);
  assert.match(details[0].textContent, /Old campaign · old\.vpk · 512 B/);
  assert.match(parent.textContent, /Missing campaign.*未下载/);
  const cleanup = findAll(parent, (node) => node.type === "checkbox")[0];
  cleanup.checked = false;
  await cleanup.emit("change");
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
  const { state, source, button } = await fixture(t);
  await button("预览变更").emit("click");
  source.value = "https://example.org";
  await source.emit("input");
  assert.equal(button("同步地图").disabled, true);
  assert.equal(button("预览变更").disabled, true);
  await button("保存").emit("click");
  assert.equal(state.config.mapSyncServer, "example.org");
  assert.equal(button("预览变更").disabled, false);
  assert.equal(button("同步地图").disabled, true);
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
  assert.equal(state.statusCalls, 1);
  page.className = "page-view";
  timer.callback();
  assert.equal(state.statusCalls, 1);
  const connect = findAll(parent, (node) => node.tagName === "button" && node.textContent === "加入服务器");
  await connect[0].emit("click");
  await connect[1].emit("click");
  assert.deepEqual(state.connected, ["cd.fastbot.top", "gd.fastbot.top"]);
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
    await button(missing.length ? "下载并清理旧图" : "清理旧图").emit("click");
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
  assert.equal(rows.length, 4);
  assert.match(rows[0].textContent, /Part2.vpk.*校验不一致.*从服务器下载/);
  assert.match(rows[1].textContent, /new.vpk.*Steam.*未下载/);
  assert.match(rows[2].textContent, /nohash.vpk.*暂无法校验/);
  assert.match(rows[3].textContent, /ok.vpk.*校验通过/);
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

test("a paused download does not hide cleanup or a repair of another file", async t => {
  const { button, state, parent } = await fixture(t);
  state.plan = { id: "independent", busy_downloads: true, cleanup: [{ name: "old.vpk" }],
    in_progress: [{ id: "a", title: "主图", status: "paused" }],
    missing: [{ id: "part", download_url: "https://example.test/d/part.vpk" }], replacements: [{ name: "part.vpk" }] };
  await button("检查地图").emit("click");
  assert.ok(button("下载、替换并清理旧图"));
  assert.match(parent.textContent, /待下载 1 · 待清理 1 · 已暂停 1/);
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
