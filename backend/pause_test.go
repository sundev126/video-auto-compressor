package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPauseCompressionQueue(t *testing.T) {
	a := fixture(t)
	replacement := ready(t, a, "mp4")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	running := &Job{ID: "running-job", Status: "running", cancel: cancel}
	video := &Job{ID: "waiting-video", Status: "queued", Output: a.out, Options: preset(), Order: 1}
	photo := &Job{ID: "waiting-photo", Status: "queued", Output: a.out, Image: &ImageOptions{Format: "png"}, Order: 2}
	for _, job := range []*Job{running, video, photo} {
		a.jobs[job.ID] = job
	}
	router := a.router()
	post := func(path, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("X-VAC", "1")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusNoContent {
			t.Fatalf("%s returned %d: %s", path, res.Code, res.Body.String())
		}
	}
	post("/api/jobs/pause", `{"Paused":true}`)
	reopened, err := openApp(a.media, a.out, a.data)
	must(t, err)
	defer reopened.db.Close()
	if !reopened.compressionPaused || ctx.Err() != nil || running.Status != "running" {
		t.Fatal("pause must persist and allow the active compression to finish")
	}

	workerDone := make(chan struct{})
	go func() { defer close(workerDone); a.schedule() }()
	defer func() { close(a.wake); <-workerDone }()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	wait := func(condition func() bool) {
		t.Helper()
		for {
			a.Lock()
			changed := a.changed
			done := condition()
			a.Unlock()
			if done {
				return
			}
			select {
			case <-changed:
			case <-deadline.C:
				t.Fatal("timed out waiting for queue state")
			}
		}
	}
	a.Lock()
	running.Status = "ready"
	checked := a.changed
	signal(a.wake)
	a.Unlock()
	select {
	case <-checked:
	case <-deadline.C:
		t.Fatal("queue worker did not wake after the current job finished")
	}
	post("/api/job/"+replacement.ID+"/replace", `{"Confirm":true,"AllowLarger":true}`)
	wait(func() bool { return replacement.Status == "replaced" })
	a.Lock()
	held := video.Status == "queued" && photo.Status == "queued"
	a.Unlock()
	if !held {
		t.Fatal("queued video and image jobs must wait while paused")
	}
	post("/api/jobs/pause", `{"Paused":false}`)
	// These two jobs have no source. They can only fail once the worker starts them.
	wait(func() bool { return video.Status == "failed" && photo.Status == "failed" })
}
