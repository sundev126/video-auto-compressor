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
	"syscall"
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
	return checksumOpen(ctx, f)
}
func checksumOpen(ctx context.Context, f *os.File) (string, error) {
	h := sha256.New()
	_, e := io.Copy(h, cancelReader{ctx, f})
	return fmt.Sprintf("%x", h.Sum(nil)), e
}
func stage(src, dst string, mode os.FileMode) error {
	return stageFile(src, dst, mode, time.Time{})
}
func stageFile(src, dst string, mode os.FileMode, modified time.Time) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	return stageReader(f, dst, mode, modified)
}
func stageReader(reader io.Reader, dst string, mode os.FileMode, modified time.Time) error {
	tmp, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = io.Copy(tmp, reader)
	if e == nil {
		e = tmp.Chmod(mode.Perm())
	}
	if e == nil && !modified.IsZero() {
		e = os.Chtimes(dst, modified, modified)
	}
	if e == nil {
		e = tmp.Sync()
	}
	closeErr := tmp.Close()
	return errors.Join(e, closeErr)
}
func exists(p string) bool               { _, e := os.Lstat(p); return !os.IsNotExist(e) }
func matches(root, path, id string) bool { return (Video{ID: id, Path: path}).valid(root) }
func (a *App) backupDir() string         { return filepath.Join(a.out, ".vac-backup") }
func (a *App) outputBackup(j Job) bool {
	return j.Backup == filepath.Join(a.backupDir(), j.ID+filepath.Ext(j.Source.Path))
}
func (a *App) backupVersion(j Job) (root, path, id string) {
	if a.outputBackup(j) {
		return a.out, j.Backup, j.BackupID
	}
	legacy := filepath.Join(filepath.Dir(j.Source.Path), ".vac-backup", j.ID+filepath.Ext(j.Source.Path))
	if j.Backup == legacy {
		return a.media, j.Source.Path, j.Source.ID
	}
	return "", "", ""
}
func (a *App) backupOK(j Job) bool {
	root, path, id := a.backupVersion(j)
	if id == "" {
		return false
	}
	info, e := os.Lstat(j.Backup)
	return e == nil && info.Mode().IsRegular() && safe(root, j.Backup) && identity(path, info) == id
}
func (j Job) parkedPath() string        { return filepath.Join(filepath.Dir(j.Temp), ".vac-previous-"+j.ID) }
func (a *App) backupStage(j Job) string { return filepath.Join(a.backupDir(), ".vac-copy-"+j.ID) }
func syncDir(p string) error {
	dir, e := os.Open(p)
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}
func (a *App) assignOutputBackup(j *Job) error {
	backup := a.backupDir()
	if e := os.Mkdir(backup, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	info, e := os.Stat(backup)
	if e != nil || !info.IsDir() || !safe(a.out, backup) || !writable(backup) {
		return errors.New("输出下的备份目录不可写或路径异常")
	}
	if n := free(backup); n >= 0 && n < j.Source.Size {
		return errors.New("输出目录空间不足，无法备份原片")
	}
	path := filepath.Join(backup, j.ID+filepath.Ext(j.Source.Path))
	if exists(path) || exists(a.backupStage(*j)) {
		return errors.New("备份路径已存在，请检查输出目录")
	}
	j.Backup, j.BackupID = path, ""
	j.OriginalPermissions = nil
	j.Expires = time.Now().AddDate(0, 0, a.cfg.BackupDays).Unix()
	return nil
}

func (a *App) publishBackup(j Job) error {
	if e := moveNew(a.backupStage(j), j.Backup); e != nil {
		return e
	}
	if e := syncDir(a.backupDir()); e != nil {
		return e
	}
	return syncDir(a.out)
}

func (a *App) prepare(j *Job, action string) error {
	restore := action == "restore"
	if j.SourceDeletion {
		if !restore {
			return errors.New("删除记录只能恢复原片")
		}
		return a.prepareDeletedRestore(j)
	}
	before := *j
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) || !writable(dir) {
		return errors.New("源目录只读或不可访问")
	}
	if restore {
		if j.Status != "replaced" || !a.backupOK(*j) || !matches(a.media, j.FinalPath, j.FinalID) {
			return errors.New("备份不可用或替换后的文件已变更")
		}
		if j.FinalPath != j.Source.Path && exists(j.Source.Path) {
			return errors.New("原路径已有其他文件")
		}
		if a.outputBackup(*j) {
			if n := free(dir); n >= 0 && n < j.Source.Size {
				return errors.New("源目录空间不足，无法恢复原片")
			}
			j.RestoreID = ""
		}
		j.Status = "restoring"
	} else {
		if j.Status != "ready" || !j.Result.valid(a.out) || !j.Source.valid(a.media) {
			return errors.New("文件已变更，禁止替换")
		}
		dest := j.Source.Path
		sourceExt, resultExt := filepath.Ext(dest), "."+j.Options.Format
		if j.Image != nil {
			resultExt = filepath.Ext(j.Result.Path)
			format := imageFormat(strings.ToLower(resultExt))
			if format != "jpeg" && format != "png" && format != "webp" {
				return errors.New("无法识别压缩图片的输出格式")
			}
			if imageFormat(strings.ToLower(sourceExt)) == format {
				resultExt = sourceExt
			}
		}
		if !strings.EqualFold(sourceExt, resultExt) {
			dest = strings.TrimSuffix(dest, sourceExt) + resultExt
			if exists(dest) {
				return errors.New("目标路径已有其他文件，无法替换")
			}
		}
		if n := free(dir); n >= 0 && n < j.Result.Size {
			return errors.New("源目录空间不足，无法安全复制")
		}
		j.DiscardOriginal = action == "replace-permanently"
		if j.DiscardOriginal {
			j.Backup, j.BackupID, j.Expires, j.OriginalPermissions = "", "", 0, nil
		} else if e := a.assignOutputBackup(j); e != nil {
			*j = before
			return e
		}
		j.FinalID = ""
		j.Status = "replacing"
		j.FinalPath = dest
	}
	j.Temp = filepath.Join(dir, ".vac-swap-"+j.ID)
	if exists(j.Temp) || ((j.DiscardOriginal || a.outputBackup(*j)) && exists(j.parkedPath())) {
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
	if restore && j.SourceDeletion {
		e = a.restoreDeletedSource(j)
	} else if restore && a.outputBackup(j) {
		e = a.restoreFromOutput(j)
	} else if restore {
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
	a.finishFileOperation(j, e)
}

func (a *App) finishFileOperation(j Job, e error) {
	a.Lock()
	defer a.Unlock()
	p := a.jobs[j.ID]
	if e != nil {
		p.Log += e.Error() + "\n"
	}
	a.reconcile(p)
	a.save(j.ID, p)
	signal(a.scan)
	signal(a.wake)
	a.notify()
}
func (a *App) install(j Job) error {
	source, e := openRegularFile(j.Source.Path)
	if e != nil {
		return e
	}
	defer source.Close()
	info, e := source.Stat()
	if e != nil {
		return e
	}
	permissions, e := readPermissions(source)
	if e != nil {
		return fmt.Errorf("无法读取原片权限：%w", e)
	}
	sourceSum, e := checksumOpen(context.Background(), source)
	// Older image jobs only recorded the source version. Establish the checksum
	// while that version is still present, before staging the replacement.
	if e == nil && j.Image != nil && j.SourceHash == "" && identity(j.Source.Path, info) == j.Source.ID {
		j.SourceHash = sourceSum
	}
	if e != nil || sourceSum != j.SourceHash {
		return errors.New("原片内容已变更，已取消替换")
	}
	if e = stage(j.Result.Path, j.Temp, 0600); e != nil {
		return e
	}
	tmp, e := verifyMediaStage(j.Temp, j.Checksum, &permissions)
	if e != nil {
		return e
	}
	if !j.DiscardOriginal {
		backupStage := a.backupStage(j)
		if !safe(a.out, filepath.Dir(backupStage)) {
			return errors.New("输出下的备份目录路径异常")
		}
		if e = stageFile(j.Source.Path, backupStage, info.Mode(), info.ModTime()); e != nil {
			return e
		}
		backupSum, e := checksum(backupStage)
		if e != nil || backupSum != j.SourceHash {
			return errors.New("原片备份校验失败")
		}
		backupInfo, e := os.Stat(backupStage)
		if e != nil {
			return e
		}
		j.BackupID = identity(j.Backup, backupInfo)
	}
	if !j.Result.valid(a.out) || !j.Source.valid(a.media) {
		return errors.New("复制校验失败或文件已变更")
	}
	// Persist the staged identity before moving either file, so restart can
	// distinguish a completed rename from an unrelated file at the same path.
	a.Lock()
	p := a.jobs[j.ID]
	p.SourceHash = j.SourceHash
	p.FinalID = identity(j.FinalPath, tmp)
	p.BackupID = j.BackupID
	if j.DiscardOriginal {
		p.DeleteFileKey, p.FinalFileKey = fileKey(info), fileKey(tmp)
	} else {
		p.OriginalPermissions = &permissions
	}
	e = a.save(p.ID, p)
	a.Unlock()
	if e != nil {
		return e
	}
	if !j.DiscardOriginal {
		if e = a.publishBackup(j); e != nil {
			return e
		}
		if !a.backupOK(j) {
			return errors.New("备份校验失败")
		}
	}
	current, e := readPermissions(source)
	currentInfo, statErr := os.Lstat(j.Source.Path)
	if e != nil || statErr != nil || !os.SameFile(info, currentInfo) || !permissions.equal(current) ||
		info.Sys().(*syscall.Stat_t).Ctim != currentInfo.Sys().(*syscall.Stat_t).Ctim || !j.Source.valid(a.media) {
		return errors.New("原片或权限已变更，已取消替换")
	}
	return j.publish(j.Source.Path, j.FinalPath)
}
func (a *App) restoreFromOutput(j Job) error {
	if e := a.stageBackupForRestore(j); e != nil {
		return e
	}
	finalSum, finalErr := checksum(j.FinalPath)
	if finalErr != nil || finalSum != j.Checksum || !matches(a.media, j.FinalPath, j.FinalID) {
		return errors.New("当前文件已变更，已取消恢复")
	}
	return j.publish(j.FinalPath, j.Source.Path)
}

func (a *App) stageBackupForRestore(j Job) error {
	if !a.backupOK(j) {
		return errors.New("原片备份已变更")
	}
	info, e := os.Stat(j.Backup)
	if e != nil {
		return e
	}
	mode := info.Mode()
	if j.OriginalPermissions != nil {
		mode = 0600
	}
	if e = stageFile(j.Backup, j.Temp, mode, info.ModTime()); e != nil {
		return e
	}
	if !a.backupOK(j) {
		return errors.New("备份已变更，已取消恢复")
	}
	tmp, e := verifyMediaStage(j.Temp, j.SourceHash, j.OriginalPermissions)
	if e != nil {
		return e
	}
	a.Lock()
	p := a.jobs[j.ID]
	p.RestoreID = identity(j.Source.Path, tmp)
	e = a.save(p.ID, p)
	a.Unlock()
	return e
}

func verifyMediaStage(path, digest string, permissions *filePermissions) (os.FileInfo, error) {
	f, e := openRegularFile(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	sum, e := checksumOpen(context.Background(), f)
	if e != nil || sum != digest {
		return nil, errors.New("暂存文件校验失败")
	}
	if permissions != nil {
		if e = permissions.apply(f); e != nil {
			return nil, fmt.Errorf("无法保留原片权限，已取消操作：%w", e)
		}
	}
	return f.Stat()
}

func (j Job) publish(from, to string) error {
	if e := moveNew(from, j.parkedPath()); e != nil {
		return e
	}
	return moveNew(j.Temp, to)
}

func removeTemporary(root, path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || !safe(root, path) {
		return fmt.Errorf("临时文件路径异常：%s", path)
	}
	return os.Remove(path)
}

func (a *App) reconcileOutputSwap(j *Job) error {
	restore := j.Status == "restoring"
	discard := !restore && j.DiscardOriginal
	from, to, oldID, newID := j.Source.Path, j.FinalPath, j.Source.ID, j.FinalID
	if restore {
		from, to, oldID, newID = to, from, newID, j.RestoreID
	}
	parked := j.parkedPath()
	info, e := os.Lstat(parked)
	parkedExists := !os.IsNotExist(e)
	if parkedExists && (e != nil || !info.Mode().IsRegular() || !safe(a.media, parked) ||
		identity(from, info) != oldID || (discard && fileKey(info) != j.DeleteFileKey)) {
		return errors.New("暂存的文件已变更")
	}
	committed := newID != "" && !exists(j.Temp) && matches(a.media, to, newID)
	if committed {
		if !discard && (!restore || exists(j.Backup)) && !a.backupOK(*j) {
			return errors.New("备份不可用或已变更")
		}
		// The new media path must be durable before dropping the previous file.
		if e := syncDir(filepath.Dir(to)); e != nil {
			return e
		}
		if discard {
			final, e := os.Lstat(to)
			if e != nil || !final.Mode().IsRegular() || fileKey(final) != j.FinalFileKey ||
				identity(to, final) != newID || !safe(a.media, to) || (from != to && exists(from)) {
				return errors.New("成片或原路径已变更，已保留暂存的原片")
			}
			if parkedExists {
				current, e := os.Lstat(parked)
				if e != nil || !os.SameFile(info, current) || identity(from, current) != oldID || !safe(a.media, parked) {
					return errors.New("暂存的原片已变更，已停止删除")
				}
			}
		}
		if parkedExists {
			if e := os.Remove(parked); e != nil {
				return e
			}
			if discard {
				if e := syncDir(filepath.Dir(to)); e != nil {
					return e
				}
			}
		}
	} else {
		if parkedExists {
			if e := moveNew(parked, from); e != nil {
				return e
			}
		}
		if !matches(a.media, from, oldID) {
			return errors.New("原文件路径已变更")
		}
		if e := syncDir(filepath.Dir(from)); e != nil {
			return e
		}
	}
	if e := removeTemporary(a.media, j.Temp); e != nil {
		return e
	}
	if discard {
		j.DiscardOriginal = committed
		j.DeleteFileKey, j.FinalFileKey = "", ""
	} else if e := removeTemporary(a.out, a.backupStage(*j)); e != nil {
		return e
	}
	if (committed && !restore) || (!committed && restore) {
		j.Status = "replaced"
		return nil
	}
	if exists(j.Backup) {
		if !a.backupOK(*j) {
			return errors.New("备份路径已变更")
		}
		if e := os.Remove(j.Backup); e != nil {
			return e
		}
	}
	j.Backup, j.BackupID, j.RestoreID = "", "", ""
	j.OriginalPermissions = nil
	if restore {
		j.Status = "restored"
	} else {
		j.Status = "ready"
	}
	return nil
}

func (a *App) reconcile(j *Job) {
	if j.SourceDeletion {
		if e := a.reconcileSourceDeletion(j); e != nil {
			j.Status = "interrupted"
			if j.PermanentDeletion {
				j.Log += fmt.Sprintf("永久删除未完成：%v。请检查 %s 和 %s\n", e, j.Source.Path, j.parkedPath())
			} else {
				j.Log += fmt.Sprintf("删除或恢复未完成，已保留现存文件：%v；请检查 %s、%s 和 %s\n",
					e, j.Backup, j.Temp, j.parkedPath())
			}
		}
		return
	}
	dir := filepath.Dir(j.Source.Path)
	if !safe(a.media, dir) {
		j.Status = "interrupted"
		return
	}
	if j.DiscardOriginal || a.outputBackup(*j) {
		if e := a.reconcileOutputSwap(j); e != nil {
			j.Status = "interrupted"
			j.Log += fmt.Sprintf("替换或恢复未完成，已保留现存文件：%v；请检查 %s、%s 和 %s\n",
				e, j.Backup, j.Temp, j.parkedPath())
		}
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
		if matches(a.media, j.FinalPath, j.FinalID) && a.backupOK(*j) {
			j.Status = "replaced"
			return
		}
	} else {
		if a.backupOK(*j) {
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
				if j.Image != nil {
					os.Remove(j.Temp + "_exiftool_tmp")
				}
			}
			j.Status = "failed"
			j.Log += "服务中断，可重新开始"
		case "replacing", "restoring", "deleting", "purging":
			a.reconcile(j)
		default:
			continue
		}
		a.save(j.ID, j)
	}
}
func (a *App) cleanup() {
	for {
		a.cleanupExpiredBackups(time.Now())
		time.Sleep(time.Hour)
	}
}

// Called with a.Lock held so a restore cannot start during cleanup.
func (a *App) cleanBackup(j *Job) error {
	if j.Backup == "" || j.PermanentDeletion || (j.Status != "replaced" && j.Status != "source-deleted") {
		return errors.New("当前记录没有可清理的原片备份")
	}
	root, path, id := a.backupVersion(*j)
	parent, name := filepath.Split(j.Backup)
	parent = filepath.Clean(parent)
	if id == "" || !safe(root, parent) {
		return errors.New("原片备份路径异常")
	}
	relative, e := filepath.Rel(root, parent)
	if e != nil {
		return e
	}
	storage, e := os.OpenRoot(root)
	if e != nil {
		return e
	}
	defer storage.Close()
	dir, e := storage.OpenRoot(relative)
	if e != nil {
		return e
	}
	defer dir.Close()
	f, e := dir.Open(".")
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := dir.Lstat(name)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if e == nil {
		if !info.Mode().IsRegular() || identity(path, info) != id || !safe(root, j.Backup) {
			return errors.New("原片备份已变更，请检查备份文件")
		}
		if e := unix.Unlinkat(int(f.Fd()), name, 0); e != nil && !errors.Is(e, unix.ENOENT) {
			return e
		}
	}
	if e := f.Sync(); e != nil {
		return e
	}

	// Missing files can be reconciled on retry if an earlier unlink succeeded.
	next := *j
	next.Backup, next.BackupID, next.Expires, next.OriginalPermissions = "", "", 0, nil
	if e := a.save(j.ID, &next); e != nil {
		return e
	}
	*j = next
	a.notify()
	return nil
}

func (a *App) cleanupExpiredBackups(now time.Time) {
	a.Lock()
	defer a.Unlock()
	for _, j := range a.jobs {
		if j.Backup == "" || now.Unix() < j.Expires {
			continue
		}
		replaced := j.Status == "replaced" && matches(a.media, j.FinalPath, j.FinalID)
		deleted := j.Status == "source-deleted" && safe(a.media, filepath.Dir(j.Source.Path)) && !exists(j.Source.Path)
		if replaced || deleted {
			_ = a.cleanBackup(j)
		}
	}
}
