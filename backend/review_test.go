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
				j := &Job{ID: id, Status: "ready", Options: preset(),
					Source: sample(t, filepath.Join(a.media, id+".mov"), "original"),
					Result: sample(t, filepath.Join(a.out, id+".mp4"), output),
				}
				var err error
				j.SourceHash, err = checksum(j.Source.Path)
				must(t, err)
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
