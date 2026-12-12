import { workshopDeps } from "./deps.js";
import { downloadWorkshopInput } from "../downloads/workshop-modal.js";
import { openWorkshopDetail } from "./detail.js";
import { openBrowser } from "./list.js";
import { getCurrentPage } from "../../core/ui-shell.js";
import { getAPILineSnapshot, isCurrentAPILine, subscribeAPILineChange } from "../../core/api-line.js";

let pendingWorkshopOpen;

function cancelPendingWorkshopOpen() {
  pendingWorkshopOpen?.abort();
  pendingWorkshopOpen = null;
}

subscribeAPILineChange(cancelPendingWorkshopOpen);
document.addEventListener("app:page-change", (event) => {
  if (event.detail?.page !== "workshop") cancelPendingWorkshopOpen();
});

export async function handleProtocolParse(workshopId) {
  cancelPendingWorkshopOpen();
  workshopDeps.showNotification("已填入工坊 ID，请点击「解析」。", "info");
  return workshopDeps.openWorkshopParse(workshopId, { autoParse: false });
}

export async function handleProtocolDownload(workshopId) {
  console.log("处理协议下载:", workshopId);
  await downloadWorkshopInput(workshopId);
}

export async function handleProtocolWorkshop(workshopId) {
  cancelPendingWorkshopOpen();
  const controller = new AbortController();
  pendingWorkshopOpen = controller;
  const line = getAPILineSnapshot();
  const isCurrentOpen = () => !controller.signal.aborted &&
    pendingWorkshopOpen === controller && isCurrentAPILine(line) && getCurrentPage() === "workshop";

  const fileDetailModal = document.getElementById("file-detail-modal");
  if (fileDetailModal && !fileDetailModal.classList.contains("hidden")) {
    workshopDeps.closeModal();
  }

  workshopDeps.showNotification(`正在打开工坊: ${workshopId}`, "info");
  openBrowser();

  try {
    if (!isCurrentOpen()) return;
    await waitForLayout(controller.signal);
    if (!isCurrentOpen()) return;
    return await openWorkshopDetail({ publishedfileid: workshopId });
  } finally {
    if (pendingWorkshopOpen === controller) pendingWorkshopOpen = null;
    controller.abort();
  }
}


function waitForLayout(signal) {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve();
    const finish = () => {
      clearTimeout(timeout);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timeout = setTimeout(finish, 500);
    signal.addEventListener("abort", finish, { once: true });
  });
}
