package app

import (
	"errors"
	"slices"
	"strings"

	"vpk-manager/internal/platform/protocol"
)

type ServerMapSyncProtectionCandidate struct {
	Value   string   `json:"value"`
	Matches []string `json:"matches"`
}

func syncFileProtected(rules []string, filename, workshopID string) bool {
	return slices.ContainsFunc(rules, func(rule string) bool {
		return strings.EqualFold(rule, filename) || (workshopID != "" && rule == workshopID)
	})
}

func protectedSyncFilenames(local []ServerSyncLocal, rules []string) map[string]bool {
	protected := make(map[string]bool)
	for _, file := range local {
		if syncFileProtected(rules, file.Name, file.WorkshopID) {
			protected[strings.ToLower(file.Name)] = true
		}
	}
	return protected
}

func syncTargetProtected(rules []string, local map[string]bool, target, filename, workshopID string) bool {
	return syncFileProtected(rules, target, workshopID) || syncFileProtected(rules, filename, "") ||
		local[strings.ToLower(filename)] || local[strings.ToLower(target)]
}

// Keep explicit filenames suffixed so an existing numeric VPK rule is never
// reinterpreted as a Workshop rule. Bare IDs and filenames share the same list.
func normalizeSyncProtectionRule(input string) (string, error) {
	value := strings.TrimSpace(input)
	if protocol.IsValidWorkshopID(value) {
		return strings.TrimLeft(value, "0"), nil
	}
	if value == "" {
		return "", errors.New("请输入工坊 ID 或 VPK 文件名")
	}
	if !strings.HasSuffix(strings.ToLower(value), ".vpk") {
		value += ".vpk"
	}
	if !validServerMapFilename(value) {
		return "", errors.New("请输入工坊 ID 或 VPK 文件名，例如 example.vpk")
	}
	return value, nil
}

func (a *App) PreviewServerMapSyncProtection(input string) ([]ServerMapSyncProtectionCandidate, error) {
	value, err := normalizeSyncProtectionRule(input)
	if err != nil {
		return nil, err
	}
	var local []ServerSyncLocal
	if root := a.GetRootDirectory(); root != "" {
		local, err = scanSyncLocal(root)
		if err != nil {
			return nil, err
		}
	}
	options := []ServerMapSyncProtectionCandidate{{Value: value, Matches: []string{}}}
	numericInput := protocol.IsValidWorkshopID(value)
	filenameOption := ServerMapSyncProtectionCandidate{Value: strings.TrimSpace(input) + ".vpk", Matches: []string{}}
	for _, file := range local {
		if syncFileProtected([]string{value}, file.Name, file.WorkshopID) {
			options[0].Matches = append(options[0].Matches, file.Name)
		}
		if numericInput && strings.EqualFold(file.Name, filenameOption.Value) {
			filenameOption.Matches = append(filenameOption.Matches, file.Name)
		}
	}
	if len(filenameOption.Matches) > 0 {
		options = append(options, filenameOption)
	}
	return options, nil
}

func (a *App) GetServerMapSyncProtectedFiles() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]string{}, a.mapSyncProtectedFiles...)
}

func (a *App) SetServerMapSyncFileProtected(input string, protected bool) ([]string, error) {
	rule, err := normalizeSyncProtectionRule(input)
	if err != nil {
		return nil, err
	}

	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	syncFinalizeMu.Lock()
	defer syncFinalizeMu.Unlock()
	a.configWriteMu.Lock()
	defer a.configWriteMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()

	config := a.snapshotConfigLocked()
	if protected {
		if !syncFileProtected(config.MapSyncProtectedFiles, rule, "") {
			config.MapSyncProtectedFiles = append(config.MapSyncProtectedFiles, rule)
			slices.Sort(config.MapSyncProtectedFiles)
		}
	} else {
		config.MapSyncProtectedFiles = slices.DeleteFunc(config.MapSyncProtectedFiles, func(name string) bool {
			return strings.EqualFold(name, rule)
		})
	}
	if err := a.writeConfigFileLocked(config); err != nil {
		return nil, err
	}
	a.mapSyncProtectedFiles = config.MapSyncProtectedFiles
	a.mapSyncPlan = nil
	return append([]string{}, a.mapSyncProtectedFiles...), nil
}
