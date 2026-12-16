package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func moveNew(src, dst string) error {
	if e := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE); e != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: e}
	}
	return nil
}

type cancelReader struct {
	ctx  context.Context
	file *os.File
}

func (r cancelReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.file.Read(p)
}
func checksum(path string) (string, error) { return checksumContext(context.Background(), path) }
func checksumContext(ctx context.Context, path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, cancelReader{ctx, f})
	return fmt.Sprintf("%x", h.Sum(nil)), e
}
func stage(src, dst string, mode os.FileMode) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	tmp, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = io.Copy(tmp, f)
	if e == nil {
		e = tmp.Chmod(mode.Perm())
	}
	if e == nil {
		e = tmp.Sync()
	}
	closeErr := tmp.Close()
	return errors.Join(e, closeErr)
}
func exists(p string) bool               { _, e := os.Lstat(p); return !os.IsNotExist(e) }
func matches(root, path, id string) bool { return (Video{ID: id, Path: path}).valid(root) }
func (j Job) backupOK(root string) bool {
	info, e := os.Lstat(j.Backup)
	return e == nil && info.Mode().IsRegular() && safe(root, j.Backup) && identity(j.Source.Path, info) == j.Source.ID
}
func (a *App) prepare(j *Job, restore bool) error {
	before := *j
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) || !writable(dir) {
		return errors.New("源目录只读或不可访问")
	}
	if restore {
		if j.Status != "replaced" || !j.backupOK(a.media) || !matches(a.media, j.FinalPath, j.FinalID) {
			return errors.New("备份不可用或替换后的文件已变更")
		}
		if j.FinalPath != j.Source.Path && exists(j.Source.Path) {
			return errors.New("原路径已有其他文件")
		}
		j.Status = "restoring"
	} else {
		if j.Status != "ready" || !j.Result.valid(a.out) || !j.Source.valid(a.media) {
			return errors.New("文件已变更，禁止替换")
		}
		dest := j.Source.Path
		if !strings.EqualFold(filepath.Ext(dest), "."+j.Options.Format) {
			dest = strings.TrimSuffix(dest, filepath.Ext(dest)) + "." + j.Options.Format
		}
		if dest != j.Source.Path && exists(dest) {
			return errors.New("目标路径已有其他文件，无法替换")
		}
		if n := free(dir); n >= 0 && n < j.Result.Size {
			return errors.New("源目录空间不足，无法安全复制")
		}
		backup := filepath.Join(dir, ".vac-backup")
		if e := os.Mkdir(backup, 0700); e != nil && !os.IsExist(e) {
			return e
		}
		if !safe(a.media, backup) {
			return errors.New("备份目录异常")
		}
		j.Backup = filepath.Join(backup, j.ID+filepath.Ext(j.Source.Path))
		j.Expires = time.Now().AddDate(0, 0, a.cfg.BackupDays).Unix()
		j.Status = "replacing"
		j.FinalPath = dest
	}
	j.Temp = filepath.Join(dir, ".vac-swap-"+j.ID)
	if exists(j.Temp) {
		*j = before
		return errors.New("存在未清理的临时文件，请检查源目录")
	}
	if e := a.save(j.ID, j); e != nil {
		*j = before
		return e
	}
	return nil
}
func (a *App) swap(j Job, restore bool) {
	var e error
	if restore {
		sum, err := checksum(j.FinalPath)
		backupSum, backupErr := checksum(j.Backup)
		if err != nil || backupErr != nil || sum != j.Checksum || backupSum != j.SourceHash {
			e = errors.New("备份或当前文件内容已变更，已取消恢复")
		} else {
			e = moveNew(j.FinalPath, j.Temp)
		}
		if e == nil {
			e = moveNew(j.Backup, j.Source.Path)
		}
	} else {
		e = a.install(j)
	}
	a.Lock()
	defer a.Unlock()
	p := a.jobs[j.ID]
	if e != nil {
		p.Log += e.Error() + "\n"
	}
	a.reconcile(p)
	a.save(j.ID, p)
	signal(a.scan)
	a.notify()
}
func (a *App) install(j Job) error {
	info, e := os.Stat(j.Source.Path)
	if e != nil {
		return e
	}
	sourceSum, e := checksum(j.Source.Path)
	if e != nil || sourceSum != j.SourceHash {
		return errors.New("原片内容已变更，已取消替换")
	}
	if e = stage(j.Result.Path, j.Temp, info.Mode()); e != nil {
		return e
	}
	sum, e := checksum(j.Temp)
	if e != nil || sum != j.Checksum || !j.Result.valid(a.out) || !j.Source.valid(a.media) {
		return errors.New("复制校验失败或文件已变更")
	}
	tmp, e := os.Stat(j.Temp)
	if e != nil {
		return e
	}
	// Persist the staged identity before moving either file, so restart can
	// distinguish a completed rename from an unrelated file at the same path.
	a.Lock()
	p := a.jobs[j.ID]
	p.FinalID = identity(j.FinalPath, tmp)
	e = a.save(p.ID, p)
	a.Unlock()
	if e != nil {
		return e
	}
	if e = moveNew(j.Source.Path, j.Backup); e != nil {
		return e
	}
	if !j.backupOK(a.media) {
		return errors.New("备份校验失败")
	}
	return moveNew(j.Temp, j.FinalPath)
}
func (a *App) reconcile(j *Job) {
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) {
		j.Status = "interrupted"
		return
	}
	if j.Status == "restoring" {
		if j.Source.valid(a.media) && !exists(j.Backup) {
			j.Status = "restored"
			os.Remove(j.Temp)
			j.Backup = ""
			return
		}
		if !exists(j.FinalPath) && exists(j.Temp) {
			moveNew(j.Temp, j.FinalPath)
		}
		if matches(a.media, j.FinalPath, j.FinalID) && j.backupOK(a.media) {
			j.Status = "replaced"
			return
		}
	} else {
		if j.backupOK(a.media) {
			if matches(a.media, j.FinalPath, j.FinalID) {
				j.Status = "replaced"
				return
			}
			if !exists(j.Source.Path) {
				moveNew(j.Backup, j.Source.Path)
			}
		}
		if j.Source.valid(a.media) && !exists(j.Backup) {
			os.Remove(j.Temp)
			j.Status = "ready"
			j.Backup = ""
			return
		}
	}
	j.Status = "interrupted"
	j.Log += "路径发生冲突，已保留现存文件，请人工检查 " + j.Backup + " 和 " + j.Temp
}
func (a *App) recoverJobs() {
	for _, j := range a.jobs {
		switch j.Status {
		case "running", "checking":
			if safe(a.out, filepath.Dir(j.Temp)) {
				os.Remove(j.Temp)
			}
			j.Status = "failed"
			j.Log += "服务中断，可重新开始"
		case "replacing", "restoring":
			a.reconcile(j)
		default:
			continue
		}
		a.save(j.ID, j)
	}
}
func (a *App) cleanup() {
	for {
		a.Lock()
		for _, j := range a.jobs {
			if j.Status == "replaced" && j.Backup != "" && time.Now().Unix() >= j.Expires && j.backupOK(a.media) && matches(a.media, j.FinalPath, j.FinalID) {
				if os.Remove(j.Backup) == nil {
					j.Backup = ""
					a.save(j.ID, j)
					a.notify()
				}
			}
		}
		a.Unlock()
		time.Sleep(time.Hour)
	}
}
