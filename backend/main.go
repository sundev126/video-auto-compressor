package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed all:public
var web embed.FS

type Config struct {
	Sources                                         []string
	Output                                          string
	Threshold                                       float64 // MB, decimal
	ImageThreshold                                  float64 // MB, decimal
	Recursive, Watch                                bool
	Interval, Stable, Parallel, Threads, BackupDays int
	Preset                                          *Options
}

type App struct {
	sync.Mutex
	db                *sql.DB
	media, out, data  string
	cfg               Config
	videos            map[string]Video
	images            map[string]Video
	jobs              map[string]*Job
	ignored           map[string]bool
	hardware          Hardware
	scanTime          int64
	scanning          bool
	compressionPaused bool
	libraryRevision   string
	libraryHidden     map[string]bool
	issue             string
	wake, scan, watch chan struct{}
	changed           chan struct{}
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func token() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:16]) }
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (a *App) notify() { close(a.changed); a.changed = make(chan struct{}) }
func (a *App) save(k string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = a.db.Exec("INSERT OR REPLACE INTO state(k,v) VALUES(?,?)", k, b)
	if err != nil {
		a.issue = "无法保存状态：" + err.Error()
		log.Print(err)
	}
	return err
}
func openApp(media, out, data string) (*App, error) {
	dirs := []*string{&media, &out, &data}
	for _, p := range dirs {
		abs, e := filepath.Abs(*p)
		if e != nil {
			return nil, e
		}
		if e = os.MkdirAll(abs, 0750); e != nil {
			return nil, e
		}
		if *p, e = filepath.EvalSymlinks(abs); e != nil {
			return nil, e
		}
	}
	for i, p := range dirs {
		info, e := os.Stat(*p)
		if e != nil {
			return nil, e
		}
		for _, q := range dirs[:i] {
			other, e := os.Stat(*q)
			if e != nil {
				return nil, e
			}
			if os.SameFile(info, other) {
				return nil, errors.New("配置、源和输出目录必须分别挂载")
			}
		}
	}
	if inside(out, media) || inside(data, media) || inside(media, data) || inside(data, out) || inside(out, data) {
		return nil, errors.New("配置目录须独立，源目录不能位于输出目录中")
	}
	db, e := sql.Open("sqlite", filepath.Join(data, "vac.db"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if _, e = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS state(k TEXT PRIMARY KEY,v BLOB NOT NULL)"); e != nil {
		return nil, e
	}
	a := &App{db: db, media: media, out: out, data: data, libraryRevision: token(),
		cfg:  Config{Sources: []string{media}, Output: out, Threshold: 1000, Recursive: true, Watch: true, Interval: 10, Stable: 60, Parallel: 1, Threads: 2, BackupDays: 7},
		jobs: map[string]*Job{}, videos: map[string]Video{}, images: map[string]Video{}, ignored: map[string]bool{},
		wake: make(chan struct{}, 1), scan: make(chan struct{}, 1), watch: make(chan struct{}, 1), changed: make(chan struct{})}
	rows, e := db.Query("SELECT k,v FROM state")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var b []byte
		if e = rows.Scan(&k, &b); e != nil {
			return nil, e
		}
		var val any
		switch k {
		case "cfg":
			val = &a.cfg
		case "ignored":
			val = &a.ignored
		case "compressionPaused":
			val = &a.compressionPaused
		default:
			j := new(Job)
			val = j
			a.jobs[k] = j
		}
		if e = json.Unmarshal(b, val); e != nil {
			return nil, e
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if e = a.validate(&a.cfg); e != nil {
		// A previously selected NAS folder may be offline. Keep settings accessible.
		a.issue = e.Error()
	}
	return a, nil
}
func inside(root, p string) bool {
	r, e := filepath.Rel(root, p)
	return e == nil && (r == "." || filepath.IsLocal(r))
}
func safe(root, p string) bool {
	if !inside(root, p) {
		return false
	}
	real, e := filepath.EvalSymlinks(p)
	return e == nil && real == p
}
func (a *App) validate(c *Config) error {
	if len(c.Sources) < 1 || len(c.Sources) > 32 || c.Threshold <= 0 || c.Threshold > 1e9 || c.ImageThreshold < 0 || c.ImageThreshold > 1e9 || c.Interval < 1 || c.Interval > 1440 || c.Stable < 0 || c.Stable > 3600 || c.Parallel < 1 || c.Parallel > 4 || c.Threads < 1 || c.Threads > 64 || c.BackupDays < 1 || c.BackupDays > 365 {
		return errors.New("请检查目录、阈值和数值范围")
	}
	for i, p := range c.Sources {
		p = filepath.Clean(p)
		s, e := os.Stat(p)
		if !safe(a.media, p) || inside(a.out, p) || strings.Contains(p, "/.vac-") || e != nil || !s.IsDir() {
			return fmt.Errorf("监控目录不可用或超出 %s 范围：%s", a.media, p)
		}
		c.Sources[i] = p
	}
	c.Output = filepath.Clean(c.Output)
	if !inside(a.out, c.Output) {
		return fmt.Errorf("输出目录必须位于 %s 下", a.out)
	}
	if inside(a.backupDir(), c.Output) {
		return errors.New("输出目录不能使用原片备份目录")
	}
	// Create one level at a time, rejecting symlinks before descending.
	dir := a.out
	rel, _ := filepath.Rel(dir, c.Output)
	for _, part := range strings.Split(rel, "/") {
		dir = filepath.Join(dir, part)
		if e := os.Mkdir(dir, 0750); e != nil && !os.IsExist(e) {
			return e
		}
		if !safe(a.out, dir) {
			return errors.New("输出路径不允许符号链接")
		}
	}
	s, e := os.Stat(dir)
	if e != nil || !s.IsDir() {
		return errors.New("输出路径不是目录")
	}
	return nil
}
func fail(c *gin.Context, err any) { c.JSON(400, gin.H{"error": fmt.Sprint(err)}) }
func (a *App) state(c *gin.Context) {
	a.Lock()
	hidden := a.updateLibraryRevision()
	jobs := make([]*Job, 0, len(a.jobs))
	for _, j := range a.jobs {
		view := *j
		view.OriginalPermissions = nil
		view.DeleteFileKey = ""
		view.FinalFileKey = ""
		jobs = append(jobs, &view)
	}
	config := a.cfg
	videos, images, ignored := a.videos, a.images, a.ignored
	state := gin.H{"config": config, "media": a.media, "out": a.out, "hardware": a.hardware,
		"issue": a.issue, "scanning": a.scanning, "scanTime": a.scanTime, "compressionPaused": a.compressionPaused,
		"libraryRevision": a.libraryRevision}
	a.Unlock()

	if c.Query("compact") != "1" {
		visibleVideos, visibleImages := []Video{}, []Video{}
		for id, v := range videos {
			if !hidden[id] {
				visibleVideos = append(visibleVideos, v)
			}
		}
		for id, img := range images {
			if !hidden[id] {
				visibleImages = append(visibleImages, img)
			}
		}
		sortLibrary(visibleVideos, "Size")
		sortLibrary(visibleImages, "Size")
		state["videos"], state["images"], state["ignored"] = visibleVideos, visibleImages, ignored
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].Created == jobs[j].Created {
			return jobs[i].ID < jobs[j].ID
		}
		return jobs[i].Created > jobs[j].Created
	})
	state["jobs"], state["free"], state["readonly"] = jobs, free(config.Output), !writable(a.media)
	c.JSON(200, state)
}
func (a *App) events(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	a.Lock()
	changed := a.changed
	a.Unlock()
	fmt.Fprint(c.Writer, "data: refresh\n\n")
	c.Writer.Flush()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-changed:
			time.Sleep(120 * time.Millisecond)
			a.Lock()
			changed = a.changed
			a.Unlock()
			fmt.Fprint(c.Writer, "data: refresh\n\n")
		case <-heartbeat.C:
			fmt.Fprint(c.Writer, ": heartbeat\n\n")
		}
		c.Writer.Flush()
	}
}
func (a *App) router() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		if c.Request.Method == "POST" {
			if c.GetHeader("X-VAC") != "1" {
				c.AbortWithStatus(403)
				return
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		}
	})
	g := r.Group("/api", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
	})
	g.GET("/state", a.state)
	g.GET("/library/:kind", a.library)
	g.POST("/library/:kind/selection", a.librarySelection)
	g.GET("/events", a.events)
	g.POST("/scan", func(c *gin.Context) { signal(a.scan); c.Status(204) })
	g.POST("/detect", func(c *gin.Context) { go a.detect(); c.Status(204) })
	g.POST("/config", func(c *gin.Context) {
		var cfg Config
		if c.ShouldBindJSON(&cfg) != nil {
			fail(c, "配置无效")
			return
		}
		if e := a.validate(&cfg); e != nil {
			fail(c, e)
			return
		}
		a.Lock()
		defer a.Unlock()
		if e := a.save("cfg", cfg); e != nil {
			fail(c, e)
			return
		}
		a.cfg = cfg
		a.libraryRevision = token()
		signal(a.watch)
		signal(a.scan)
		signal(a.wake)
		a.notify()
		c.Status(204)
	})
	g.POST("/ignore/:id", func(c *gin.Context) {
		a.Lock()
		defer a.Unlock()
		id := c.Param("id")
		if _, ok := a.videos[id]; !ok {
			fail(c, "文件不存在")
			return
		}
		ignored := maps.Clone(a.ignored)
		if ignored[id] {
			delete(ignored, id)
		} else {
			ignored[id] = true
		}
		if e := a.save("ignored", ignored); e != nil {
			fail(c, e)
			return
		}
		a.ignored = ignored
		a.libraryRevision = token()
		a.notify()
		c.Status(204)
	})
	g.POST("/jobs", func(c *gin.Context) { a.enqueue(c, false) })
	g.POST("/images/jobs", func(c *gin.Context) { a.enqueue(c, true) })
	g.POST("/jobs/pause", a.pauseCompression)
	g.POST("/jobs/review", a.reviewBatch)
	g.POST("/jobs/completed", a.completedBatch)
	g.POST("/videos/delete", a.enqueueSourceDelete)
	g.POST("/videos/delete-permanently", a.enqueuePermanentDelete)
	g.POST("/job/:id/:action", a.action)
	g.GET("/media/:id/:kind", a.stream)
	assets, _ := fs.Sub(web, "public")
	files := http.FileServer(http.FS(assets))
	r.NoRoute(func(c *gin.Context) { files.ServeHTTP(c.Writer, c.Request) })
	return r
}
func main() {
	a, e := openApp(env("VAC_MEDIA", "/videos"), env("VAC_OUTPUT", "/output"), env("VAC_DATA", "/config"))
	if e != nil {
		log.Fatal(e)
	}
	a.recoverJobs()
	go a.monitor(context.Background())
	go a.schedule()
	go a.detect()
	go a.cleanup()
	addr := env("VAC_ADDR", ":8080")
	log.Println("VAC", addr)
	srv := http.Server{Addr: addr, Handler: a.router(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
