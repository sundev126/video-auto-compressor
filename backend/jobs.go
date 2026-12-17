package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type Job struct {
	ID, Status, Encoder, Log, Temp, Output, FinalID, FinalPath, Backup, Checksum string
	Source, Result                                                               Video
	Options                                                                      Options
	Rate, ETA                                                                    int
	Estimate, Bytes, Created, Order, Expires                                     int64
	Percent, Speed                                                               float64
	SourceHash                                                                   string
	BackupID, RestoreID                                                          string
	OriginalPermissions                                                          *filePermissions `json:",omitempty"`
	SourceDeletion                                                               bool             `json:",omitempty"`
	PermanentDeletion                                                            bool             `json:",omitempty"`
	DiscardOriginal                                                              bool             `json:",omitempty"`
	DeleteFileKey                                                                string           `json:",omitempty"`
	FinalFileKey                                                                 string           `json:",omitempty"`
	OutputRemoved                                                                bool
	cancel                                                                       context.CancelFunc
}

func (j Job) active() bool {
	switch j.Status {
	case "queued", "running", "checking", "replacing", "restoring", "delete-queued", "deleting", "purging", "interrupted":
		return true
	}
	return false
}

// The caller holds a.Lock.
func (a *App) sourceBusy(v Video) bool {
	for _, j := range a.jobs {
		if j.active() && (j.Source.Path == v.Path || j.FinalPath == v.Path) {
			return true
		}
		if (j.Status == "ready" && j.Source.ID == v.ID) ||
			(j.Status == "replaced" && (j.Source.ID == v.ID || j.FinalID == v.ID)) {
			return true
		}
	}
	return false
}
func (a *App) enqueue(c *gin.Context) {
	var req struct {
		IDs     []string
		Options Options
	}
	if c.ShouldBindJSON(&req) != nil || len(req.IDs) == 0 {
		fail(c, "请选择视频")
		return
	}
	a.Lock()
	defer a.Unlock()
	batch := []*Job{}
	seen := map[string]bool{}
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		v, ok := a.videos[id]
		if !ok || !v.valid(a.media) {
			fail(c, "文件已变更，请刷新")
			return
		}
		if a.sourceBusy(v) {
			fail(c, "已有任务或待验收结果")
			return
		}
		rate, est, e := req.Options.calculate(v)
		if e != nil {
			fail(c, e)
			return
		}
		now := time.Now().UnixMilli()
		j := &Job{ID: token(), Status: "queued", Source: v, Output: a.cfg.Output, Options: req.Options, Rate: rate, Estimate: est, Created: now, Order: time.Now().UnixNano()}
		batch = append(batch, j)
	}
	if e := a.persistBatch(batch); e != nil {
		fail(c, e)
		return
	}
	for _, j := range batch {
		a.jobs[j.ID] = j
	}
	signal(a.wake)
	a.notify()
	c.Status(204)
}

// One start click must either enqueue the entire selection or no files.
func (a *App) persistBatch(batch []*Job) error {
	tx, e := a.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, j := range batch {
		b, e := json.Marshal(j)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO state(k,v) VALUES(?,?)", j.ID, b); e != nil {
			return e
		}
	}
	return tx.Commit()
}

func (a *App) schedule() {
	for range a.wake {
		a.Lock()
		a.startSourceDelete()
		if !a.hardware.Testing {
			running := 0
			for _, j := range a.jobs {
				if j.Status == "running" || j.Status == "checking" {
					running++
				}
			}
			for running < a.cfg.Parallel {
				var next *Job
				for _, j := range a.jobs {
					if j.Status == "queued" && (next == nil || j.Order < next.Order) {
						next = j
					}
				}
				if next == nil {
					break
				}
				ctx, cancel := context.WithCancel(context.Background())
				next.cancel = cancel
				next.Status = "running"
				next.Temp = filepath.Join(next.Output, ".vac-"+next.ID+"."+next.Options.Format)
				if e := a.save(next.ID, next); e != nil {
					cancel()
					next.Status = "failed"
					next.Log = e.Error()
					break
				}
				go a.run(ctx, *next, a.hardware, a.cfg.Threads)
				running++
			}
		}
		a.notify()
		a.Unlock()
	}
}
func (a *App) run(ctx context.Context, j Job, h Hardware, threads int) {
	defer j.cancel()
	v, hash, err := a.process(ctx, j, h, threads)
	a.Lock()
	defer a.Unlock()
	p := a.jobs[j.ID]
	p.cancel = nil

	switch {
	case err == nil:
		p.Status = "ready"
		p.Result = v
		p.Percent = 100
		p.Checksum = hash
	case ctx.Err() != nil:
		p.Status = "cancelled"
	default:
		p.Status = "failed"
		p.Log += err.Error()
	}
	a.save(p.ID, p)
	a.notify()
	signal(a.wake)
}
func (a *App) process(ctx context.Context, j Job, h Hardware, threads int) (Video, string, error) {
	var empty Video
	if !j.Source.valid(a.media) || !safe(a.out, j.Output) {
		return empty, "", errors.New("源文件或输出目录已变更")
	}
	if n := free(j.Output); n >= 0 && n < j.Estimate {
		return empty, "", errors.New("输出目录可用空间不足")
	}
	f, e := os.OpenFile(j.Temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return empty, "", e
	}
	f.Close()
	defer func() {
		if safe(a.out, filepath.Dir(j.Temp)) {
			os.Remove(j.Temp)
		}
	}()
	sourceHash, e := checksumContext(ctx, j.Source.Path)
	if e != nil {
		return empty, "", e
	}
	a.Lock()
	a.jobs[j.ID].SourceHash = sourceHash
	a.Unlock()
	encoders := []string{}
	if j.Options.Device == "auto" {
		encoders = append(encoders, h.choices(j.Options.Codec)...)
	}
	encoders = append(encoders, cpuEncoder(j.Options.Codec))
	for _, enc := range encoders {
		a.Lock()
		p := a.jobs[j.ID]
		p.Encoder = enc
		p.Percent = 0
		p.Speed = 0
		p.ETA = 0
		a.notify()
		a.Unlock()
		e = a.encode(ctx, j, enc, h.Device, threads)
		if e == nil {
			break
		}
		if ctx.Err() != nil || strings.HasPrefix(enc, "lib") || !canFallback(e) {
			return empty, "", e
		}
		a.Lock()
		p.Log += "硬件编码失败，尝试下一编码器。" + e.Error() + "\n"
		a.notify()
		a.Unlock()
	}
	a.Lock()
	a.jobs[j.ID].Status = "checking"
	a.notify()
	a.Unlock()
	v, e := probe(j.Temp)
	if e != nil {
		return empty, "", e
	}
	expectedAudio := min(1, j.Source.Audio)
	if j.Options.AllAudio {
		expectedAudio = j.Source.Audio
	}
	if math.Abs(v.Duration-j.Source.Duration) > math.Max(1, j.Source.Duration*0.001) || v.Size <= 0 || v.Audio != expectedAudio || (j.Options.Subtitles && v.Subs != j.Source.Subs) || !j.Source.valid(a.media) {
		return empty, "", errors.New("源文件已变化或输出时长、音轨异常")
	}
	sum, e := checksumContext(ctx, j.Temp)
	if e != nil {
		return empty, "", e
	}
	if ctx.Err() != nil {
		return empty, "", ctx.Err()
	}
	rel, _ := filepath.Rel(a.media, j.Source.Path)
	dir := j.Output
	for _, part := range strings.Split(filepath.Dir(rel), "/") {
		dir = filepath.Join(dir, part)
		if e = os.Mkdir(dir, 0750); e != nil && !os.IsExist(e) {
			return empty, "", e
		}
		if !safe(a.out, dir) {
			return empty, "", errors.New("输出路径包含符号链接")
		}
	}
	stem := strings.TrimSuffix(j.Source.Name, filepath.Ext(j.Source.Name))
	for i := 0; i < 10000; i++ {
		suffix := ""
		if i > 0 {
			suffix = fmt.Sprintf(" (%d)", i)
		}
		dst := filepath.Join(dir, stem+suffix+"."+j.Options.Format)
		e = moveNew(j.Temp, dst)
		if os.IsExist(e) {
			continue
		}
		if e != nil {
			return empty, "", e
		}
		info, e := os.Stat(dst)
		if e != nil {
			return empty, "", e
		}
		v.Path = dst
		v.ID = identity(dst, info)
		v.Name = info.Name()
		return v, sum, nil
	}
	return empty, "", errors.New("同名文件过多")
}
func (a *App) action(c *gin.Context) {
	var req struct{ Confirm, AllowLarger bool }
	if c.ShouldBindJSON(&req) != nil {
		fail(c, "请求格式无效")
		return
	}
	a.Lock()
	defer a.Unlock()
	j := a.jobs[c.Param("id")]
	if j == nil {
		fail(c, "任务不存在")
		return
	}
	action := c.Param("action")
	switch action {
	case "cancel":
		if j.Status == "running" && j.cancel != nil {
			j.cancel()
		} else if j.Status == "queued" {
			j.Status = "cancelled"
		} else {
			fail(c, "当前状态不可取消")
			return
		}
	case "first":
		if j.Status != "queued" {
			fail(c, "任务已经开始")
			return
		}
		j.Order = -time.Now().UnixNano()
	case "retry":
		if j.Status != "failed" && j.Status != "cancelled" {
			fail(c, "无法重试")
			return
		}
		for _, other := range a.jobs {
			if other.Source.Path == j.Source.Path && (other.active() || other.Status == "ready") {
				fail(c, "已有进行中的任务")
				return
			}
		}
		if !j.Source.valid(a.media) {
			fail(c, "源文件已变化")
			return
		}
		j.Status = "queued"
		j.Log = ""
		j.Order = time.Now().UnixNano()
		j.Percent = 0
	case "dismiss":
		if !req.Confirm || j.Status != "ready" {
			fail(c, "请确认操作")
			return
		}
		j.Status = "archived"
	case "clean":
		if !req.Confirm || j.Status != "replaced" || !matches(a.media, j.FinalPath, j.FinalID) || !j.Result.valid(a.out) || j.OutputRemoved {
			fail(c, "文件已变更或未确认")
			return
		}
		if e := os.Remove(j.Result.Path); e != nil {
			fail(c, e)
			return
		}
		j.OutputRemoved = true
	case "clean-backup":
		if !req.Confirm {
			fail(c, "请确认清理原片备份")
			return
		}
		if e := a.cleanBackup(j); e != nil {
			fail(c, e)
			return
		}
		c.Status(204)
		return
	case "delete":
		if !req.Confirm || j.Status != "ready" || !j.Result.valid(a.out) {
			fail(c, "结果已变化或未确认")
			return
		}
		if e := os.Remove(j.Result.Path); e != nil {
			fail(c, e)
			return
		}
		j.Status = "deleted"
	case "replace", "replace-permanently", "restore":
		if !req.Confirm {
			fail(c, "请确认操作")
			return
		}
		if action != "restore" && j.Result.Size > j.Source.Size && !req.AllowLarger {
			fail(c, "输出比原片更大，需额外确认")
			return
		}
		if e := a.prepare(j, action); e != nil {
			fail(c, e)
			return
		}
		a.notify()
		go a.swap(*j, action == "restore")
		c.Status(204)
		return
	default:
		fail(c, "未知操作")
		return
	}
	if e := a.save(j.ID, j); e != nil {
		fail(c, e)
		return
	}
	signal(a.wake)
	a.notify()
	c.Status(204)
}
