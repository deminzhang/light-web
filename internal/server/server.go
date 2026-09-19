// Package server 把两份资源(普通 / 隐私)挂成一个 http.Handler:
// 主页、各模块页、阅读页、媒体文件(支持 Range)与内嵌的静态资源。
package server

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/deminzhang/light-web/internal/config"
)

//go:embed templates/*.html static/*
var assets embed.FS

// Server 持有配置、模板、隐私登录会话与转码任务表。
type Server struct {
	cfg      *config.Config
	tpl      *template.Template
	sessions *sessions
	tc       *transcoder
	home     *site
	privacy  *site
}

// New 解析内嵌模板并准备好两个站点。
func New(cfg *config.Config) (*Server, error) {
	tpl, err := template.ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("解析模板失败: %w", err)
	}
	s := &Server{cfg: cfg, tpl: tpl, sessions: newSessions(), tc: newTranscoder(cfg)}
	s.tc.sweep() // 上次留下的半成品不能当成品用
	s.home = newSite(s, cfg.HomeRoots, false)
	s.privacy = newSite(s, cfg.PrivacyRoots, true)
	return s, nil
}

// Close 收掉还在跑的 ffmpeg:退出时不该留下孤儿进程继续吃 CPU。
func (s *Server) Close() {
	s.tc.shutdown()
}

// Handler 组装路由:主站挂在 /,隐私镜像站挂在 /privacy(需密码)。
func (s *Server) Handler() http.Handler {
	root := http.NewServeMux()

	home := http.NewServeMux()
	s.home.routes(home)
	home.Handle("/static/", s.static())
	root.Handle("/", home)

	root.Handle("/privacy", http.RedirectHandler("/privacy/", http.StatusFound))
	root.Handle("/privacy/", s.privacyHandler())
	return root
}

// privacyHandler 在隐私镜像站外面包一层密码校验:未登录时页面请求跳登录页,媒体请求返回 403。
func (s *Server) privacyHandler() http.Handler {
	inner := http.NewServeMux()
	s.privacy.routes(inner)
	inner.Handle("/static/", s.static())
	strip := http.StripPrefix("/privacy", inner)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 登录页本身与它的样式脚本必须放行:静态资源是内嵌的,不含隐私内容,
		// 挡了的话登录页只能是一张没有样式的白页
		if p := r.URL.Path; p == "/privacy/login" || strings.HasPrefix(p, "/privacy/static/") {
			strip.ServeHTTP(w, r)
			return
		}
		if !s.sessions.valid(cookieToken(r)) {
			if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
				http.Redirect(w, r, "/privacy/login?next="+url.QueryEscape(r.URL.Path), http.StatusFound)
				return
			}
			if r.Method != http.MethodGet { // 写操作被挡下来时留个记录:页面上只会看到一行 403
				log.Printf("隐私站未登录,挡下 %s %s,来自 %s", r.Method, r.URL.Path, r.RemoteAddr)
			}
			http.Error(w, "403 需要密码访问", http.StatusForbidden)
			return
		}
		strip.ServeHTTP(w, r)
	})
}

// static 提供内嵌的 style.css / app.js;脚本样式不缓存,便于改完直接刷新。
func (s *Server) static() http.Handler {
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		log.Fatalf("静态资源缺失: %v", err)
	}
	fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
}
