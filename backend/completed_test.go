package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCompletedBatchActions(t *testing.T) {
	for _, action := range []string{"restore", "clean-backup", "clean"} {
		t.Run(action, func(t *testing.T) {
			a := fixture(t)
			video := ready(t, a, "mkv")
			photo := &Job{ID: token(), Status: "ready", Image: &ImageOptions{},
				Source: sample(t, filepath.Join(a.media, "photo.png"), "original photo"),
				Result: sample(t, filepath.Join(a.out, "photo.jpg"), "compressed photo")}
			var err error
			photo.Checksum, err = checksum(photo.Result.Path)
			must(t, err)
			a.jobs[photo.ID] = photo
			for _, j := range []*Job{video, photo} {
				must(t, a.prepare(j, "replace"))
				a.swap(*j, false)
				if j.Status != "replaced" {
					t.Fatal(j.Status, j.Log)
				}
			}
			deleted := queueDeleteFixture(t, a, sample(t, filepath.Join(a.media, "deleted.mov"), "deleted original"))
			a.finishFileOperation(*deleted, a.deleteSource(*deleted))
			jobs := []*Job{video, photo, deleted}
			backups := []string{video.Backup, photo.Backup, deleted.Backup}

			router := a.router()
			post := func(confirm bool) *httptest.ResponseRecorder {
				t.Helper()
				body, err := json.Marshal(map[string]any{
					"IDs": []string{video.ID, photo.ID, video.ID, deleted.ID, "missing"}, "Action": action, "Confirm": confirm,
				})
				must(t, err)
				req := httptest.NewRequest(http.MethodPost, "/api/jobs/completed", bytes.NewReader(body))
				req.Header.Set("X-VAC", "1")
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				return res
			}
			if res := post(false); res.Code != http.StatusBadRequest {
				t.Fatal("unconfirmed operation accepted", res.Code)
			}
			res := post(true)
			if res.Code != http.StatusOK {
				t.Fatal(res.Code, res.Body.String())
			}
			var result struct {
				Accepted []string
				Rejected map[string]string
			}
			must(t, json.Unmarshal(res.Body.Bytes(), &result))
			want := []string{video.ID, photo.ID}
			if action != "clean" {
				want = append(want, deleted.ID)
			}
			if !slices.Equal(result.Accepted, want) || result.Rejected["missing"] == "" ||
				(action == "clean" && result.Rejected[deleted.ID] == "") {
				t.Fatal("unexpected batch result", result)
			}

			if action == "restore" {
				deadline := time.After(10 * time.Second)
				for {
					a.Lock()
					changed := a.changed
					done := !slices.ContainsFunc(jobs, func(job *Job) bool { return job.Status != "restored" })
					a.Unlock()
					if done {
						break
					}
					select {
					case <-changed:
					case <-deadline:
						t.Fatal("batch restore did not complete")
					}
				}
			}
			for i, job := range jobs {
				if exists(backups[i]) != (action == "clean") ||
					(!job.SourceDeletion && job.Result.valid(a.out) != (action != "clean")) ||
					(!job.SourceDeletion && job.OutputRemoved != (action == "clean")) {
					t.Fatal("unexpected backup or output state", job.Source.Path)
				}
				if action == "restore" {
					sum, err := checksum(job.Source.Path)
					must(t, err)
					if sum != job.SourceHash {
						t.Fatal("restored original differs", job.Source.Path)
					}
				} else if !job.SourceDeletion && !matches(a.media, job.FinalPath, job.FinalID) {
					t.Fatal("cleanup changed the installed result", job.FinalPath)
				}
			}
		})
	}
}
