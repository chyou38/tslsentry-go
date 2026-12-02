package storagejob

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

const ProgressPath = "/opt/tesla-sentry-go/storage-init-progress.json"

type Progress struct {
	Pct       int    `json:"pct"`
	Stage     string `json:"stage"`
	Running   bool   `json:"running"`
	Done      bool   `json:"done"`
	OK        bool   `json:"ok"`
	Msg       string `json:"msg,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

var progressMu sync.Mutex

func WriteProgress(pct int, stage string, done, ok bool, msg string) {
	progressMu.Lock()
	defer progressMu.Unlock()
	p := Progress{Pct: pct, Stage: stage, Running: !done, Done: done, OK: ok, Msg: msg,
		UpdatedAt: time.Now().Format(time.RFC3339)}
	data, _ := json.Marshal(p)
	tmp := ProgressPath + ".tmp"
	_ = os.WriteFile(tmp, data, 0o644)
	_ = os.Rename(tmp, ProgressPath)
}

func ReadProgress() Progress {
	data, err := os.ReadFile(ProgressPath)
	if err != nil {
		return Progress{}
	}
	var p Progress
	_ = json.Unmarshal(data, &p)
	return p
}
