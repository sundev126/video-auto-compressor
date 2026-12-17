package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Hardware struct {
	Testing        bool
	Device, Reason string
	H264, HEVC     []string
}

func (h Hardware) choices(codec string) []string {
	if codec == "hevc" {
		return h.HEVC
	}
	return h.H264
}
func cpuEncoder(codec string) string {
	if codec == "hevc" {
		return "libx265"
	}
	return "libx264"
}
func hardwareArgs(device, enc string) ([]string, string) {
	if strings.HasSuffix(enc, "_vaapi") {
		return []string{"-vaapi_device", device}, ",format=nv12,hwupload"
	}
	if strings.HasSuffix(enc, "_qsv") {
		return []string{"-qsv_device", device}, ",format=nv12"
	}
	return nil, ",format=yuv420p"
}
func testEncoder(device, enc string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args, filters := hardwareArgs(device, enc)
	args = append(args, "-v", "error", "-f", "lavfi", "-i", "color=s=320x240:r=24", "-vf", "null"+filters, "-c:v", enc, "-b:v", "500k", "-frames:v", "5", "-f", "null", "-")
	return exec.CommandContext(ctx, "ffmpeg", args...).Run() == nil
}
func (a *App) detect() {
	a.Lock()
	if a.hardware.Testing {
		a.Unlock()
		return
	}
	a.hardware.Testing = true
	a.notify()
	a.Unlock()
	h := Hardware{Reason: "未发现可用的 Intel 渲染设备，使用 CPU"}
	devices, _ := filepath.Glob("/dev/dri/renderD*")
	for _, d := range devices {
		vendor, _ := os.ReadFile(filepath.Join("/sys/class/drm", filepath.Base(d), "device/vendor"))
		if strings.TrimSpace(string(vendor)) != "0x8086" {
			continue
		}
		h.Device = d
		h.Reason = "Intel 试编码失败，请检查设备权限和驱动"
		for _, backend := range []string{"_qsv", "_vaapi"} {
			if testEncoder(d, "h264"+backend) {
				h.H264 = append(h.H264, "h264"+backend)
			}
			if testEncoder(d, "hevc"+backend) {
				h.HEVC = append(h.HEVC, "hevc"+backend)
			}
		}
		if len(h.H264)+len(h.HEVC) > 0 {
			h.Reason = ""
			break
		}
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		h.Reason = "未安装 FFmpeg"
	}
	a.Lock()
	a.hardware = h
	a.notify()
	signal(a.wake)
	a.Unlock()
}

type Options struct {
	Codec, Format, Mode, Speed, Device string
	Height, Rate, Audio, FPS           int
	Target                             float64
	AllAudio, Subtitles, CopyAudio     bool
}

func (o Options) calculate(v Video) (int, int64, error) {
	if (o.Codec != "h264" && o.Codec != "hevc") || (o.Format != "mp4" && o.Format != "mkv") ||
		(o.Speed != "fast" && o.Speed != "medium" && o.Speed != "slow") ||
		(o.Device != "auto" && o.Device != "cpu") || o.Height < 0 || o.Height > 4320 ||
		o.FPS < 0 || o.FPS > 120 || o.Audio < 32 || o.Audio > 512 || v.Duration <= 0 {
		return 0, 0, errors.New("无效的压缩参数")
	}
	tracks := v.Audio
	if !o.AllAudio {
		tracks = min(tracks, 1)
	}
	audio := o.Audio * tracks
	if o.CopyAudio {
		for i, k := range v.AudioRates {
			if i >= tracks {
				break
			}
			if k > 0 {
				audio += k - o.Audio
			}
		}
	}
	var rate float64
	switch o.Mode {
	case "rate":
		rate = float64(o.Rate)
	case "size":
		rate = math.Floor(o.Target*8000/1.01/v.Duration) - float64(audio)
	case "auto":
		if v.Width <= 0 || v.Height <= 0 {
			return 0, 0, errors.New("无法读取视频尺寸，请使用固定码率或目标大小")
		}
		scale := 1.0
		if o.Height > 0 && o.Height < v.Height {
			scale = float64(o.Height) / float64(v.Height)
		}
		// Budget from the output pixel count, using 1080p H.264 at 4000 kbps as the reference.
		rate = 4000 * (float64(v.Width) * float64(v.Height) * scale * scale / (1920 * 1080))
		if o.Codec == "hevc" {
			rate *= 0.75
		}
		rate = min(max(math.Round(rate), 100), 200000)
	default:
		return 0, 0, errors.New("无效的压缩参数")
	}
	if !(rate >= 100 && rate <= 200000) {
		return 0, 0, fmt.Errorf("%s 的视频码率须在 100 至 200000 kbps 之间，请调整码率或目标大小", v.Name)
	}
	est := int64((rate + float64(audio)) * 125 * v.Duration * 1.01)
	return int(rate), est, nil
}
func argsFor(j Job, enc, device string, threads int) []string {
	o := j.Options
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats", "-progress", "pipe:1", "-y"}
	hw, fmtFilter := hardwareArgs(device, enc)
	args = append(args, hw...)
	args = append(args, "-protocol_whitelist", "file,pipe", "-i", j.Source.Path, "-map", "0:V:0")
	if o.AllAudio {
		args = append(args, "-map", "0:a?")
	} else {
		args = append(args, "-map", "0:a:0?")
	}
	if o.Subtitles && j.Source.Subs > 0 {
		sub := "copy"
		if o.Format == "mp4" {
			sub = "mov_text"
		}
		args = append(args, "-map", "0:s?", "-c:s", sub)
	}
	scale := "scale=trunc(iw/2)*2:trunc(ih/2)*2"
	if o.Height > 0 {
		scale = fmt.Sprintf("scale=-2:trunc(min(ih\\,%d)/2)*2", o.Height)
	}
	args = append(args, "-vf", scale+fmtFilter, "-c:v", enc, "-b:v", fmt.Sprintf("%dk", j.Rate))
	if strings.HasPrefix(enc, "lib") {
		args = append(args, "-preset", o.Speed, "-threads", strconv.Itoa(threads))
		if enc == "libx265" {
			args = append(args, "-x265-params", fmt.Sprintf("pools=%d:log-level=error", threads))
		}
	} else if strings.HasSuffix(enc, "qsv") {
		args = append(args, "-preset", o.Speed)
	}
	if o.FPS > 0 {
		args = append(args, "-r", strconv.Itoa(o.FPS))
	}
	if o.Format == "mp4" {
		args = append(args, "-movflags", "+faststart")
		if o.Codec == "hevc" {
			args = append(args, "-tag:v", "hvc1")
		}
	}
	if o.CopyAudio {
		return append(args, "-c:a", "copy", j.Temp)
	}
	return append(args, "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", o.Audio), j.Temp)
}
func (a *App) encode(ctx context.Context, j Job, enc, device string, threads int) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", argsFor(j, enc, device, threads)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	sc := bufio.NewScanner(stdout)
	var speed, secs float64
	var size int64
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "speed":
			speed, _ = strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(v, "x")), 64)
		case "out_time_us", "out_time_ms":
			us, _ := strconv.ParseFloat(v, 64)
			secs = us / 1e6
		case "total_size":
			size, _ = strconv.ParseInt(v, 10, 64)
		case "progress":
			a.Lock()
			p := a.jobs[j.ID]
			p.Speed = speed
			p.Bytes = size
			p.Percent = math.Max(0, math.Min(99.9, secs/j.Source.Duration*100))
			if speed > 0 {
				p.ETA = int(math.Max(0, j.Source.Duration-secs) / speed)
			}
			a.notify()
			a.Unlock()
		}
	}
	if e = cmd.Wait(); e != nil {
		msg := stderr.String()
		if len(msg) > 3000 {
			msg = msg[len(msg)-3000:]
		}
		return fmt.Errorf("%s %w %s", enc, e, msg)
	}
	return sc.Err()
}
func canFallback(err error) bool {
	s := strings.ToLower(err.Error())
	for _, text := range []string{"no space left", "read-only", "invalid data found", "error opening input", "subtitle", "disk quota", "permission denied opening output", "error opening output", "input/output error"} {
		if strings.Contains(s, text) {
			return false
		}
	}
	return strings.Contains(s, "qsv") || strings.Contains(s, "vaapi") || strings.Contains(s, "hardware") || strings.Contains(s, "device")
}
