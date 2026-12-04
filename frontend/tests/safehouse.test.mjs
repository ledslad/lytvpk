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
  const services = {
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
    StartServerMapSync: async (...args) => { state.started.push(args); return { queued: 1, quarantined: 0 }; },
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
    switchAppPage: () => {}, BrowserOpenURL: () => {},
  };
  const mounted = mountSafehouseView(parent, services);
  await mounted.updateContext();
  const button = (label) => findAll(parent, (node) => node.tagName === "button" && node.textContent === label)[0];
  const source = findAll(parent, (node) => node.id === "safehouse-sync-source")[0];
  const message = findAll(parent, (node) => node.className === "community-sync-message")[0];
  return { parent, page, doc, state, services, mounted, button, source, message, timer };
}

test("local protection can be added and removed and invalidates a sync preview", async (t) => {
  const { parent, button, message } = await fixture(t);
  await button("预览变更").emit("click");
  await button("本机保护白名单").emit("click");
  assert.ok(findAll(parent, (node) => node["aria-label"] === "搜索保护名单")[0].hidden);
  const filename = findAll(parent, (node) => node["aria-label"] === "工坊 ID 或 VPK 文件名")[0];
  filename.value = "private";
  await filename.emit("input");
  assert.equal(button("添加保护").disabled, false);
  await filename.parent.emit("submit", { preventDefault() {} });
  assert.equal(filename.value, "");
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /重新预览/);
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
  await button("本机保护白名单").emit("click");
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
  await button("本机保护白名单").emit("click");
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
  await button("本机保护白名单").emit("click");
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

test("server allowlist disables the existing cleanup choice", async (t) => {
  const { parent, state, button, message } = await fixture(t);
  state.plan = { id: "approved", server: "cd.fastbot.top", directory: state.root, allowlist_enabled: true, missing: [{ id: "map" }] };
  await button("预览变更").emit("click");
  assert.equal(findAll(parent, (node) => node.type === "checkbox")[0].disabled, true);
  assert.match(message.textContent, /服务器已启用同步白名单/);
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
  const details = findAll(parent, (node) => node.tagName === "details");
  assert.equal(details.length, 2);
  assert.equal(details[0].open, true);
  assert.equal(details[1].open, false);
  assert.match(details[1].textContent, /Old campaign · old\.vpk · 512 B/);
  const cleanup = findAll(parent, (node) => node.type === "checkbox")[0];
  cleanup.checked = false;
  await button("同步地图").emit("click");
  assert.equal(state.confirmation, null);
  assert.deepEqual(state.started, [["preview-1", false, false]]);
  assert.equal(button("同步地图").disabled, true);
  assert.match(message.textContent, /已提交 1 个下载任务.*查看下载任务/);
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
  assert.ok(findAll(parent, (node) => node.tagName === "summary" && node.textContent.includes("网站地图旧版")).length);
  await button("同步地图").emit("click");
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
  assert.deepEqual(state.previewModes, [[false, false], [true, false]]);
  await button("同步地图").emit("click");
  assert.equal(state.confirmation, null);
  assert.deepEqual(state.started, [["server-only", true, false]]);
});

test("map verification selects server downloads and requires a fresh preview", async (t) => {
  const { state, parent, button } = await fixture(t);
  await button("预览变更").emit("click");
  const checkbox = findAll(parent, (node) => node.id === "safehouse-verify-maps")[0];
  checkbox.checked = true;
  await checkbox.emit("change");
  assert.equal(button("同步地图").disabled, true);
  await button("预览变更").emit("click");
  assert.deepEqual(state.previewModes, [[false, false], [true, true]]);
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
  test(`sync skips extra confirmation for ${name} even with unresolved website maps and cleanup`, async (t) => {
    const { state, button } = await fixture(t);
    state.plan = {
      id: "plain-plan", server: "cd.fastbot.top", directory: state.root,
      missing, cleanup: [{ name: "old.vpk" }], present: 4,
      unresolved: [{ id: "manual", size_bytes: 200 }],
    };
    await button("预览变更").emit("click");
    await button("同步地图").emit("click");
    assert.equal(state.confirmation, null);
    assert.deepEqual(state.started, [["plain-plan", true, false]]);
  });
}
