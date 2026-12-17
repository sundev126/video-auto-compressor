package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func queueDeleteFixture(t *testing.T, a *App, v Video) *Job {
	t.Helper()
	a.videos[v.ID] = v
	must(t, a.queueSourceDeletes([]string{v.ID}, false))
	return startDeleteFixture(t, a, v)
}

func startDeleteFixture(t *testing.T, a *App, v Video) *Job {
	t.Helper()
	for _, j := range a.jobs {
		if j.SourceDeletion && j.Source.ID == v.ID {
			j.Status = "deleting"
			must(t, a.save(j.ID, j))
			return j
		}
	}
	t.Fatal("missing deletion job")
	return nil
}

func TestPermanentDeleteWithoutBackup(t *testing.T) {
	a := fixture(t)
	v := sample(t, filepath.Join(a.media, "clip.mov"), "original")
	a.videos[v.ID] = v
	r := a.router()
	post := func(path string, payload map[string]any) int {
		body, e := json.Marshal(payload)
		must(t, e)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("X-VAC", "1")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		return res.Code
	}
	endpoint := "/api/videos/delete-permanently"
	for _, input := range []map[string]any{
		{"ID": v.ID}, {"IDs": []string{v.ID}, "Confirm": true}, {"ID": "missing", "Confirm": true},
	} {
		if post(endpoint, input) != http.StatusBadRequest || len(a.jobs) != 0 || !v.valid(a.media) {
			t.Fatal("invalid permanent deletion changed the source or created a job")
		}
	}
	occupied := &Job{ID: token(), Source: v, Status: "ready"}
	a.jobs[occupied.ID] = occupied
	if post(endpoint, map[string]any{"ID": v.ID, "Confirm": true}) != http.StatusBadRequest {
		t.Fatal("pending review did not prevent deletion")
	}
	delete(a.jobs, occupied.ID)
	if post(endpoint, map[string]any{"ID": v.ID, "Confirm": true}) != http.StatusNoContent || !v.valid(a.media) {
		t.Fatal("confirmed permanent deletion was not queued")
	}
	j := startDeleteFixture(t, a, v)
	a.finishFileOperation(*j, a.deleteSource(*j))
	if !j.PermanentDeletion || j.Status != "source-deleted" || j.Backup != "" || j.Expires != 0 ||
		exists(v.Path) || exists(j.parkedPath()) || exists(a.backupDir()) {
		t.Fatal(j.Status, j.Log)
	}
	if post("/api/job/"+j.ID+"/restore", map[string]any{"Confirm": true}) != http.StatusBadRequest {
		t.Fatal("permanent deletion could be restored")
	}
}

func TestPermanentDeleteRestart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		unlink  bool
		changed bool
		want    string
	}{
		{name: "before unlink", want: "source-deleted"},
		{name: "after unlink", unlink: true, want: "source-deleted"},
		{name: "different file in parking path", changed: true, want: "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fixture(t)
			v := sample(t, filepath.Join(a.media, "clip.mov"), "original")
			a.videos[v.ID] = v
			must(t, a.queueSourceDeletes([]string{v.ID}, true))
			j := startDeleteFixture(t, a, v)
			must(t, a.deleteSource(*j))
			parked := j.parkedPath()
			if tc.unlink {
				j.Status = "purging"
				must(t, a.save(j.ID, j))
				must(t, os.Remove(parked))
			}
			if tc.changed {
				info, e := os.Stat(parked)
				must(t, e)
				must(t, moveNew(parked, parked+".held"))
				must(t, os.WriteFile(parked, []byte("replaced"), 0644))
				must(t, os.Chtimes(parked, info.ModTime(), info.ModTime()))
			}
			reopened, e := openApp(a.media, a.out, a.data)
			must(t, e)
			defer reopened.db.Close()
			reopened.recoverJobs()
			got := reopened.jobs[j.ID]
			if got.Status != tc.want || exists(v.Path) || exists(parked) != tc.changed || exists(a.backupDir()) {
				t.Fatal(got.Status, got.Log)
			}
		})
	}
}

func TestDeleteSelectionConfirmation(t *testing.T) {
	a := fixture(t)
	v := sample(t, filepath.Join(a.media, "clip.mov"), "original")
	a.videos[v.ID] = v
	r := a.router()
	post := func(confirm bool, ids ...string) int {
		payload, e := json.Marshal(map[string]any{"Confirm": confirm, "IDs": ids})
		must(t, e)
		req := httptest.NewRequest(http.MethodPost, "/api/videos/delete", bytes.NewReader(payload))
		req.Header.Set("X-VAC", "1")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		return res.Code
	}
	if post(false, v.ID) != http.StatusBadRequest || post(true, v.ID, "missing") != http.StatusBadRequest ||
		len(a.jobs) != 0 || !v.valid(a.media) {
		t.Fatal("unconfirmed or invalid selection affected a video")
	}
	if post(true, v.ID, v.ID) != http.StatusNoContent || len(a.jobs) != 1 || !v.valid(a.media) {
		t.Fatal("confirmed selection was not queued exactly once")
	}
	if post(true, v.ID) != http.StatusBadRequest {
		t.Fatal("queued source accepted a conflicting delete")
	}
}

func TestDeleteBackupAndRestore(t *testing.T) {
	a := fixture(t)
	v := sample(t, filepath.Join(a.media, "clip.mov"), "original contents")
	uid, gid := os.Geteuid(), os.Getegid()
	if uid == 0 {
		uid, gid = 12345, 23456
		must(t, os.Chown(v.Path, uid, gid))
	}
	must(t, os.Chmod(v.Path, 0640))
	acl := setTestReadACL(t, v.Path)
	j := queueDeleteFixture(t, a, v)
	a.finishFileOperation(*j, a.deleteSource(*j))
	backup := j.Backup
	if j.Status != "source-deleted" || !a.backupOK(*j) || exists(v.Path) || exists(j.parkedPath()) {
		t.Fatal(j.Status, j.Log)
	}
	if filepath.Dir(backup) != a.backupDir() {
		t.Fatal("backup outside the managed output directory")
	}
	sample(t, v.Path, "new file")
	if a.prepare(j, "restore") == nil || !a.backupOK(*j) {
		t.Fatal("restore accepted an occupied path")
	}
	must(t, os.Remove(v.Path))
	must(t, a.prepare(j, "restore"))
	a.swap(*j, true)
	if j.Status != "restored" || exists(backup) || !v.valid(a.media) {
		t.Fatal(j.Status, j.Log)
	}
	restored, e := os.ReadFile(v.Path)
	must(t, e)
	f, e := openRegularFile(v.Path)
	must(t, e)
	defer f.Close()
	actual, e := readPermissions(f)
	must(t, e)
	want := filePermissions{UID: uid, GID: gid, Mode: 0640, ACL: map[string][]byte{"system.posix_acl_access": acl}}
	if string(restored) != "original contents" || !actual.equal(want) {
		t.Fatal("restored bytes or permissions differ")
	}
}

func TestDeleteBackupRecovery(t *testing.T) {
	for _, removeOriginal := range []bool{false, true} {
		t.Run(map[bool]string{false: "before rename", true: "after rename"}[removeOriginal], func(t *testing.T) {
			a := fixture(t)
			v := sample(t, filepath.Join(a.media, "clip.mov"), "original")
			j := queueDeleteFixture(t, a, v)
			must(t, a.deleteSource(*j))
			if !removeOriginal {
				must(t, moveNew(j.parkedPath(), v.Path))
			}
			reopened, e := openApp(a.media, a.out, a.data)
			must(t, e)
			defer reopened.db.Close()
			reopened.recoverJobs()
			got := reopened.jobs[j.ID]
			if !removeOriginal {
				if got.Status != "delete-failed" || !v.valid(a.media) || exists(j.Backup) {
					t.Fatal(got.Status, got.Log)
				}
				return
			}
			if got.Status != "source-deleted" || exists(v.Path) || exists(j.parkedPath()) || !reopened.backupOK(*got) {
				t.Fatal(got.Status, got.Log)
			}
			must(t, reopened.prepare(got, "restore"))
			must(t, reopened.restoreDeletedSource(*got))
			again, e := openApp(a.media, a.out, a.data)
			must(t, e)
			defer again.db.Close()
			again.recoverJobs()
			if again.jobs[j.ID].Status != "restored" || !v.valid(a.media) || exists(j.Backup) {
				t.Fatal("restore failed after restart")
			}
		})
	}
}

func TestDeleteBackupTamperAndExpiry(t *testing.T) {
	a := fixture(t)
	v := sample(t, filepath.Join(a.media, "clip.mov"), "original")
	j := queueDeleteFixture(t, a, v)
	a.finishFileOperation(*j, a.deleteSource(*j))
	if j.Status != "source-deleted" {
		t.Fatal(j.Status, j.Log)
	}
	backup := j.Backup
	info, e := os.Stat(backup)
	must(t, e)
	must(t, os.WriteFile(backup, []byte("tampered"), 0600))
	must(t, os.Chtimes(backup, info.ModTime(), info.ModTime()))
	must(t, a.prepare(j, "restore"))
	a.swap(*j, true)
	if j.Status != "source-deleted" || exists(v.Path) || !strings.Contains(j.Log, "校验失败") {
		t.Fatal(j.Status, j.Log)
	}
	a.cleanupExpiredBackups(time.Unix(j.Expires-1, 0))
	if !exists(backup) {
		t.Fatal("deleted backup before expiry")
	}
	a.cleanupExpiredBackups(time.Unix(j.Expires, 0))
	if j.Backup != "" || exists(backup) || exists(v.Path) {
		t.Fatal("expired backup was not cleaned up")
	}
}
