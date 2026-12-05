package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Keeps Connect's folders small on its own: uploaded models and slice jobs
// would otherwise pile up (a 3MF project is easily 20 MB, and every slice of
// it keeps a copy).
//   - models: gone after 3 days without use (an upload or a slice touches
//     them); Connect's own settings templates stay
//   - jobs: gone after 24 hours (the G-code is on the printer by then)
//   - both together stay under 2 GB: the longest unused go first
//
// Nothing younger than 30 minutes (models) or 2 hours (jobs) is touched, so a
// slice running or a result not yet fetched is never pulled away; the app
// uploads a model again whenever it slices.
const (
	hkModelAge     = 3 * 24 * time.Hour
	hkJobAge       = 24 * time.Hour
	hkMaxBytes     = int64(2) * 1024 * 1024 * 1024
	hkKeepModelAge = 30 * time.Minute
	hkKeepJobAge   = 2 * time.Hour
)

var hkMu sync.Mutex

// touchModel: a model was used — it counts as fresh from now.
func touchModel(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

func dirSize(p string) int64 {
	var total int64
	_ = filepath.Walk(p, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func housekeeping(models, jobs string) {
	hkMu.Lock()
	defer hkMu.Unlock()
	type item struct {
		path  string
		used  time.Time
		bytes int64
		keep  bool
	}
	var items []item
	now := time.Now()
	if es, err := os.ReadDir(models); err == nil {
		for _, e := range es {
			name := e.Name()
			if strings.HasPrefix(name, "template-") || strings.HasPrefix(name, "paxx-") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			p := filepath.Join(models, name)
			age := now.Sub(info.ModTime())
			if age > hkModelAge {
				_ = os.RemoveAll(p)
				continue
			}
			items = append(items, item{p, info.ModTime(), dirSize(p), age < hkKeepModelAge})
		}
	}
	if es, err := os.ReadDir(jobs); err == nil {
		for _, e := range es {
			info, err := e.Info()
			if err != nil {
				continue
			}
			p := filepath.Join(jobs, e.Name())
			age := now.Sub(info.ModTime())
			if age > hkJobAge {
				_ = os.RemoveAll(p)
				continue
			}
			items = append(items, item{p, info.ModTime(), dirSize(p), age < hkKeepJobAge})
		}
	}
	var total int64
	for _, it := range items {
		total += it.bytes
	}
	if total <= hkMaxBytes {
		return
	}
	sort.Slice(items, func(a, b int) bool { return items[a].used.Before(items[b].used) })
	for _, it := range items {
		if it.keep {
			continue
		}
		_ = os.RemoveAll(it.path)
		total -= it.bytes
		if total <= hkMaxBytes {
			break
		}
	}
}

// startHousekeeping: now, and every hour.
func startHousekeeping(models, jobs string) {
	go func() {
		housekeeping(models, jobs)
		t := time.NewTicker(time.Hour)
		for range t.C {
			housekeeping(models, jobs)
		}
	}()
}
