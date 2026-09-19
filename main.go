// light-web:把 Data/home 下的视频、音频、图片、图书、小说、应用列成网页的轻量媒体库,
// 另有一份密码保护的镜像站点(Data/privacy)挂在 /privacy。
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/server"
)

func main() {
	cfgPath := flag.String("config", "config.json", "配置文件路径")
	listenFlag := flag.String("listen", "", "监听地址,覆盖配置里的 host 与 port,例如 0.0.0.0:58080")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("配置: %v", err)
	}
	if cfg.Generated {
		if cfg.TemplatePath != "" {
			log.Printf("已按模板 %s 生成配置 %s,改完重启生效", cfg.TemplatePath, cfg.SourcePath)
		} else {
			log.Printf("已生成默认配置 %s,改完重启生效", cfg.SourcePath)
		}
	}
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("资源目录: %v", err)
	}
	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("初始化: %v", err)
	}

	listen := cfg.Addr()
	if *listenFlag != "" {
		listen = *listenFlag
	}
	httpSrv := &http.Server{
		Addr:              listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		log.Fatalf("监听失败 %s: %v", listen, err)
	}
	log.Printf("普通资源: %s", config.Describe(cfg.HomeRoots))
	log.Printf("隐私资源: %s (访问 /privacy,需密码)", config.Describe(cfg.PrivacyRoots))
	log.Printf("已监听 http://%s", ln.Addr())

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("服务中断: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("退出: %v", err)
	}
	srv.Close() // 收掉还在跑的 ffmpeg 转码进程
}
