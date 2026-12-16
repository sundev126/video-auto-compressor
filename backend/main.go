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
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

//go:embed all:public
var web embed.FS

type Config struct {
	Sources                                         []string
	Output                                          string
	Threshold                                       float64 // MB, decimal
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
	jobs              map[string]*Job
	ignored           map[string]bool
	hardware          Hardware
	scanTime          int64
	scanning          bool
	issue             string
	wake, scan, watch chan struct{}
	changed           chan struct{}
	password          []byte
	sessions          map[string]time.Time
	failures          int
	blocked           time.Time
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
	a := &App{db: db, media: media, out: out, data: data,
		cfg:  Config{Sources: []string{media}, Output: out, Threshold: 1000, Recursive: true, Watch: true, Interval: 10, Stable: 60, Parallel: 1, Threads: 2, BackupDays: 7},
		jobs: map[string]*Job{}, videos: map[string]Video{}, ignored: map[string]bool{}, sessions: map[string]time.Time{},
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
		case "password":
			val = &a.password
		case "ignored":
			val = &a.ignored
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
	if len(c.Sources) < 1 || len(c.Sources) > 32 || c.Threshold <= 0 || c.Threshold > 1e9 || c.Interval < 1 || c.Interval > 1440 || c.Stable < 0 || c.Stable > 3600 || c.Parallel < 1 || c.Parallel > 4 || c.Threads < 1 || c.Threads > 64 || c.BackupDays < 1 || c.BackupDays > 365 {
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
func (a *App) authorized(c *gin.Context) bool {
	key, _ := c.Cookie("vac")
	return a.sessions[key].After(time.Now())
}
func (a *App) auth(c *gin.Context) {
	a.Lock()
	defer a.Unlock()
	if c.Request.Method == "POST" {
		var input struct {
			Password string
			Setup    bool
		}
		if c.ShouldBindJSON(&input) != nil || len([]rune(input.Password)) < 8 || len(input.Password) > 72 {
			fail(c, "密码至少 8 个字符，最多 72 字节")
			return
		}
		if time.Now().Before(a.blocked) {
			fail(c, "尝试过多，请稍后再试")
			return
		}
		if len(a.password) == 0 && input.Setup {
			hash, e := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
			if e != nil || a.save("password", hash) != nil {
				fail(c, "无法设置密码")
				return
			}
			a.password = hash
		} else if input.Setup || bcrypt.CompareHashAndPassword(a.password, []byte(input.Password)) != nil {
			a.failures++
			if a.failures >= 6 {
				a.blocked = time.Now().Add(time.Minute)
				a.failures = 0
			}
			fail(c, "密码错误或已初始化，请刷新后重试")
			return
		}
		a.failures = 0
		key := token()
		a.sessions[key] = time.Now().Add(7 * 24 * time.Hour)
		c.SetSameSite(http.SameSiteStrictMode)
		c.SetCookie("vac", key, 604800, "/", "", c.Request.TLS != nil, true)
		c.JSON(200, gin.H{"ok": true})
		return
	}
	c.JSON(200, gin.H{"ok": a.authorized(c), "setup": len(a.password) == 0})
}
func (a *App) state(c *gin.Context) {
	a.Lock()
	defer a.Unlock()
	jobs := []*Job{}
	videos := []Video{}
	hidden := map[string]bool{}
	for _, j := range a.jobs {
		jobs = append(jobs, j)
		if j.Status == "replaced" {
			hidden[j.Source.ID] = true
			hidden[j.FinalID] = true
		}
		if j.active() || j.Status == "ready" {
			hidden[j.Source.ID] = true
		}
	}
	for _, v := range a.videos {
		if !hidden[v.ID] {
			videos = append(videos, v)
		}
	}
	sort.Slice(videos, func(i, j int) bool { return videos[i].Size > videos[j].Size })
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Created > jobs[j].Created })
	c.JSON(200, gin.H{"videos": videos, "jobs": jobs, "ignored": a.ignored, "config": a.cfg, "media": a.media, "out": a.out, "hardware": a.hardware, "issue": a.issue, "scanning": a.scanning, "scanTime": a.scanTime, "free": free(a.cfg.Output), "readonly": !writable(a.media)})
}
func (a *App) events(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	for {
		a.Lock()
		ch := a.changed
		ok := a.authorized(c)
		a.Unlock()
		if !ok {
			return
		}
		fmt.Fprint(c.Writer, "data: refresh\n\n")
		c.Writer.Flush()
		select {
		case <-c.Request.Context().Done():
			return
		case <-ch:
			time.Sleep(120 * time.Millisecond)
		case <-time.After(25 * time.Second):
		}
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
	r.GET("/api/auth", a.auth)
	r.POST("/api/auth", a.auth)
	g := r.Group("/api", func(c *gin.Context) {
		a.Lock()
		ok := a.authorized(c)
		a.Unlock()
		if !ok {
			c.AbortWithStatus(401)
			return
		}
		c.Header("Cache-Control", "no-store")
	})
	g.POST("/logout", func(c *gin.Context) {
		a.Lock()
		defer a.Unlock()
		key, _ := c.Cookie("vac")
		delete(a.sessions, key)
		a.notify()
		c.Status(204)
	})
	g.GET("/state", a.state)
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
		if a.ignored[id] {
			delete(a.ignored, id)
		} else {
			a.ignored[id] = true
		}
		if e := a.save("ignored", a.ignored); e != nil {
			fail(c, e)
			return
		}
		a.notify()
		c.Status(204)
	})
	g.POST("/jobs", a.enqueue)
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
