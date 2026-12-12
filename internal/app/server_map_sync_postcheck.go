package app

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/panjf2000/ants/v2"
)

type syncDownloadCheck struct {
	digest         string // Only reused in this process for passive list refreshes.
	Server         string `json:"server"`
	ID             string `json:"id"`
	ServerSize     int64  `json:"server_size"`
	WorkshopSize   int64  `json:"workshop_size,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	Modified       int64  `json:"modified"`
	Size           int64  `json:"size"`
	State          string `json:"state"`
	CheckedAt      int64  `json:"checked_at"`
}

func newSyncCheck(server string, m ServerSyncMap) syncDownloadCheck {
	return syncDownloadCheck{Server: server, ID: m.ID, ServerSize: m.Size, State: "checking"}
}

func (c *syncDownloadCheck) recordFile(st os.FileInfo, state string) {
	c.Size, c.Modified = st.Size(), st.ModTime().UnixNano()
	c.State, c.CheckedAt = state, time.Now().UnixNano()
}

// One reader per application, independent of the file download concurrency setting.
type syncCheckQueue struct {
	mu      sync.Mutex
	pending []*DownloadTask
	running bool
	server  string
	index   syncChecksumIndex
	expires time.Time
}

func (a *App) queueSyncCheck(task *DownloadTask) {
	q := &a.syncChecks
	q.mu.Lock()
	q.pending = append(q.pending, task)
	if q.running {
		q.mu.Unlock()
		return
	}
	q.running = true
	if err := ants.Submit(a.runSyncChecks); err != nil {
		q.running = false
		q.pending = nil
		q.mu.Unlock()
		log.Printf("无法启动同步校验: %v", err)
		taskManager.mu.Lock()
		task.syncCheck.State = "unavailable"
		taskManager.mu.Unlock()
		a.emitDownloadTaskEvent("task_updated", task)
		return
	}
	q.mu.Unlock()
}

func (a *App) runSyncChecks() {
	q := &a.syncChecks
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.running = false
			q.pending = nil
			q.mu.Unlock()
			return
		}
		task := q.pending[0]
		q.pending = q.pending[1:]
		q.mu.Unlock()
		taskManager.mu.RLock()
		snapshot := *task
		taskManager.mu.RUnlock()
		check := snapshot.syncCheck
		if check.Server != q.server || time.Now().After(q.expires) {
			var err error
			q.server = check.Server
			q.index, err = fetchSyncChecksums(syncSourceClient(12*time.Second), check.Server, nil)
			q.expires = time.Now().Add(time.Minute)
			if err != nil {
				log.Printf("同步下载校验: %v", err)
				q.expires = time.Now().Add(10 * time.Second)
			}
		}
		check.verify(snapshot.rootDir, snapshot.Filename, q.server, q.index)
		taskManager.mu.Lock()
		current := taskManager.tasks[task.ID] == task && task.Status == "completed"
		if current {
			task.syncCheck = check
		}
		taskManager.mu.Unlock()
		if current {
			a.emitDownloadTaskEvent("task_updated", task)
		}
	}
}

func (c *syncDownloadCheck) verify(root, name, source string, index syncChecksumIndex) {
	c.State = "unavailable"
	c.digest, c.ExpectedSHA256 = "", ""
	c.CheckedAt = time.Now().UnixNano()
	if root == "" || !validServerMapFilename(name) || !filepath.IsLocal(name) {
		return
	}
	path := filepath.Join(root, name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	if c.Modified != 0 && (c.Size != st.Size() || c.Modified != st.ModTime().UnixNano()) {
		return
	}
	c.recordFile(st, "unavailable")
	if c.Server == "" || c.Server != source {
		return
	}
	expected := index.digest(c.ID, c.ServerSize)
	if expected == "" {
		return
	}
	c.ExpectedSHA256 = expected
	if c.Size != c.ServerSize {
		c.State = "mismatch"
		return
	}
	digest, err := syncFileSHA256(path, &ServerSyncLocal{Size: c.Size, Modified: c.Modified})
	if err != nil {
		log.Printf("无法校验同步文件 %s: %v", name, err)
		return
	}
	c.digest = digest
	if digest == expected {
		c.State = "verified"
	} else {
		c.State = "mismatch"
	}
}

// Status is informational only. It never authorizes a download or changes the plan fingerprint.
func (p *serverMapSyncPlan) showDownloadChecks(tasks []*DownloadTask) {
	if p.VerifyMapContents {
		return
	}
	rows := make(map[string]*SyncInstalledMap, len(p.Installed))
	for i := range p.Installed {
		rows[p.Installed[i].ID] = &p.Installed[i]
	}
	latest := make(map[string]int64)
	for _, task := range tasks {
		c := task.syncCheck
		row := rows[c.ID]
		if row == nil || !task.syncDownload || task.Status != "completed" || c.Server != p.Server || c.ServerSize != row.remoteSize || !strings.EqualFold(task.Filename, row.Filename) || !strings.EqualFold(task.rootDir, p.Directory) {
			continue
		}
		if c.CheckedAt <= latest[c.ID] || c.Modified != row.modified || c.Size != row.Size {
			continue
		}
		latest[c.ID] = c.CheckedAt
		// With content checks off we have no current server digest. The same
		// ID and byte count do not establish that the server copy is unchanged.
		switch c.State {
		case "verified", "mismatch":
			row.Verification = "last_" + c.State
		default:
			row.Verification = c.State
		}
	}
}
