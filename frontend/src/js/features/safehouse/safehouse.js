import "../../../css/app/community-sync.css";
import {
  ConnectToServer, GetCommunityServerStatuses, GetRootDirectory,
  PreviewServerMapSync, StartServerMapSync, RestoreLastServerMapSync,
  PreviewServerMapSyncTrash, ClearServerMapSyncTrash,
  GetServerMapSyncProtectedFiles, GetServerMapSyncProtectionDetails, LookupServerMapSyncProtectionWorkshop,
  PreviewServerMapSyncProtection, SetServerMapSyncProtectionRule,
} from "../../../../wailsjs/go/app/App";
import { BrowserOpenURL } from "../../../../wailsjs/runtime/runtime";
import { getConfig, saveConfig } from "../../core/config.js";
import { switchAppPage } from "../../core/ui-shell.js";
import { mountSafehouseView } from "./safehouse-view.js";
import { showConfirmModal } from "../modals/confirm.js";
import { appState } from "../state.js";

export function mountSafehousePage() {
  return mountSafehouseView(document.getElementById("safehouse-page-content"), {
    ConnectToServer, GetCommunityServerStatuses, GetRootDirectory,
    PreviewServerMapSync, StartServerMapSync, RestoreLastServerMapSync,
    PreviewServerMapSyncTrash, ClearServerMapSyncTrash, showConfirmModal,
    GetServerMapSyncProtectedFiles, GetServerMapSyncProtectionDetails, LookupServerMapSyncProtectionWorkshop,
    PreviewServerMapSyncProtection, SetServerMapSyncProtectionRule,
    getLocalProtectionFiles: () => appState.vpkFiles.filter((file) => file.location === "root"),
    BrowserOpenURL, getConfig, saveConfig, switchAppPage,
  });
}
