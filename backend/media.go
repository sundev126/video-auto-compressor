package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"
)

type Video struct {
	AudioRates                          []int
	ID, Path, Name, Codec, HDR          string
	Size, Modified                      int64
	Width, Height, Bitrate, Audio, Subs int
	Duration                            float64
}

func free(p string) int64 {
	var s unix.Statfs_t
	if unix.Statfs(p, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * s.Bsize
}
func writable(p string) bool { return unix.Access(p, unix.W_OK) == nil }
func identity(path string, info os.FileInfo) string {
	return digest(fmt.Sprintf("%s/%d/%d", path, info.Size(), info.ModTime().UnixNano()))
}
func (v Video) valid(root string) bool {
	info, e := os.Lstat(v.Path)
	return e == nil && info.Mode().IsRegular() && safe(root, v.Path) && identity(v.Path, info) == v.ID
}
func probe(p string) (Video, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	raw, e := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-show_streams", "-show_format", "-of", "json", p).Output()
	if e != nil {
		return Video{}, fmt.Errorf("无法读取视频 %s：%w", p, e)
	}
	var meta struct {
		Format  struct{ Duration string }
		Streams []struct {
			Codec_name, Codec_type, Bit_rate, Color_transfer string
			Width, Height                                    int
			Disposition                                      struct{ Attached_pic int }
			SideData                                         []struct{ Rotation int } `json:"side_data_list"`
		}
	}
	if e = json.Unmarshal(raw, &meta); e != nil {
		return Video{}, e
	}
	info, e := os.Stat(p)
	if e != nil {
		return Video{}, e
	}
	v := Video{ID: identity(p, info), Path: p, Name: info.Name(), Size: info.Size(), Modified: info.ModTime().Unix()}
	v.Duration, _ = strconv.ParseFloat(meta.Format.Duration, 64)
	for _, s := range meta.Streams {
		switch s.Codec_type {
		case "audio":
			v.Audio++
			rate, _ := strconv.Atoi(s.Bit_rate)
			v.AudioRates = append(v.AudioRates, rate/1000)
		case "subtitle":
			v.Subs++
		case "video":
			if v.Width > 0 || s.Disposition.Attached_pic != 0 {
				continue
			}
			v.Width, v.Height = s.Width, s.Height
			for _, data := range s.SideData {
				if rotation := data.Rotation % 180; rotation == 90 || rotation == -90 {
					v.Width, v.Height = v.Height, v.Width
					break
				}
			}
			v.Codec = strings.ToUpper(s.Codec_name)
			if s.Color_transfer == "smpte2084" || s.Color_transfer == "arib-std-b67" {
				v.HDR = s.Color_transfer
			}
			n, _ := strconv.Atoi(s.Bit_rate)
			v.Bitrate = n / 1000
		}
	}
	if v.Width == 0 || v.Duration <= 0 || math.IsInf(v.Duration, 0) || math.IsNaN(v.Duration) {
		return Video{}, errors.New("无法识别视频时长或画面：" + p)
	}
	if v.Bitrate == 0 {
		v.Bitrate = int(float64(v.Size) * 0.008 / v.Duration)
	}
	return v, nil
}

func (a *App) monitor(ctx context.Context) {
	w, _ := fsnotify.NewWatcher()
	if w != nil {
		defer w.Close()
		go a.listen(w)
	}
	var next time.Time
	signal(a.scan)
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.watch:
			if w != nil {
				for _, p := range w.WatchList() {
					w.Remove(p)
				}
			}
		case <-a.scan:
		case <-time.After(time.Until(next)):
		}
		a.Lock()
		cfg, prev, prevImages := a.cfg, a.videos, a.images
		a.scanning = true
		a.notify()
		a.Unlock()
		upcoming := time.Now().Add(time.Duration(cfg.Interval) * time.Minute)
		found := map[string]Video{}
		images := map[string]Video{}
		issue := ""
		outputInfo, _ := os.Stat(a.out)
		for _, root := range cfg.Sources {
			if !safe(a.media, root) || inside(a.out, root) {
				issue = "目录不可访问：" + root
				continue
			}
			err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					issue = err.Error()
					return nil
				}
				if d.Type()&os.ModeSymlink != 0 {
					return nil
				}
				if d.IsDir() {
					if info, err := d.Info(); err == nil && outputInfo != nil && os.SameFile(info, outputInfo) {
						return filepath.SkipDir
					}
					if p != root && (!cfg.Recursive || inside(a.out, p) || strings.HasPrefix(d.Name(), ".vac-")) {
						return filepath.SkipDir
					}
					if cfg.Watch && w != nil {
						if e := w.Add(p); e != nil {
							issue = "监听异常，保留定时扫描：" + e.Error()
						}
					}
					return nil
				}
				if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
					return nil
				}
				ext := strings.ToLower(filepath.Ext(p))
				format := imageFormat(ext)
				threshold, previous, current := cfg.Threshold, prev, found
				if format != "" {
					threshold, previous, current = cfg.ImageThreshold, prevImages, images
				} else if !strings.Contains(" .mp4 .mkv .avi .mov .m4v .wmv .flv .ts .m2ts .webm .mpeg .mpg ", " "+ext+" ") || ext == "" {
					return nil
				}
				info, e := d.Info()
				if e != nil || float64(info.Size()) <= threshold*1e6 {
					return nil
				}
				stable := info.ModTime().Add(time.Duration(cfg.Stable) * time.Second)
				if time.Now().Before(stable) {
					if stable.Before(upcoming) {
						upcoming = stable
					}
					return nil
				}
				id := identity(p, info)
				if v, ok := previous[id]; ok {
					current[id] = v
					return nil
				}
				if _, ok := current[id]; ok {
					return nil
				}
				if format != "" {
					if img, e := probeImage(p, format); e == nil && img.ID == id && img.valid(a.media) {
						current[id] = img
					} else if format == "heif" && errors.Is(e, exec.ErrNotFound) {
						issue = "读取 HEIC/HEIF 照片需要安装 libvips 命令行工具"
					}
					return nil
				}
				v, e := probe(p)
				if e != nil {
					issue = e.Error()
					return nil
				}
				if v.ID == id && v.valid(a.media) {
					found[id] = v
				}
				return nil
			})
			if err != nil {
				issue = err.Error()
			}
		}
		a.Lock()
		if reflect.DeepEqual(a.cfg, cfg) {
			if !sameLibraryFiles(a.videos, found) || !sameLibraryFiles(a.images, images) {
				a.libraryRevision = token()
			}
			a.videos = found
			a.images = images
			a.scanTime = time.Now().Unix()
			a.issue = issue
		}
		a.scanning = false
		a.notify()
		a.Unlock()
		next = upcoming
	}
}
func (a *App) listen(w *fsnotify.Watcher) {
	var timer <-chan time.Time
	for {
		select {
		case _, ok := <-w.Events:
			if !ok {
				return
			}
			if timer == nil {
				timer = time.After(time.Second)
			}
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
			signal(a.scan)
		case <-timer:
			timer = nil
			signal(a.scan)
		}
	}
}

var thumbs = make(chan struct{}, 2)
var previews = make(chan struct{}, 2)
var cacheMu sync.Mutex

func (a *App) stream(c *gin.Context) {
	id, kind := c.Param("id"), c.Param("kind")
	a.Lock()
	v, root := a.videos[id], a.media
	img, isImage := a.images[id]
	if isImage {
		v = img
	}
	if j := a.jobs[id]; j != nil {
		isImage = j.Image != nil
		v = j.Source
		if kind == "result" {
			v = j.Result
			root = a.out
		}
	}
	a.Unlock()
	if v.ID == "" || !v.valid(root) {
		c.Status(404)
		return
	}
	if isImage {
		a.streamImage(c, v, root, kind)
		return
	}
	if kind == "thumb" {
		path := filepath.Join(a.data, v.ID+".jpg")
		if _, err := os.Stat(path); err != nil {
			select {
			case thumbs <- struct{}{}:
				defer func() { <-thumbs }()
			case <-c.Request.Context().Done():
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
			defer cancel()
			img, e := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-ss", fmt.Sprint(math.Min(v.Duration/4, 10)), "-protocol_whitelist", "file,pipe", "-i", v.Path, "-threads", "1", "-vf", "scale=320:-2", "-frames:v", "1", "-c:v", "mjpeg", "-f", "image2pipe", "-").Output()
			if e != nil || len(img) == 0 {
				c.Status(404)
				return
			}
			cacheMu.Lock()
			e = os.WriteFile(path, img, 0600)
			cacheMu.Unlock()
			if e != nil {
				c.Status(500)
				return
			}
		}
		c.Header("Cache-Control", "private,max-age=3600")
		c.File(path)
		return
	}
	if kind == "preview" {
		streamCompatiblePreview(c, v.Path)
		return
	}
	if c.Query("download") == "1" {
		c.FileAttachment(v.Path, v.Name)
		return
	}
	http.ServeFile(c.Writer, c.Request, v.Path)
}

func streamCompatiblePreview(c *gin.Context, path string) {
	select {
	case previews <- struct{}{}:
		defer func() { <-previews }()
	default:
		c.Status(http.StatusServiceUnavailable)
		return
	}
	cmd := exec.CommandContext(c.Request.Context(), "ffmpeg",
		"-nostdin", "-loglevel", "error", "-threads", "2", "-protocol_whitelist", "file,pipe", "-i", path,
		"-map", "0:V:0", "-map", "0:a:0?", "-filter_threads", "1",
		"-vf", "scale=w='min(1280,iw)':h='min(720,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-c:v", "libx264", "-threads", "2", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:gte(t,n_forced*2)", "-c:a", "aac", "-ac", "2", "-b:a", "96k",
		"-movflags", "+empty_moov+frag_keyframe+default_base_moof", "-f", "mp4", "pipe:1")
	output, err := cmd.StdoutPipe()
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	if err = cmd.Start(); err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer cmd.Wait()

	stream := bufio.NewReader(output)
	if _, err = stream.Peek(1); err != nil {
		c.Status(http.StatusUnprocessableEntity)
		return
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Accept-Ranges", "none")
	c.Header("X-Accel-Buffering", "no")
	if _, err = io.Copy(c.Writer, stream); err != nil {
		_ = cmd.Process.Kill()
	}
}
