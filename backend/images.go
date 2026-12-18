package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/webp"
)

const jpegMaxEdge = 65500

type ImageOptions struct {
	Format           string `json:",omitempty"`
	Quality, MaxEdge int
}

func (o *ImageOptions) validate(v Video) error {
	if o == nil || (o.Format != "" && o.Format != "jpeg" && o.Format != "png") {
		return errors.New("请选择 JPEG 或 PNG 输出")
	}
	if o.MaxEdge < 0 || o.MaxEdge > jpegMaxEdge {
		return errors.New("最长边须在 0 至 65500 像素之间")
	}
	if o.Format != "png" {
		if o.Quality < 1 || o.Quality > 100 {
			return errors.New("JPEG 画质须在 1 至 100 之间")
		}
		if o.MaxEdge == 0 && max(v.Width, v.Height) > jpegMaxEdge {
			return fmt.Errorf("%s 的尺寸超出 JPEG 上限，请设置最长边", v.Name)
		}
	}
	return nil
}

func imageFormat(ext string) string {
	switch ext {
	case ".jpg", ".jpeg":
		return "jpeg"
	case ".png", ".webp":
		return ext[1:]
	case ".heic", ".heif":
		return "heif"
	default:
		return ""
	}
}

var errAnimatedImage = errors.New("不支持动图")

func probeImage(p, format string) (Video, error) {
	f, err := os.Open(p)
	if err != nil {
		return Video{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Video{}, err
	}
	var config image.Config
	switch format {
	case "jpeg":
		config, err = jpeg.DecodeConfig(f)
	case "png":
		if err = checkStaticPNG(f); err == nil {
			config, err = png.DecodeConfig(f)
		}
	case "webp":
		// An animated WebP has an extended header with the animation bit set.
		var header [21]byte
		if _, err = io.ReadFull(f, header[:]); err == nil {
			if string(header[12:16]) == "VP8X" && header[20]&0x02 != 0 {
				return Video{}, errAnimatedImage
			}
			if _, err = f.Seek(0, io.SeekStart); err == nil {
				config, err = webp.DecodeConfig(f)
			}
		}
	case "heif":
		config, err = probeHEIF(f)
	}
	if err != nil {
		return Video{}, err
	}
	if config.Width <= 0 || config.Height <= 0 || info.Size() <= 0 {
		return Video{}, errors.New("无法读取图片尺寸")
	}
	return Video{ID: identity(p, info), Path: p, Name: info.Name(), Codec: strings.ToUpper(format),
		Size: info.Size(), Modified: info.ModTime().Unix(), Width: config.Width, Height: config.Height}, nil
}

func checkStaticPNG(f *os.File) error {
	var header [8]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return err
	}
	if string(header[:]) != "\x89PNG\r\n\x1a\n" {
		return errors.New("PNG 文件头无效")
	}
	// APNG declares animation before the first image-data chunk.
	for {
		if _, err := io.ReadFull(f, header[:]); err != nil {
			return err
		}
		switch string(header[4:]) {
		case "acTL":
			return errAnimatedImage
		case "IDAT", "IEND":
			_, err := f.Seek(0, io.SeekStart)
			return err
		}
		if _, err := f.Seek(int64(binary.BigEndian.Uint32(header[:4]))+4, io.SeekCurrent); err != nil {
			return err
		}
	}
}

func encodeImagePreview(ctx context.Context, source Video, destination string, o ImageOptions, threads int) error {
	if source.Codec == "HEIF" {
		return encodeWithVips(ctx, source, fmt.Sprintf("%s[Q=%d,strip]", destination, o.Quality), o.MaxEdge, threads)
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-xerror", "-y",
		"-threads", strconv.Itoa(threads), "-protocol_whitelist", "file,pipe",
		"-f", strings.ToLower(source.Codec) + "_pipe", "-i", source.Path,
		"-map", "0:v:0", "-frames:v", "1", "-map_metadata", "-1", "-filter_threads", "1"}
	if o.MaxEdge > 0 {
		ratio := fmt.Sprintf("min(1,%d/max(iw,ih))", o.MaxEdge)
		args = append(args, "-vf", "scale='max(1,trunc(iw*"+ratio+"))':'max(1,trunc(ih*"+ratio+"))',setsar=1")
	}
	args = append(args, "-c:v", "libwebp", "-pix_fmt", "yuva420p", "-quality", strconv.Itoa(o.Quality), "-f", "webp", destination)
	if output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("图片编码失败：%w %s", err, output)
	}
	return nil
}

func (a *App) processImage(ctx context.Context, j Job, threads int) (Video, string, error) {
	format := imageFormat("." + j.outputFormat())
	output := fmt.Sprintf("%s[Q=%d,background=255]", j.Temp, j.Image.Quality)
	if format == "png" {
		output = j.Temp + "[compression=9]"
	}
	a.Lock()
	a.jobs[j.ID].Encoder = "libvips/" + format
	a.notify()
	a.Unlock()
	if err := encodeWithVips(ctx, j.Source, output, j.Image.MaxEdge, threads); err != nil {
		return Video{}, "", err
	}
	if err := copyImageMetadata(ctx, j.Source.Path, j.Temp); err != nil {
		return Video{}, "", err
	}
	a.Lock()
	a.jobs[j.ID].Status = "checking"
	a.notify()
	a.Unlock()
	v, err := probeImage(j.Temp, format)
	if err != nil {
		return Video{}, "", err
	}
	if j.Image.MaxEdge > 0 && max(v.Width, v.Height) > j.Image.MaxEdge {
		return Video{}, "", errors.New("压缩结果超出最长边设置")
	}
	sum, err := checksumContext(ctx, j.Temp)
	if err != nil {
		return Video{}, "", err
	}
	if !j.Source.valid(a.media) {
		return Video{}, "", errors.New("原图已变化，请刷新后重试")
	}
	if err = ctx.Err(); err != nil {
		return Video{}, "", err
	}
	v, err = a.publishOutput(j, v)
	return v, sum, err
}

func (a *App) streamImage(c *gin.Context, v Video, root, kind string) {
	switch kind {
	case "source", "result":
		mimeType := "image/" + strings.ToLower(v.Codec)
		if v.Codec == "HEIF" {
			if c.Query("download") != "1" {
				a.streamImagePreview(c, v, root, v.ID+".preview.webp", ImageOptions{Quality: 82, MaxEdge: 1920})
				return
			}
			if strings.EqualFold(filepath.Ext(v.Name), ".heic") {
				mimeType = "image/heic"
			}
		}
		c.Header("Content-Type", mimeType)
		if c.Query("download") == "1" {
			c.FileAttachment(v.Path, v.Name)
		} else {
			http.ServeFile(c.Writer, c.Request, v.Path)
		}
	case "thumb":
		a.streamImagePreview(c, v, root, v.ID+".webp", ImageOptions{Quality: 70, MaxEdge: 320})
	default:
		c.Status(http.StatusNotFound)
	}
}

func (a *App) streamImagePreview(c *gin.Context, v Video, root, cacheName string, options ImageOptions) {
	path := filepath.Join(a.data, cacheName)
	if _, err := os.Stat(path); err != nil {
		select {
		case thumbs <- struct{}{}:
			defer func() { <-thumbs }()
		case <-c.Request.Context().Done():
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		f, err := os.CreateTemp(a.data, ".vac-preview-*.webp")
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		f.Close()
		defer os.Remove(f.Name())
		if err = encodeImagePreview(ctx, v, f.Name(), options, 1); err != nil || !v.valid(root) {
			c.Status(http.StatusNotFound)
			return
		}
		if err = os.Rename(f.Name(), path); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
	}
	c.Header("Content-Type", "image/webp")
	c.Header("Cache-Control", "private,max-age=3600")
	c.File(path)
}
