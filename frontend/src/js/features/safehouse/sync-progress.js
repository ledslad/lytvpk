import { formatSyncBytes } from "./presets.js";

const labels = {
  pending: "排队中", selecting_ip: "准备下载", downloading: "下载中", paused: "已暂停",
  pausing: "正在暂停", cancelling: "正在取消", failing: "正在结束", finalizing: "正在完成",
  completed: "正在核对", cancelled: "已取消", failed: "下载失败", retrying: "正在重试",
};

function transferLabel(task) {
  if (task.status === "downloading" && /重试|恢复下载/.test(task.notice || "")) return labels.retrying;
  return labels[task.status] || "准备下载";
}

export function transferSummary(tasks) {
  const counts = new Map();
  for (const task of tasks) {
    const label = transferLabel(task);
    counts.set(label, (counts.get(label) || 0) + 1);
  }
  return Array.from(counts, ([label, count]) => `${label} ${count}`).join(" · ");
}

function remaining(task) {
  const match = /^(\d+(?:\.\d+)?) ([KMG]?)B\/s$/.exec(task.speed || "");
  if (!match || !Number(match[1]) || task.total_size <= task.downloaded_size) return "";
  const rate = Number(match[1]) * 1024 ** ["", "K", "M", "G"].indexOf(match[2]);
  const seconds = Math.ceil((task.total_size - task.downloaded_size) / rate);
  if (seconds >= 3600) return `约 ${Math.floor(seconds / 3600)} 小时 ${Math.ceil(seconds % 3600 / 60)} 分钟`;
  return seconds < 60 ? `约 ${seconds} 秒` : `约 ${Math.ceil(seconds / 60)} 分钟`;
}

export function createMapProgress(element, button, onAction, onCancel) {
  const rows = new Map();
  function update(event) {
    const row = rows.get(event.id);
    if (!row) return;
    const previous = transferLabel(row.task);
    const task = Object.assign(row.task, event);
    if (event.status && !event.notice) task.notice = "";
    const percent = Math.max(0, Math.min(100, Number(task.progress) || 0));
    const downloading = task.status === "downloading";
    const paused = task.status === "paused";
    const label = transferLabel(task);
    const retrying = label === labels.retrying;
    const changed = previous !== label;
    row.status.textContent = label + (downloading || paused ? ` · ${percent}%` : "");
    row.progress.hidden = !downloading && !paused;
    row.progress.value = percent;
    row.info.textContent = [task.total_size > 0 && `${formatSyncBytes(task.downloaded_size)} / ${formatSyncBytes(task.total_size)}`,
      downloading && !retrying && task.speed, downloading && !retrying && remaining(task), task.notice].filter(Boolean).join("　");
    row.action.hidden = !(paused || downloading || task.status === "pending" || task.status === "selecting_ip");
    row.action.textContent = paused ? "继续" : "暂停";
    row.action.setAttribute("aria-label", row.action.textContent + " " + row.name);
    row.cancel.hidden = task.status !== "pending";
    return changed;
  }
  function attach(entry, controls, task, local) {
    const name = task.map_id || task.title;
    const status = element("span", "safehouse-transfer-status");
    const progress = element("progress");
    progress.max = 100;
    progress.setAttribute("aria-label", name);
    const info = element("small", "safehouse-transfer-info");
    const action = button("", () => onAction(task.id, task.status === "paused"));
    const cancel = button("取消", () => onCancel(task.id));
    cancel.setAttribute("aria-label", `取消排队 ${name}`);
    local.append(status);
    controls.append(action, cancel);
    entry.append(progress, info);
    rows.set(task.id, { task, name, status, progress, info, action, cancel });
    update(task);
  }
  function setBusy(value) {
    for (const row of rows.values()) row.action.disabled = row.cancel.disabled = value;
  }
  return { attach, clear: () => rows.clear(), update, setBusy };
}
