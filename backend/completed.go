package main

import (
	"errors"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

// The caller holds a.Lock. Restores are prepared here and run outside the lock.
func (a *App) applyCompletedAction(j *Job, action string) error {
	if j == nil {
		return errors.New("任务不存在")
	}
	switch action {
	case "restore":
		return a.prepare(j, action)
	case "clean-backup":
		return a.cleanBackup(j)
	case "clean":
		if j.Status != "replaced" || !matches(a.media, j.FinalPath, j.FinalID) || !j.Result.valid(a.out) || j.OutputRemoved {
			return errors.New("输出副本不可用或替换后的文件已变更")
		}
		if err := os.Remove(j.Result.Path); err != nil {
			return err
		}
		j.OutputRemoved = true
		return a.save(j.ID, j)
	default:
		return errors.New("未知已完成任务操作")
	}
}

func (a *App) completedBatch(c *gin.Context) {
	var req struct {
		IDs     []string
		Action  string
		Confirm bool
	}
	if c.ShouldBindJSON(&req) != nil || !req.Confirm || len(req.IDs) == 0 {
		fail(c, "请选择已完成任务并确认操作")
		return
	}
	switch req.Action {
	case "restore", "clean-backup", "clean":
	default:
		fail(c, "未知已完成任务操作")
		return
	}

	accepted := []string{}
	rejected := map[string]string{}
	var restores []Job
	seen := map[string]bool{}
	a.Lock()
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		j := a.jobs[id]
		if err := a.applyCompletedAction(j, req.Action); err != nil {
			rejected[id] = err.Error()
			continue
		}
		accepted = append(accepted, id)
		if req.Action == "restore" {
			restores = append(restores, *j)
		}
	}
	if len(accepted) > 0 {
		a.notify()
	}
	a.Unlock()
	if len(restores) > 0 {
		go func() {
			for _, job := range restores {
				a.swap(job, true)
			}
		}()
	}
	c.JSON(http.StatusOK, gin.H{"accepted": accepted, "rejected": rejected})
}
