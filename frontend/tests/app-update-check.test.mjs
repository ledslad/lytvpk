import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import vm from "node:vm";

const updateSource = await readFile(new URL("../src/js/features/update/updates.js", import.meta.url), "utf8");
const startupSource = await readFile(new URL("../src/js/features/app-runtime.js", import.meta.url), "utf8");
const available = { has_update: true, current_ver: "2.12.5", latest_ver: "2.12.6" };

function harness(options = {}) {
  const timers = new Map();
  const prompts = [];
  const config = { ...options };
  const notifications = { textContent: "", classList: { add() {}, remove() {} } };
  const button = { textContent: "立即检查", disabled: false };
  const response = Promise.withResolvers();
  let id = 0;
  let requests = 0;
  const addTimer = (run, delay) => {
    timers.set(++id, { run, delay });
    return id;
  };
  const context = vm.createContext({
    document: {
      getElementById(name) {
        if (name === "settings-app-update-check") return button;
        if (name === "settings-app-update-status") return notifications;
        return null;
      },
    },
    setTimeout: addTimer,
    setInterval: addTimer,
    clearTimeout: (id) => timers.delete(id),
    clearInterval: (id) => timers.delete(id),
    console,
    prefs: config,
    response,
    prompts,
    onRequest: () => { requests++; },
  });
  const index = updateSource.indexOf("export async function showUpdateModal(");
  vm.runInContext(updateSource.slice(0, index).replaceAll("export ", "") + `
    configureUpdates({
      getConfig: () => prefs,
      updateConfigCache: (next) => Object.assign(prefs, next),
      SetAppUpdateCheckEnabled: async () => {},
      CheckUpdate: () => { onRequest(); return response.promise; },
    });
    async function showUpdateModal(info) {
      promptedVersion = info.latest_ver;
      prompts.push(info.latest_ver);
    }
    async function showMessageModal() {}
    globalThis.controls = { startAppUpdateChecks, setAppUpdateCheckEnabled, manualCheckUpdate };
  `, context);
  return { controls: context.controls, timers, prompts, response, notifications, button, requestCount: () => requests };
}

test("app startup schedules update checks and only prompts once per version", async () => {
  assert.match(startupSource, /async function initializeApp\(\)\s*\{[\s\S]*?startAppUpdateChecks\(\);/);
  const h = harness();
  h.controls.startAppUpdateChecks();
  const [startup, periodic] = h.timers.values();
  assert.equal(startup.delay, 5000);
  assert.equal(periodic.delay, 3600000);
  h.response.resolve(available);
  await startup.run();
  await periodic.run();
  assert.equal(h.requestCount(), 2);
  assert.deepEqual(h.prompts, [available.latest_ver]);
});

test("disabling background checks suppresses an in-flight prompt and allows a manual check", async () => {
  const h = harness();
  h.controls.startAppUpdateChecks();
  const [startup] = h.timers.values();
  const checking = startup.run();
  await h.controls.setAppUpdateCheckEnabled(false);
  assert.equal(h.timers.size, 0);
  const manual = h.controls.manualCheckUpdate({ buttonId: "settings-app-update-check", statusId: "settings-app-update-status" });
  h.response.resolve(available);
  await Promise.all([checking, manual]);
  assert.equal(h.requestCount(), 1);
  assert.deepEqual(h.prompts, [available.latest_ver]);
  assert.match(h.notifications.textContent, /发现新版本/);
  assert.equal(h.button.textContent, "立即检查");
  await h.controls.setAppUpdateCheckEnabled(true);
  assert.equal(h.timers.size, 2);
});

test("a saved disabled preference skips startup and an ignored version skips automatic prompts", async () => {
  const disabled = harness({ appUpdateCheckDisabled: true });
  disabled.controls.startAppUpdateChecks();
  assert.equal(disabled.timers.size, 0);

  const ignored = harness({ ignoredVersion: available.latest_ver });
  ignored.controls.startAppUpdateChecks();
  ignored.response.resolve(available);
  await ignored.timers.values().next().value.run();
  assert.deepEqual(ignored.prompts, []);
});
