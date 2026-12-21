package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestBatchReviewActions(t *testing.T) {
	for _, tc := range []struct{ action, status string }{
		{"replace", "replaced"},
		{"replace-permanently", "replaced"},
		{"dismiss", "archived"},
		{"delete", "deleted"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			a := fixture(t)
			for _, id := range []string{"a", "b", "larger"} {
				output := "result"
				if id == "larger" {
					output = "a result larger than the original"
				}
				sourceExt, resultExt := ".mov", ".mp4"
				if id == "b" {
					sourceExt, resultExt = ".png", ".jpg"
				}
				j := &Job{ID: id, Status: "ready", Options: preset(),
					Source: sample(t, filepath.Join(a.media, id+sourceExt), "original"),
					Result: sample(t, filepath.Join(a.out, id+resultExt), output),
				}
				var err error
				if id == "b" {
					// Pending image jobs from older versions had no source hash.
					j.Image = &ImageOptions{}
					j.Options = Options{}
				} else {
					j.SourceHash, err = checksum(j.Source.Path)
					must(t, err)
				}
				j.Checksum, err = checksum(j.Result.Path)
				must(t, err)
				a.jobs[id] = j
			}

			router := a.router()
			post := func(confirm bool) *httptest.ResponseRecorder {
				body, err := json.Marshal(map[string]any{
					"IDs": []string{"a", "b", "a", "missing", "larger"}, "Action": tc.action, "Confirm": confirm,
				})
				must(t, err)
				req := httptest.NewRequest("POST", "/api/jobs/review", bytes.NewReader(body))
				req.Header.Set("X-VAC", "1")
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				return res
			}
			if res := post(false); res.Code != http.StatusBadRequest {
				t.Fatalf("unconfirmed batch accepted: %d", res.Code)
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
			expected := []string{"a", "b"}
			if tc.status != "replaced" {
				expected = append(expected, "larger")
			} else if result.Rejected["larger"] == "" {
				t.Fatal("size increase guard missing")
			}
			if !slices.Equal(result.Accepted, expected) || result.Rejected["missing"] == "" {
				t.Fatal("unexpected batch result", result)
			}

			deadline := time.After(5 * time.Second)
			for {
				a.Lock()
				changed := a.changed
				pending := false
				for _, id := range expected {
					job := a.jobs[id]
					if job.Status == "replacing" {
						pending = true
						continue
					}
					if job.Status != tc.status ||
						exists(job.Result.Path) != (tc.status != "deleted") ||
						exists(job.Source.Path) != (tc.status != "replaced") ||
						a.backupOK(*job) != (tc.action == "replace") {
						a.Unlock()
						t.Fatal("unexpected review result", id, job.Status, job.Log)
					}
					if job.Image != nil && job.Status == "replaced" &&
						(job.FinalPath != filepath.Join(a.media, id+".jpg") || job.SourceHash == "") {
						a.Unlock()
						t.Fatal("image replacement lost its format or source checksum", job.FinalPath)
					}
				}
				a.Unlock()
				if !pending {
					break
				}
				select {
				case <-changed:
				case <-deadline:
					t.Fatal("batch replacement timed out")
				}
			}
		})
	}
}

func TestImageSwapAndRestore(t *testing.T) {
	for _, tc := range []struct{ sourceExt, resultExt, installedExt string }{
		{".png", ".jpg", ".jpg"},
		{".JPEG", ".jpg", ".JPEG"},
		{".heic", ".webp", ".webp"},
	} {
		t.Run(tc.sourceExt+" to "+tc.resultExt, func(t *testing.T) {
			a := fixture(t)
			j := &Job{ID: token(), Status: "ready", Image: &ImageOptions{},
				Source: sample(t, filepath.Join(a.media, "holiday"+tc.sourceExt), "original image"),
				Result: sample(t, filepath.Join(a.out, "holiday (1)"+tc.resultExt), "compressed"),
			}
			var err error
			j.Checksum, err = checksum(j.Result.Path)
			must(t, err)
			originalHash, err := checksum(j.Source.Path)
			must(t, err)
			expectedPath := filepath.Join(a.media, "holiday"+tc.installedExt)
			a.jobs[j.ID] = j
			if expectedPath != j.Source.Path {
				other := sample(t, expectedPath, "existing image")
				if a.applyReviewAction(j, "replace", false) == nil || !other.valid(a.media) {
					t.Fatal("allowed an image to overwrite an existing target")
				}
				must(t, os.Remove(expectedPath))
			}
			must(t, a.applyReviewAction(j, "replace", false))
			a.swap(*j, false)
			if j.Status != "replaced" || j.FinalPath != expectedPath || j.SourceHash != originalHash || !a.backupOK(*j) {
				t.Fatal(j.Status, j.FinalPath, j.Log)
			}
			installedHash, err := checksum(j.FinalPath)
			must(t, err)
			if installedHash != j.Checksum {
				t.Fatal("replacement differs from the accepted result")
			}
			backup := j.Backup
			must(t, a.prepare(j, "restore"))
			a.swap(*j, true)
			restoredHash, err := checksum(j.Source.Path)
			must(t, err)
			if j.Status != "restored" || restoredHash != originalHash || exists(backup) || !j.Result.valid(a.out) ||
				(expectedPath != j.Source.Path && exists(expectedPath)) {
				t.Fatal("original was not restored", j.Status, j.Log)
			}
		})
	}
}
