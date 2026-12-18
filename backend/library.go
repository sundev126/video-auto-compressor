package main

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const libraryPageSize = 24

// The caller holds a.Lock. Changes in encoder progress do not change the library.
func (a *App) updateLibraryRevision() map[string]bool {
	hidden := map[string]bool{}
	for _, j := range a.jobs {
		if j.Status == "replaced" {
			hidden[j.Source.ID], hidden[j.FinalID] = true, true
		}
		if j.Status == "source-deleted" {
			if v, present := a.videos[j.Source.ID]; present && !exists(v.Path) {
				hidden[v.ID] = true
			}
		}
		if j.active() || j.Status == "ready" {
			hidden[j.Source.ID] = true
		}
	}
	if !maps.Equal(a.libraryHidden, hidden) {
		a.libraryHidden = hidden
		a.libraryRevision = token()
	}
	return hidden
}

func sameLibraryFiles(previous, current map[string]Video) bool {
	if len(previous) != len(current) {
		return false
	}
	for id := range previous {
		if _, present := current[id]; !present {
			return false
		}
	}
	return true
}

type librarySummary struct {
	Count    int      `json:"count"`
	Bytes    int64    `json:"bytes"`
	Estimate *int64   `json:"estimate"`
	Codecs   []string `json:"codecs"`
}

func sortLibrary(files []Video, field string) {
	slices.SortFunc(files, func(a, b Video) int {
		var order int
		switch field {
		case "Duration":
			order = cmp.Compare(b.Duration, a.Duration)
		case "Bitrate":
			order = cmp.Compare(b.Bitrate, a.Bitrate)
		case "Height":
			order = cmp.Compare(b.Height, a.Height)
		case "Modified":
			order = cmp.Compare(b.Modified, a.Modified)
		default:
			order = cmp.Compare(b.Size, a.Size)
		}
		if order == 0 {
			return strings.Compare(a.Path, b.Path)
		}
		return order
	})
}

func (a *App) library(c *gin.Context) {
	kind := c.Param("kind")
	if kind != "videos" && kind != "images" {
		c.Status(http.StatusNotFound)
		return
	}
	a.Lock()
	hidden := a.updateLibraryRevision()
	revision, preset := a.libraryRevision, a.cfg.Preset
	library := a.videos
	if kind == "images" {
		library = a.images
	}
	// The scanner and ignore handler publish new maps without changing older snapshots.
	ignored := a.ignored
	a.Unlock()

	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	codec, folder := c.Query("codec"), c.Query("folder")
	if folder != "" {
		folder = strings.TrimRight(folder, "/") + "/"
	}
	showIgnored := c.Query("ignored") == "1"
	all := c.Query("all") == "1"
	items := make([]Video, 0, min(libraryPageSize, len(library)))
	options := Options{Codec: "h264", Format: "mp4", Mode: "rate", Speed: "medium", Device: "auto", Height: 1080, Rate: 4000, Audio: 128}
	if preset != nil {
		options = *preset
	}
	summary := librarySummary{Codecs: []string{}}
	var estimatedBytes int64
	validEstimate := true
	codecs := map[string]bool{}
	for id, v := range library {
		if hidden[id] {
			continue
		}
		isIgnored := ignored[id]
		if kind == "videos" && !all {
			codecs[v.Codec] = true
			if !isIgnored {
				summary.Count++
				summary.Bytes += v.Size
				_, estimate, err := options.calculate(v)
				estimatedBytes += estimate
				validEstimate = validEstimate && err == nil
			}
		}
		if isIgnored == showIgnored && (codec == "" || v.Codec == codec) &&
			(folder == "" || strings.HasPrefix(v.Path, folder)) &&
			(query == "" || strings.Contains(strings.ToLower(v.Path), query)) {
			items = append(items, v)
		}
	}
	sortLibrary(items, c.Query("sort"))
	if all {
		c.JSON(http.StatusOK, gin.H{"items": items, "revision": revision})
		return
	}
	if validEstimate {
		summary.Estimate = &estimatedBytes
	}
	for codec := range codecs {
		summary.Codecs = append(summary.Codecs, codec)
	}
	slices.Sort(summary.Codecs)
	page, _ := strconv.Atoi(c.Query("page"))
	pages := max(1, (len(items)+libraryPageSize-1)/libraryPageSize)
	page = min(max(page, 1), pages)
	start := (page - 1) * libraryPageSize
	c.JSON(http.StatusOK, gin.H{"items": items[start:min(start+libraryPageSize, len(items))],
		"total": len(items), "page": page, "pages": pages, "summary": summary, "revision": revision})
}

func (a *App) librarySelection(c *gin.Context) {
	var req struct{ IDs []string }
	if c.ShouldBindJSON(&req) != nil {
		fail(c, "文件选择无效")
		return
	}
	a.Lock()
	hidden := a.updateLibraryRevision()
	library := a.videos
	switch c.Param("kind") {
	case "images":
		library = a.images
	case "videos":
	default:
		a.Unlock()
		c.Status(http.StatusNotFound)
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if _, present := library[id]; present && !hidden[id] && !a.ignored[id] {
			ids = append(ids, id)
		}
	}
	a.Unlock()
	c.JSON(http.StatusOK, gin.H{"ids": ids})
}
