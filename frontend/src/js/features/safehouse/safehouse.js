import "../../../css/app/community-sync.css";
import "../../../css/app/safehouse-library.css";
import { handleProtocolWorkshop } from "../workshop/protocol.js";
import {
  ConnectToServer, GetCommunityServerStatus, GetCommunityMapProgress, GetRootDirectory, GetSyncMapCover, DownloadServerMapGroup,
  StreamServerMapSync, RepairServerMap, DownloadServerMap, ResumeDownloadTask, PauseDownloadTask, ConfirmPauseDownloadTask, CancelDownloadTask,
  StartServerMapSync, RestoreServerMapSyncTrashAll, RestoreServerMapSyncTrashEntry,
  PreviewServerMapSyncTrash, ClearServerMapSyncTrash,
  GetServerMapSyncProtectedFiles, GetServerMapSyncProtectionDetails, LookupServerMapSyncProtectionWorkshop,
  PreviewServerMapSyncProtection, SetServerMapSyncProtectionRule,
} from "../../../../wailsjs/go/app/App";
import { BrowserOpenURL, EventsOn } from "../../../../wailsjs/runtime/runtime";
import { getConfig, saveConfig } from "../../core/config.js";
import { mountSafehouseView } from "./safehouse-view.js";
import { showConfirmModal } from "../modals/confirm.js";
import { appState } from "../state.js";
import { renderFileList } from "../file-list/render.js";

export function mountSafehousePage() {
  return mountSafehouseView(document.getElementById("safehouse-page-content"), {
    ConnectToServer, GetCommunityServerStatus, GetCommunityMapProgress, GetRootDirectory,
    GetSyncMapCover, DownloadServerMapGroup, openWorkshop: handleProtocolWorkshop,
    StreamServerMapSync, RepairServerMap, DownloadServerMap, ResumeDownloadTask, PauseDownloadTask, ConfirmPauseDownloadTask, CancelDownloadTask, EventsOn,
    StartServerMapSync, RestoreServerMapSyncTrashAll, RestoreServerMapSyncTrashEntry,
    PreviewServerMapSyncTrash, ClearServerMapSyncTrash, showConfirmModal,
    GetServerMapSyncProtectedFiles, GetServerMapSyncProtectionDetails, LookupServerMapSyncProtectionWorkshop,
    PreviewServerMapSyncProtection, SetServerMapSyncProtectionRule,
    onProtectionChanged: (rules) => {
      appState.syncProtectionRules = new Set(rules.map((rule) => rule.toLowerCase()));
      renderFileList();
    },
    getLocalProtectionFiles: () => appState.vpkFiles.filter((file) => file.location === "root"),
    BrowserOpenURL, getConfig, saveConfig,
  });
}
