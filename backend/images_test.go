package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

func TestImageCompression(t *testing.T) {
	for _, command := range []string{"ffmpeg", "vips", "exiftool"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skip(command + " not installed")
		}
	}
	a := fixture(t)
	a.cfg.Stable = 0
	path := filepath.Join(a.media, "photos", "透明.PNG")
	must(t, os.Mkdir(filepath.Dir(path), 0750))
	img := image.NewNRGBA(image.Rect(0, 0, 100, 70))
	for y := 0; y < 70; y++ {
		for x := 0; x < 50; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 240, A: 160})
		}
	}
	var original bytes.Buffer
	must(t, png.Encode(&original, img))
	must(t, os.WriteFile(path, original.Bytes(), 0644))
	// APNG declares acTL after IHDR. Skip it even though the default PNG frame is decodable.
	animated := append([]byte{}, original.Bytes()[:33]...)
	animated = append(animated, []byte("\x00\x00\x00\x08acTL\x00\x00\x00\x02\x00\x00\x00\x00\xf3\x8d\x93\x70")...)
	animated = append(animated, original.Bytes()[33:]...)
	must(t, os.WriteFile(filepath.Join(a.media, "animated.png"), animated, 0644))
	must(t, os.Symlink(path, filepath.Join(a.media, "link.png")))

	ctx, cancel := context.WithCancel(context.Background())
	monitorDone := make(chan struct{})
	go func() { defer close(monitorDone); a.monitor(ctx) }()
	defer func() { cancel(); <-monitorDone }()
	deadline := time.After(10 * time.Second)
	wait := func(condition func() bool) {
		t.Helper()
		for {
			a.Lock()
			changed := a.changed
			ready := condition()
			a.Unlock()
			if ready {
				return
			}
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("timed out waiting for the image scan or job")
			}
		}
	}
	wait(func() bool { return a.scanTime != 0 })
	a.Lock()
	var source Video
	for _, v := range a.images {
		source = v
	}
	imageCount, videoCount := len(a.images), len(a.videos)
	a.Unlock()
	if imageCount != 1 || videoCount != 0 || source.Path != path || source.Codec != "PNG" {
		t.Fatal("unexpected scan result", imageCount, videoCount, source)
	}
	must(t, os.Mkdir(filepath.Join(a.out, "photos"), 0750))
	previous := sample(t, filepath.Join(a.out, "photos", "透明.png"), "keep this file")

	router := a.router()
	request := func(method, path string, payload any, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(payload)
		must(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("X-VAC", "1")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.Code, status, res.Body.String())
		}
		return res
	}
	request(http.MethodPost, "/api/images/jobs", map[string]any{"IDs": []string{source.ID}}, http.StatusBadRequest)
	request(http.MethodPost, "/api/images/jobs", map[string]any{
		"IDs": []string{source.ID}, "Image": ImageOptions{Format: "png", MaxEdge: 43},
	}, http.StatusNoContent)
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); a.schedule() }()
	var job Job
	wait(func() bool {
		for _, j := range a.jobs {
			job = *j
			return !j.active()
		}
		return false
	})
	defer func() { close(a.wake); <-workerDone }()
	if job.Status != "ready" || job.Encoder != "libvips/png" || job.Result.Width != 43 || job.Result.Height != 30 ||
		job.Result.Path != filepath.Join(a.out, "photos", "透明 (1).png") || !previous.valid(a.out) {
		t.Fatal("unexpected image result", job.Status, job.Result, job.Log)
	}
	originalHash, err := checksum(path)
	must(t, err)
	if job.SourceHash != originalHash {
		t.Fatal("missing original image checksum")
	}
	result := request(http.MethodGet, "/api/media/"+job.ID+"/result?download=1", nil, http.StatusOK)
	if result.Header().Get("Content-Type") != "image/png" || result.Header().Get("Content-Disposition") == "" {
		t.Fatal(result.Header())
	}
	decoded, err := png.Decode(result.Body)
	must(t, err)
	_, _, _, transparent := decoded.At(42, 29).RGBA()
	_, _, _, translucent := decoded.At(0, 0).RGBA()
	if transparent != 0 || translucent < 0x9f9f || translucent > 0xa1a1 {
		t.Fatal("alpha was not preserved", transparent, translucent)
	}
	request(http.MethodGet, "/api/media/"+source.ID+"/thumb", nil, http.StatusOK)
	request(http.MethodPost, "/api/job/"+job.ID+"/replace", map[string]bool{"AllowLarger": true}, http.StatusBadRequest)
	request(http.MethodPost, "/api/jobs/review", map[string]any{
		"IDs": []string{job.ID}, "Action": "delete", "Confirm": true,
	}, http.StatusOK)
	if exists(job.Result.Path) {
		t.Fatal("result was not deleted")
	}
	contents, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(contents, original.Bytes()) {
		t.Fatal("original image changed")
	}
}

func TestHEIFPreviewAndDownload(t *testing.T) {
	for _, command := range []string{"vips", "vipsheader"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skip(command + " not installed")
		}
	}
	a := fixture(t)
	// A synthetic 100 × 140 image generated with vips black and heif-enc.
	original, err := os.ReadFile(filepath.Join("testdata", "portrait.heic"))
	must(t, err)
	path := filepath.Join(a.media, "album [page=1].HEIC")
	must(t, os.WriteFile(path, original, 0644))
	source, err := probeImage(path, imageFormat(".heic"))
	must(t, err)
	if source.Width != 100 || source.Height != 140 || source.Codec != "HEIF" {
		t.Fatal("unexpected HEIC metadata", source)
	}
	a.images[source.ID] = source
	router := a.router()
	for _, tc := range []struct {
		request, mime string
		original      bool
	}{
		{"source", "image/webp", false},
		{"thumb", "image/webp", false},
		{"source?download=1", "image/heic", true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/media/"+source.ID+"/"+tc.request, nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusOK || res.Header().Get("Content-Type") != tc.mime {
			t.Fatalf("%s returned %d with headers %v", tc.request, res.Code, res.Header())
		}
		if tc.original {
			if res.Header().Get("Content-Disposition") == "" || !bytes.Equal(res.Body.Bytes(), original) {
				t.Fatal("download did not contain the original HEIC")
			}
			continue
		}
		cfg, err := webp.DecodeConfig(res.Body)
		must(t, err)
		if cfg.Width != source.Width || cfg.Height != source.Height {
			t.Fatal("unexpected preview size", cfg)
		}
	}
	out := filepath.Join(a.out, "result.webp")
	must(t, encodeImagePreview(context.Background(), source, out, ImageOptions{Quality: 80, MaxEdge: 70}, 1))
	result, err := probeImage(out, "webp")
	must(t, err)
	if result.Width != 50 || result.Height != 70 {
		t.Fatal("HEIC result dimensions did not respect the longest edge", result)
	}
}

func TestImageCaptureMetadata(t *testing.T) {
	for _, command := range []string{"vips", "vipsheader", "exiftool"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skip(command + " not installed")
		}
	}
	a := fixture(t)
	fixture, err := os.ReadFile(filepath.Join("testdata", "portrait.heic"))
	must(t, err)
	path := filepath.Join(a.media, "tagged.HEIC")
	must(t, os.WriteFile(path, fixture, 0644))
	log, err := exec.Command("exiftool", "-overwrite_original", "-Make=Apple", "-Model=iPhone Test",
		"-LensModel=Test Lens", "-GPSLatitude=10.1234", "-GPSLatitudeRef=S",
		"-GPSLongitude=20.2345", "-GPSLongitudeRef=W", "-DateTimeOriginal=2025:06:07 12:34:56", path).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(log))
	}
	source, err := probeImage(path, "heif")
	must(t, err)
	for _, format := range []string{"jpeg", "png"} {
		t.Run(format, func(t *testing.T) {
			j := &Job{ID: token(), Source: source, Output: a.out,
				Image: &ImageOptions{Format: format, Quality: 85, MaxEdge: 70}}
			j.Temp = filepath.Join(a.out, ".vac-"+j.ID+"."+j.outputFormat())
			a.jobs[j.ID] = j
			result, _, err := a.process(context.Background(), *j, Hardware{}, 1)
			must(t, err)
			if result.Width != 50 || result.Height != 70 || filepath.Ext(result.Path) != "."+j.outputFormat() {
				t.Fatal("unexpected output", result)
			}
			log, err := exec.Command("exiftool", "-n", "-s3", "-Model", "-LensModel", "-GPSLatitude", "-GPSLongitude", result.Path).Output()
			must(t, err)
			if string(log) != "iPhone Test\nTest Lens\n-10.1234\n-20.2345\n" {
				t.Fatal("capture tags changed", string(log))
			}
		})
	}
}
