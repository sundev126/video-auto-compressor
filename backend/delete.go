package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *App) enqueueSourceDelete(c *gin.Context) {
	var req struct {
		IDs     []string
		Confirm bool
	}
	if c.ShouldBindJSON(&req) != nil || !req.Confirm || len(req.IDs) == 0 {
		fail(c, "请选择视频并确认删除")
		return
	}
	if e := a.queueSourceDeletes(req.IDs, false); e != nil {
		fail(c, e)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *App) enqueuePermanentDelete(c *gin.Context) {
	var req struct {
		ID      string
		Confirm bool
	}
	if c.ShouldBindJSON(&req) != nil || !req.Confirm || req.ID == "" {
		fail(c, "请选择一个视频并确认永久删除")
		return
	}
	if e := a.queueSourceDeletes([]string{req.ID}, true); e != nil {
		fail(c, e)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *App) queueSourceDeletes(ids []string, permanent bool) error {
	a.Lock()
	defer a.Unlock()
	batch := make([]*Job, 0, len(ids))
	seen := make(map[string]bool)
	now := time.Now()
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		v, ok := a.videos[id]
		if !ok || !v.valid(a.media) {
			return errors.New("选中视频已移除或变更，请刷新视频库")
		}
		if a.sourceBusy(v) {
			return fmt.Errorf("%s 已有任务或待验收结果", v.Name)
		}
		dir := filepath.Dir(v.Path)
		if !writable(dir) {
			return fmt.Errorf("%s 的源目录只读或不可访问", v.Name)
		}
		j := &Job{ID: token(), Source: v, SourceDeletion: true, PermanentDeletion: permanent, Status: "delete-queued",
			Created: now.UnixMilli(), Order: now.UnixNano() + int64(len(batch))}
		j.Temp = filepath.Join(dir, ".vac-swap-"+j.ID)
		if exists(j.Temp) || exists(j.parkedPath()) {
			return errors.New("存在未清理的临时文件，请检查源目录")
		}
		if !permanent {
			if e := a.assignOutputBackup(j); e != nil {
				return fmt.Errorf("%s：%w", v.Name, e)
			}
		}
		batch = append(batch, j)
	}
	if e := a.persistBatch(batch); e != nil {
		return e
	}
	for _, j := range batch {
		a.jobs[j.ID] = j
	}
	signal(a.wake)
	a.notify()
	return nil
}

// Called by the scheduler with a.Lock held. Process one source deletion at a time.
func (a *App) startSourceDelete() {
	var next *Job
	for _, j := range a.jobs {
		if j.Status == "deleting" || j.Status == "purging" {
			return
		}
		if j.Status == "delete-queued" && (next == nil || j.Order < next.Order) {
			next = j
		}
	}
	if next == nil {
		return
	}
	next.Status = "deleting"
	if !next.PermanentDeletion {
		next.Expires = time.Now().AddDate(0, 0, a.cfg.BackupDays).Unix()
	}
	if e := a.save(next.ID, next); e != nil {
		next.Status = "delete-queued"
		next.Log = "暂时无法保存删除任务：" + e.Error()
		return
	}
	go func(j Job) { a.finishFileOperation(j, a.deleteSource(j)) }(*next)
}

func (a *App) deleteSource(j Job) error {
	if !j.Source.valid(a.media) || !writable(filepath.Dir(j.Source.Path)) {
		return errors.New("原片已变更，或源目录不可写")
	}
	if j.PermanentDeletion {
		return a.stagePermanentDelete(j)
	}
	source, e := openRegularFile(j.Source.Path)
	if e != nil {
		return e
	}
	defer source.Close()
	info, e := source.Stat()
	if e != nil {
		return e
	}
	if identity(j.Source.Path, info) != j.Source.ID {
		return errors.New("原片已变更")
	}
	permissions, e := readPermissions(source)
	if e != nil {
		return fmt.Errorf("无法读取原片权限：%w", e)
	}
	if !a.outputBackup(j) || !safe(a.out, a.backupDir()) {
		return errors.New("备份路径异常")
	}
	if n := free(a.backupDir()); n >= 0 && n < info.Size() {
		return errors.New("输出目录空间不足，无法备份原片")
	}
	staged := a.backupStage(j)
	h := sha256.New()
	if e := stageReader(io.TeeReader(source, h), staged, 0600, info.ModTime()); e != nil {
		return e
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	verify, e := checksum(staged)
	if e != nil || verify != sum {
		return errors.New("原片备份校验失败")
	}
	backup, e := os.Stat(staged)
	if e != nil {
		return e
	}
	j.BackupID = identity(j.Backup, backup)
	a.Lock()
	p := a.jobs[j.ID]
	p.BackupID, p.SourceHash, p.OriginalPermissions = j.BackupID, sum, &permissions
	e = a.save(p.ID, p)
	a.Unlock()
	if e != nil {
		return e
	}
	if e = a.publishBackup(j); e != nil {
		return e
	}
	current, e := readPermissions(source)
	currentInfo, statErr := os.Lstat(j.Source.Path)
	if e != nil || statErr != nil || !os.SameFile(info, currentInfo) ||
		info.Sys().(*syscall.Stat_t).Ctim != currentInfo.Sys().(*syscall.Stat_t).Ctim ||
		!permissions.equal(current) || !j.Source.valid(a.media) || !a.backupOK(j) {
		return errors.New("原片或备份已变更，已取消删除")
	}
	return moveNew(j.Source.Path, j.parkedPath())
}

func fileKey(info os.FileInfo) string {
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}

func (a *App) stagePermanentDelete(j Job) error {
	info, e := os.Lstat(j.Source.Path)
	if e != nil || !info.Mode().IsRegular() || identity(j.Source.Path, info) != j.Source.ID {
		return errors.New("原片已变更")
	}
	// Persist the inode before parking the file, so recovery can verify which file to unlink.
	a.Lock()
	p := a.jobs[j.ID]
	p.DeleteFileKey = fileKey(info)
	e = a.save(p.ID, p)
	a.Unlock()
	if e != nil {
		return e
	}
	if !safe(a.media, j.Source.Path) {
		return errors.New("原片路径已变更")
	}
	return moveNew(j.Source.Path, j.parkedPath())
}

func (a *App) reconcilePermanentDelete(j *Job) error {
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) {
		return errors.New("源目录异常")
	}
	root, e := os.OpenRoot(a.media)
	if e != nil {
		return e
	}
	defer root.Close()
	parked := j.parkedPath()
	relative, e := filepath.Rel(a.media, parked)
	if e != nil || !filepath.IsLocal(relative) {
		return errors.New("暂存路径异常")
	}
	info, e := root.Lstat(relative)
	if os.IsNotExist(e) {
		if j.Status == "purging" && !exists(j.Source.Path) {
			if e := syncDir(dir); e != nil {
				return e
			}
			j.Status, j.DeleteFileKey = "source-deleted", ""
			return nil
		}
		if j.Log == "" {
			j.Log = "永久删除未完成"
		}
		j.Status, j.DeleteFileKey = "delete-failed", ""
		return nil
	}
	if e != nil || !info.Mode().IsRegular() || !safe(a.media, parked) ||
		identity(j.Source.Path, info) != j.Source.ID || fileKey(info) != j.DeleteFileKey || exists(j.Source.Path) {
		return errors.New("原路径或暂存文件已变更")
	}
	if e := syncDir(dir); e != nil {
		return e
	}
	j.Status = "purging"
	if e := a.save(j.ID, j); e != nil {
		return e
	}
	current, e := root.Lstat(relative)
	if e != nil || !os.SameFile(info, current) || identity(j.Source.Path, current) != j.Source.ID ||
		!safe(a.media, parked) || exists(j.Source.Path) {
		return errors.New("执行永久删除前文件已变更")
	}
	if e := root.Remove(relative); e != nil {
		return e
	}
	if e := syncDir(dir); e != nil {
		return e
	}
	j.Status, j.DeleteFileKey = "source-deleted", ""
	return nil
}

func (a *App) prepareDeletedRestore(j *Job) error {
	if j.PermanentDeletion {
		return errors.New("直接删除的原片无法通过 VAC 恢复")
	}
	if j.Status != "source-deleted" || !a.outputBackup(*j) || !a.backupOK(*j) {
		return errors.New("备份不可用或已变更")
	}
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) || !writable(dir) {
		return errors.New("源目录只读或不可访问")
	}
	if exists(j.Source.Path) {
		return errors.New("原路径已有文件，无法恢复")
	}
	if a.sourceBusy(j.Source) {
		return errors.New("原路径已有任务，无法恢复")
	}
	if n := free(dir); n >= 0 && n < j.Source.Size {
		return errors.New("源目录空间不足，无法恢复原片")
	}
	next := *j
	next.Temp = filepath.Join(dir, ".vac-swap-"+j.ID)
	next.Status, next.RestoreID = "restoring", ""
	if exists(next.Temp) || exists(next.parkedPath()) {
		return errors.New("存在未清理的临时文件，请检查源目录")
	}
	if e := a.save(next.ID, &next); e != nil {
		return e
	}
	*j = next
	return nil
}

func (a *App) restoreDeletedSource(j Job) error {
	if e := a.stageBackupForRestore(j); e != nil {
		return e
	}
	return moveNew(j.Temp, j.Source.Path)
}

func (a *App) reconcileSourceDeletion(j *Job) error {
	if j.PermanentDeletion {
		return a.reconcilePermanentDelete(j)
	}
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) || !a.outputBackup(*j) {
		return errors.New("源目录或备份路径异常")
	}
	if j.Status == "restoring" {
		return a.reconcileDeletedRestore(j, dir)
	}
	parked := j.parkedPath()
	info, e := os.Lstat(parked)
	parkedExists := !os.IsNotExist(e)
	if parkedExists && (e != nil || !info.Mode().IsRegular() || !safe(a.media, parked) ||
		identity(j.Source.Path, info) != j.Source.ID) {
		return errors.New("暂存的原片已变更")
	}
	backupOK := a.backupOK(*j)
	if !exists(j.Source.Path) && backupOK {
		// Confirm the original was moved out of its path before removing the parked copy.
		if e := syncDir(dir); e != nil {
			return e
		}
		if parkedExists {
			if e := os.Remove(parked); e != nil {
				return e
			}
			if e := syncDir(dir); e != nil {
				return e
			}
		}
		j.Status = "source-deleted"
		return nil
	}
	if parkedExists {
		if e := moveNew(parked, j.Source.Path); e != nil {
			return e
		}
		if e := syncDir(dir); e != nil {
			return e
		}
	}
	if e := removeTemporary(a.out, a.backupStage(*j)); e != nil {
		return e
	}
	if exists(j.Backup) {
		if !backupOK || !j.Source.valid(a.media) {
			return errors.New("原片或备份路径已变更")
		}
		if e := os.Remove(j.Backup); e != nil {
			return e
		}
	}
	if j.Log == "" {
		j.Log = "删除未完成"
	}
	j.Backup, j.BackupID, j.OriginalPermissions = "", "", nil
	j.Status = "delete-failed"
	return nil
}

func (a *App) reconcileDeletedRestore(j *Job, dir string) error {
	if j.RestoreID != "" && !exists(j.Temp) && matches(a.media, j.Source.Path, j.RestoreID) {
		if e := syncDir(dir); e != nil {
			return e
		}
		if exists(j.Backup) {
			if !a.backupOK(*j) {
				return errors.New("备份路径已变更")
			}
			if e := os.Remove(j.Backup); e != nil {
				return e
			}
		}
		j.Backup, j.BackupID, j.OriginalPermissions = "", "", nil
		j.Status = "restored"
		return nil
	}
	if !a.backupOK(*j) {
		return errors.New("备份不可用或已变更")
	}
	if e := removeTemporary(a.media, j.Temp); e != nil {
		return e
	}
	j.Status = "source-deleted"
	return nil
}
