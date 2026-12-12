import { updateConfigCache } from "../../core/config.js";

function element(tag, className, text) {
  const node = document.createElement(tag);
  node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

export function appendDownloadSettings(layout, { getConfig, SetMaxConcurrentDownloads, showError }) {
  const sidebar = layout.querySelector(".settings-sidebar");
  const track = layout.querySelector(".settings-panels-track");
  const nav = element("button", "settings-nav-item", "下载设置");
  nav.dataset.panel = "downloads";
  sidebar.insertBefore(nav, sidebar.querySelector('[data-panel="updates"]'));
  const panel = element("div", "settings-panel");
  panel.id = "settings-panel-downloads";
  const card = element("div", "setting-card");
  const row = element("div", "setting-row");
  const info = element("div", "setting-row-info");
  const label = element("label", "setting-row-label", "最大同时下载数量");
  const input = element("input", "settings-download-limit");
  input.id = label.htmlFor = "settings-max-concurrent-downloads";
  input.type = "number";
  input.min = "0";
  input.step = "1";
  input.value = String(getConfig().maxConcurrentDownloads ?? 5);
  const desc = element("div", "setting-row-desc", "默认 5 个文件，0 表示不限制");
  desc.id = "settings-download-limit-description";
  input.setAttribute("aria-describedby", desc.id);
  input.addEventListener("keydown", (event) => {
    if (event.key === "Enter") input.blur();
  });
  input.addEventListener("change", async () => {
    const n = Number(input.value);
    if (!input.value.trim() || !Number.isSafeInteger(n) || n < 0) {
      input.value = String(getConfig().maxConcurrentDownloads);
      showError("请输入 0 或正整数，0 表示不限制");
      return;
    }
    input.disabled = true;
    try {
      await SetMaxConcurrentDownloads(n);
      updateConfigCache({ maxConcurrentDownloads: n });
    } catch (error) {
      showError(`保存下载设置失败：${error}`);
    } finally {
      input.value = String(getConfig().maxConcurrentDownloads);
      input.disabled = false;
    }
  });
  info.append(label, desc);
  row.append(info, input);
  card.append(element("div", "setting-card-title", "下载队列"), row);
  panel.append(card);
  track.append(panel);
}
