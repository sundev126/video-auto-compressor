package main

import (
	"errors"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

// The caller holds a.Lock.
func (a *App) applyReviewAction(j *Job, action string, allowLarger bool) error {
	if j == nil || j.Status != "ready" || j.SourceDeletion {
		return errors.New("任务已不在待验收列表")
	}
	switch action {
	case "replace", "replace-permanently":
		if j.Image != nil {
			return errors.New("图片压缩仅支持保留或删除输出副本")
		}
		if !allowLarger && j.Result.Size > j.Source.Size {
			return errors.New("输出比原片更大，需额外确认")
		}
		return a.prepare(j, action)
	case "dismiss":
		j.Status = "archived"
	case "delete":
		if !j.Result.valid(a.out) {
			return errors.New("压缩结果已变更")
		}
		if err := os.Remove(j.Result.Path); err != nil {
			return err
		}
		j.Status = "deleted"
	default:
		return errors.New("未知验收操作")
	}
	return a.save(j.ID, j)
}

func (a *App) reviewBatch(c *gin.Context) {
	var req struct {
		IDs                  []string
		Action               string
		Confirm, AllowLarger bool
	}
	if c.ShouldBindJSON(&req) != nil || !req.Confirm || len(req.IDs) == 0 {
		fail(c, "请选择待验收文件并确认操作")
		return
	}
	switch req.Action {
	case "replace", "replace-permanently", "dismiss", "delete":
	default:
		fail(c, "未知验收操作")
		return
	}

	accepted := []string{}
	rejected := map[string]string{}
	var replacements []Job
	seen := map[string]bool{}
	a.Lock()
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		job := a.jobs[id]
		if err := a.applyReviewAction(job, req.Action, req.AllowLarger); err != nil {
			rejected[id] = err.Error()
			continue
		}
		accepted = append(accepted, id)
		if job.Status == "replacing" {
			replacements = append(replacements, *job)
		}
	}
	if len(accepted) > 0 {
		if len(replacements) == 0 {
			signal(a.wake)
		}
		a.notify()
	}
	a.Unlock()
	if len(replacements) > 0 {
		go func() {
			for _, job := range replacements {
				a.swap(job, false)
			}
		}()
	}
	c.JSON(http.StatusOK, gin.H{"accepted": accepted, "rejected": rejected})
}
