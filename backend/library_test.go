package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibraryPagination(t *testing.T) {
	a := fixture(t)
	for i := range 60 {
		id := fmt.Sprintf("video-%02d", i)
		a.videos[id] = Video{ID: id, Path: filepath.Join(a.media, id+".mp4"), Size: 1000, Duration: float64(i + 1), Codec: "H264"}
	}
	a.images["photo"] = Video{ID: "photo", Path: filepath.Join(a.media, "photo.png"), Size: 1000, Codec: "PNG"}
	a.ignored["video-00"] = true
	job := &Job{ID: "job", Status: "running", Source: a.videos["video-01"]}
	a.jobs[job.ID] = job

	router := a.router()
	request := func(method, path, payload string, output any) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(payload))
		req.Header.Set("X-VAC", "1")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", path, res.Code, res.Body.String())
		}
		must(t, json.Unmarshal(res.Body.Bytes(), output))
	}
	type page struct {
		Items       []Video
		Page, Pages int
		Total       int
		Revision    string
		Summary     librarySummary
	}
	var first, second, last page
	request(http.MethodGet, "library/videos", "", &first)
	request(http.MethodGet, "library/videos?page=2", "", &second)
	request(http.MethodGet, "library/videos?page=999", "", &last)
	if first.Total != 58 || first.Summary.Count != 58 || first.Pages != 3 || last.Page != 3 ||
		len(first.Items) != 24 || len(second.Items) != 24 || len(last.Items) != 10 ||
		first.Items[0].ID != "video-02" || second.Items[0].ID != "video-26" || last.Items[9].ID != "video-59" {
		t.Fatalf("unexpected pagination: %d results, %d/%d/%d items", first.Total, len(first.Items), len(second.Items), len(last.Items))
	}
	for _, tc := range []struct{ query, id string }{
		{"videos?q=VIDEO-59", "video-59"}, {"videos?ignored=1", "video-00"},
		{"videos?sort=Duration", "video-59"}, {"images", "photo"},
	} {
		var result page
		request(http.MethodGet, "library/"+tc.query, "", &result)
		if len(result.Items) == 0 || result.Items[0].ID != tc.id {
			t.Fatalf("%s did not return %s first", tc.query, tc.id)
		}
	}
	var all page
	request(http.MethodGet, "library/videos?all=1", "", &all)
	if len(all.Items) != 58 {
		t.Fatalf("select all returned %d records", len(all.Items))
	}
	var selected struct{ IDs []string }
	request(http.MethodPost, "library/videos/selection", `{"IDs":["video-00","video-01","video-59"]}`, &selected)
	if len(selected.IDs) != 1 || selected.IDs[0] != "video-59" {
		t.Fatal("stale selection was not filtered", selected.IDs)
	}
	readCompact := func() string {
		t.Helper()
		var state map[string]json.RawMessage
		request(http.MethodGet, "state?compact=1", "", &state)
		if state["videos"] != nil || state["images"] != nil {
			t.Fatal("compact state included the media libraries")
		}
		var revision string
		must(t, json.Unmarshal(state["libraryRevision"], &revision))
		return revision
	}
	job.Percent = 50
	if readCompact() != first.Revision {
		t.Fatal("encode progress invalidated the media pages")
	}
	job.Status = "failed"
	if readCompact() == first.Revision {
		t.Fatal("returning a file to the library did not invalidate its pages")
	}
}
