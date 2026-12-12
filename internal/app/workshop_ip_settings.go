package app

import (
	"context"
	"errors"
	"log"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"vpk-manager/internal/network"

	"github.com/panjf2000/ants/v2"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// WorkshopIPSettings is persisted and applied as one configuration update.
type WorkshopIPSettings struct {
	Enabled  bool   `json:"enabled"`
	FixedIP  string `json:"fixedIP"`
	Operator string `json:"operator"`
}

type workshopIPSettingsSelector interface {
	ApplySettings(enabled bool, fixedIP, operator string)
	RefreshRouteContext(context.Context, bool, func()) (network.IPOption, error)
}

type workshopIPSelectionPolicy uint8

const (
	workshopIPSelectionNone workshopIPSelectionPolicy = iota
	workshopIPSelectionOnChange
	workshopIPSelectionOnEnable
)

func normalizeWorkshopIPSettings(settings WorkshopIPSettings) (WorkshopIPSettings, error) {
	settings.FixedIP = strings.TrimSpace(settings.FixedIP)
	if settings.FixedIP != "" {
		address, err := netip.ParseAddr(settings.FixedIP)
		if err != nil || address.Zone() != "" {
			return WorkshopIPSettings{}, errors.New("请输入单个有效的 IPv4 或 IPv6 地址")
		}
		settings.FixedIP = address.Unmap().String()
	}
	operator, err := normalizeWorkshopIPOperator(settings.Operator)
	settings.Operator = operator
	return settings, err
}

func normalizeWorkshopIPOperator(operator string) (string, error) {
	switch operator = strings.TrimSpace(operator); operator {
	case "", "电信", "移动", "联通":
		return operator, nil
	default:
		return "", errors.New("请选择电信、移动、联通或不指定运营商")
	}
}

func (a *App) workshopIPSettingsLocked() WorkshopIPSettings {
	return WorkshopIPSettings{Enabled: a.workshopPreferredIP, FixedIP: a.workshopFixedIP, Operator: a.workshopIPOperator}
}

func (a *App) GetWorkshopIPStatus() network.IPRouteStatus {
	return network.GlobalIPSelector.RouteStatus()
}

func (a *App) RefreshWorkshopIP() error {
	settings := a.GetWorkshopIPSettings()
	if !settings.Enabled || settings.FixedIP != "" {
		return errors.New("请先开启自动优选")
	}
	return a.queueWorkshopIPSelection(settings, network.GlobalIPSelector, true)
}

func (a *App) saveWorkshopRoute() {
	if a.configDir == "" {
		return
	}
	if err := network.GlobalIPSelector.SaveRoute(filepath.Join(a.configDir, "workshop-route.json")); err != nil {
		log.Printf("保存优选线路缓存失败: %v", err)
	}
}

func (a *App) startWorkshopRouteMonitor() {
	settings := a.GetWorkshopIPSettings()
	if settings.Enabled && settings.FixedIP == "" && a.configDir != "" {
		if err := network.GlobalIPSelector.RestoreRoute(filepath.Join(a.configDir, "workshop-route.json")); err != nil {
			log.Printf("读取优选线路缓存失败: %v", err)
		}
	}
	a.startWorkshopIPSelection()
	ctx := a.ctx
	if ctx == nil {
		return
	}
	var check func()
	check = func() {
		if ctx.Err() != nil {
			return
		}
		current := a.GetWorkshopIPSettings()
		if current.Enabled && current.FixedIP == "" && a.GetWorkshopIPStatus().State == "idle" {
			a.startWorkshopIPSelection()
		}
		time.AfterFunc(time.Minute, check)
	}
	time.AfterFunc(time.Minute, check)
}

func (a *App) GetWorkshopIPSettings() WorkshopIPSettings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.workshopIPSettingsLocked()
}

func (a *App) SetWorkshopIPSettings(settings WorkshopIPSettings) error {
	return a.saveWorkshopIPSettings(func(WorkshopIPSettings) WorkshopIPSettings {
		return settings
	}, workshopIPSelectionOnChange, network.GlobalIPSelector)
}

func (a *App) ReselectWorkshopIP() error {
	a.mu.RLock()
	settings := a.workshopIPSettingsLocked()
	appCtx := a.ctx
	a.mu.RUnlock()
	if !settings.Enabled || settings.FixedIP != "" {
		return errors.New("请先开启自动优选 IP")
	}
	return a.runWorkshopIPSelection(appCtx, settings, network.GlobalIPSelector, true)
}

func (a *App) runWorkshopIPSelection(appCtx context.Context, expected WorkshopIPSettings, selector workshopIPSettingsSelector, force bool) error {
	ctx := appCtx
	if ctx == nil {
		ctx = context.Background()
	}
	started := false
	_, err := selector.RefreshRouteContext(ctx, force, func() {
		started = true
		if appCtx != nil && appCtx.Err() == nil {
			runtime.EventsEmit(appCtx, "ip_selection_start", nil)
		}
	})
	if started && ctx.Err() == nil {
		if selector == network.GlobalIPSelector && a.GetWorkshopIPSettings() == expected {
			a.saveWorkshopRoute()
		}
		if appCtx != nil {
			runtime.EventsEmit(appCtx, "ip_selection_end", nil)
		}
	}
	return err
}

// The updater runs under both configuration locks so legacy single-field calls
// cannot restore obsolete settings.
func (a *App) saveWorkshopIPSettings(update func(WorkshopIPSettings) WorkshopIPSettings, policy workshopIPSelectionPolicy, selector workshopIPSettingsSelector) error {
	a.configWriteMu.Lock()
	a.mu.Lock()
	previous := a.workshopIPSettingsLocked()
	settings, err := normalizeWorkshopIPSettings(update(previous))
	if err != nil {
		a.mu.Unlock()
		a.configWriteMu.Unlock()
		return err
	}
	snapshot := a.snapshotConfigLocked()
	snapshot.WorkshopPreferredIP = &settings.Enabled
	snapshot.WorkshopFixedIP = &settings.FixedIP
	snapshot.WorkshopIPOperator = settings.Operator
	if snapshot.MigrationVersion < configMigrationVersion {
		snapshot.MigrationVersion = configMigrationVersion
	}
	if err := a.writeConfigFileLocked(snapshot); err != nil {
		a.mu.Unlock()
		a.configWriteMu.Unlock()
		return errors.New("保存优选 IP 设置失败，请重试")
	}
	a.workshopPreferredIP = settings.Enabled
	a.workshopFixedIP = settings.FixedIP
	a.workshopIPOperator = settings.Operator
	a.migrationVersion = snapshot.MigrationVersion
	if previous != settings {
		selector.ApplySettings(settings.Enabled, settings.FixedIP, settings.Operator)
	}
	a.mu.Unlock()
	a.configWriteMu.Unlock()

	startAuto := settings.Enabled && settings.FixedIP == "" &&
		policy == workshopIPSelectionOnChange && previous != settings
	if policy == workshopIPSelectionOnEnable && settings.Enabled {
		a.startWorkshopIPSelectionWithSelector(selector)
	} else if startAuto {
		a.queueWorkshopIPSelection(settings, selector, false)
	}
	return nil
}

// startWorkshopIPSelection also serves startup callers. The saved fixed IP has
// already been applied synchronously; background work never reapplies old values.
func (a *App) startWorkshopIPSelection() {
	a.startWorkshopIPSelectionWithSelector(network.GlobalIPSelector)
}

func (a *App) startWorkshopIPSelectionWithSelector(selector workshopIPSettingsSelector) {
	settings := a.GetWorkshopIPSettings()
	if !settings.Enabled {
		return
	}
	if settings.FixedIP == "" {
		a.queueWorkshopIPSelection(settings, selector, false)
		return
	}
	// Startup has always notified the UI when a saved fixed address is ready.
	// Do not reapply it here: another successful save may already be newer.
	a.mu.RLock()
	ctx := a.ctx
	a.mu.RUnlock()
	if ctx != nil && ctx.Err() == nil {
		runtime.EventsEmit(ctx, "ip_selection_end", nil)
	}
}

func (a *App) queueWorkshopIPSelection(expected WorkshopIPSettings, selector workshopIPSettingsSelector, force bool) error {
	a.mu.RLock()
	pool := a.goroutinePool
	ctx := a.ctx
	a.mu.RUnlock()
	if pool == nil || pool.IsClosed() || (ctx != nil && ctx.Err() != nil) {
		return errors.New("优选服务不可用")
	}
	// The bounded application pool can be occupied by scanning/import tasks.
	// Its blocking Submit would keep the settings UI waiting after persistence
	// already succeeded. The existing default pool admits this independent
	// background job immediately; the selector deduplicates probes.
	if err := ants.Submit(func() {
		a.mu.RLock()
		current := a.workshopIPSettingsLocked()
		ctx := a.ctx
		a.mu.RUnlock()
		if pool.IsClosed() || current != expected || !current.Enabled || current.FixedIP != "" || (ctx != nil && ctx.Err() != nil) {
			return
		}
		if err := a.runWorkshopIPSelection(ctx, expected, selector, force); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("后台优选 IP: %v", err)
		}
	}); err != nil {
		// Persistence already succeeded. A full/closed worker pool must not be
		// reported as a failed settings save or roll back the saved selection.
		log.Printf("无法启动优选 IP 任务: %v", err)
		return err
	}
	return nil
}
