package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
)

func copyImageMetadata(ctx context.Context, source, destination string) error {
	// The encoder applies orientation to the pixels. Copy capture metadata
	// without carrying over the source orientation, dimensions or previews.
	args := []string{
		"-overwrite_original", "-EXIF:All=", "-XMP:All=", "-IPTC:All=",
		"-tagsFromFile", source, "-all:all", "--ICC_Profile", "--Orientation",
		"--ExifImageWidth", "--ExifImageHeight", "--ImageWidth", "--ImageHeight",
		"--ThumbnailImage", "--PreviewImage", "--JpgFromRaw",
		"-EXIF:Make<Make", "-EXIF:Model<Model", "-EXIF:LensMake<LensMake", "-EXIF:LensModel<LensModel",
		"-IFD0:Orientation#=1", destination,
	}
	if log, err := exec.CommandContext(ctx, "exiftool", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("无法保留图片元数据，请检查 ExifTool：%w %s", err, log)
	}

	fields := []string{"Make", "Model", "LensMake", "LensModel", "DateTimeOriginal", "GPSLatitude", "GPSLongitude", "GPSAltitude"}
	args = []string{"-j", "-n"}
	for _, field := range fields {
		args = append(args, "-"+field)
	}
	data, err := exec.CommandContext(ctx, "exiftool", append(args, source, destination)...).Output()
	if err != nil {
		return fmt.Errorf("无法核对图片元数据：%w", err)
	}
	var metadata []map[string]any
	if err := json.Unmarshal(data, &metadata); err != nil || len(metadata) != 2 {
		return errors.New("无法读取图片元数据校验结果")
	}
	for _, field := range fields {
		before := metadata[0][field]
		if before == nil || before == "" {
			continue
		}
		after := metadata[1][field]
		if number, ok := before.(float64); ok {
			if copied, ok := after.(float64); ok && math.Abs(number-copied) <= 1e-7 {
				continue
			}
		}
		if fmt.Sprint(before) != fmt.Sprint(after) {
			return fmt.Errorf("输出未能保留拍摄元数据 %s", field)
		}
	}
	return nil
}
