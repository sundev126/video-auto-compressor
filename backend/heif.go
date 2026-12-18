package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// libvips treats brackets in a filename as loader options. Pass an open file
// descriptor so paths in the media library are handled literally.
const vipsInput = "/proc/self/fd/3"

func probeHEIF(f *os.File) (image.Config, error) {
	var header [8]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return image.Config{}, err
	}
	if string(header[4:]) != "ftyp" {
		return image.Config{}, errors.New("HEIF 文件头无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "vipsheader", "-a", vipsInput)
	cmd.ExtraFiles = []*os.File{f}
	raw, err := cmd.Output()
	if err != nil {
		return image.Config{}, err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if ok {
			fields[key] = value
		}
	}
	if fields["vips-loader"] != "heifload" || fields["heif-compression"] != "hevc" {
		return image.Config{}, errors.New("无法识别 HEIC/HEIF 主照片")
	}
	width, _ := strconv.Atoi(fields["width"])
	height, _ := strconv.Atoi(fields["height"])
	return image.Config{Width: width, Height: height}, nil
}

func encodeWithVips(ctx context.Context, source Video, output string, maxEdge, threads int) error {
	f, err := os.Open(source.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || identity(source.Path, info) != source.ID {
		return errors.New("原图已变化，请刷新后重试")
	}
	args := []string{"--vips-concurrency=" + strconv.Itoa(threads)}
	if maxEdge > 0 {
		edge := strconv.Itoa(maxEdge)
		args = append(args, "thumbnail", vipsInput, output, edge, "--height", edge, "--size", "down")
	} else {
		args = append(args, "autorot", vipsInput, output)
	}
	cmd := exec.CommandContext(ctx, "vips", args...)
	cmd.ExtraFiles = []*os.File{f}
	if log, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("图片转换失败：%w %s", err, log)
	}
	return nil
}
