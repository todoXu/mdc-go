package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mdcng-go/internal/server"
	"mdcng-go/internal/tray"
	"mdcng-go/internal/web"
)

// browseAddr 把监听地址换成浏览器能打开的地址：0.0.0.0 和 :: 换成 127.0.0.1。
func browseAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// appDir 返回程序文件所在的目录，data 和 plugins 默认放在这里，从哪个目录启动都一样。
// go run 时程序在临时编译目录里，这时退回当前目录，方便开发。
func appDir() string {
	exe, err := os.Executable()
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		if !strings.Contains(dir, "go-build") {
			return dir
		}
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// fatal 记录错误后退出。错误等级总会被记录，不受日志等级设置影响。
func fatal(message string, args ...any) {
	slog.Error(message, args...)
	os.Exit(1)
}

func main() {
	addr := flag.String("listen", "0.0.0.0:19208", "HTTP listen address")
	base := appDir()
	data := flag.String("data", filepath.Join(base, "data"), "runtime data directory (config, database, logs); created on first start")
	plugins := flag.String("plugins", filepath.Join(base, "plugins"), "data source plugin directory; built-in plugins are written here on first start")
	assets := flag.String("assets", "", "development only: serve frontend files from this directory instead of the embedded copy")
	useTray := flag.Bool("tray", tray.Supported(), "Windows: show a notification-area icon and hide the console window")
	keepConsole := flag.Bool("console", false, "with -tray, keep the console window visible")
	flag.Parse()
	// 日志按 system.log_level 过滤；读取配置之前使用默认等级。
	server.SetupLogging(os.Stderr)
	if *assets != "" {
		if info, err := os.Stat(*assets); err != nil || !info.IsDir() {
			fatal("[main] 前端文件目录不可用", "path", *assets, "error", err)
		}
		slog.Info("[main] 从磁盘读取前端文件", "path", *assets)
	}
	app, err := server.NewWithPlugins(*data, *plugins)
	if err != nil {
		fatal("[main] 启动失败", "error", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", app)
	mux.Handle("/api/", app)
	mux.Handle("/healthz", app)
	webHandler := web.Handler(*assets)
	mux.Handle("/login", webHandler)
	mux.Handle("/", app.ProtectWeb(webHandler))
	// 不设置整体读写超时：MCP 工具调用可能执行较长时间，插件包上传也不限制大小。
	httpServer := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app.StartWatcher(ctx)
	app.StartNewActorWatcher(ctx)
	// 每次启动时检查自定义演员映射表是否有更新；在后台进行，不阻塞启动。
	go app.RefreshActorMapping(ctx)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdown); err != nil {
			slog.Error("[main] 关闭 HTTP 服务失败", "error", err)
		}
	}()
	// 访问地址直接打印到控制台，不受日志等级影响，方便确认程序已启动。
	fmt.Fprintf(os.Stderr, "mdc-go %s listening on http://%s (data: %s)\n", server.Version, *addr, *data)
	slog.Info("[main] 服务已启动", "listen", *addr)

	// Windows 下默认显示托盘图标，把控制台窗口隐藏到后台；HTTP 服务在单独 goroutine 里跑，
	// 主 goroutine 走窗口消息循环（Windows 要求消息循环固定在主线程）。
	if *useTray && tray.Supported() {
		serve := make(chan error, 1)
		go func() { serve <- httpServer.ListenAndServe() }()
		runErr := tray.Run(tray.Options{
			Tooltip:     fmt.Sprintf("mdc-go %s · %s", server.Version, browseAddr(*addr)),
			OpenURL:     "http://" + browseAddr(*addr),
			KeepConsole: *keepConsole,
			OnQuit:      stop,
		})
		if runErr != nil {
			// 托盘不可用时退回后台运行，不影响服务本身。
			slog.Error("[main] 托盘图标不可用，改为后台运行", "error", runErr)
		}
		if err := <-serve; err != nil && err != http.ErrServerClosed {
			fatal("[main] HTTP 服务异常退出", "error", err)
		}
		return
	}
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fatal("[main] HTTP 服务异常退出", "error", err)
	}
}
