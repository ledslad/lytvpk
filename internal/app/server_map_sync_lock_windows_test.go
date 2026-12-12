package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestMapSyncLockedFileRetry(t *testing.T) {
	root := t.TempDir()
	var files []ServerSyncLocal
	for _, name := range []string{"first.vpk", "locked.vpk"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, ServerSyncLocal{Name: name, Size: info.Size(), Modified: info.ModTime().UnixNano()})
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(root, "locked.vpk"))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir, count, err := quarantineSyncMaps(root, files)
	if closeErr := windows.CloseHandle(handle); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil || count != 0 || !strings.Contains(err.Error(), "locked.vpk") || !strings.Contains(err.Error(), "退出《求生之路 2》") || !strings.Contains(err.Error(), "检查地图") {
		t.Fatalf("未提示退出游戏后重试: %d %v", count, err)
	}
	for _, text := range []string{root, "<nil>", "回退错误", "恢复记录", "another process"} {
		if strings.Contains(err.Error(), text) {
			t.Fatalf("占用提示包含多余信息: %v", err)
		}
	}
	for _, file := range files {
		if data, err := os.ReadFile(filepath.Join(root, file.Name)); err != nil || string(data) != file.Name {
			t.Fatalf("未还原 %s: %v", file.Name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, file.Name)); !os.IsNotExist(err) {
			t.Fatalf("残留链接 %s: %v", file.Name, err)
		}
	}
	if _, count, err := quarantineSyncMaps(root, files); err != nil || count != len(files) {
		t.Fatalf("解锁后重试失败: %d %v", count, err)
	}
}

func TestMapSyncLockDiagnostics(t *testing.T) {
	locked := &os.LinkError{Op: "link", Err: windows.ERROR_LOCK_VIOLATION}
	if !isSyncFileInUse(locked) || isSyncFileInUse(windows.ERROR_ACCESS_DENIED) {
		t.Fatal("未区分文件锁与权限不足")
	}
	denied := syncQuarantineError("test.vpk", "backup", windows.ERROR_ACCESS_DENIED, nil)
	if !errors.Is(denied, windows.ERROR_ACCESS_DENIED) || strings.Contains(denied.Error(), "退出") {
		t.Fatal(denied)
	}
	failure := errors.New("rollback failed")
	for _, err := range []error{
		syncQuarantineError("test.vpk", "backup", locked, failure),
		syncQuarantineError("test.vpk", "backup", &syncLinkRollbackError{locked, failure}, nil),
	} {
		if !strings.Contains(err.Error(), "backup") || !strings.Contains(err.Error(), failure.Error()) {
			t.Fatal(err)
		}
	}
}
