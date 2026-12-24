package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"pushrss/internal/api"
	"pushrss/internal/config"
	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
	"pushrss/internal/scheduler"
	"pushrss/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cmd := "serve"
	subArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		subArgs = args[1:]
	}

	switch cmd {
	case "serve":
		if len(subArgs) > 0 {
			return fmt.Errorf("未知参数：%s", strings.Join(subArgs, " "))
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		return runServe(ctx, cfg, nil)
	case "migrate":
		if len(subArgs) > 0 {
			return fmt.Errorf("用法：pushrss migrate")
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		return runMigrate(ctx, cfg, stdout)
	case "backup":
		if len(subArgs) != 1 || strings.TrimSpace(subArgs[0]) == "" {
			return errors.New("用法：pushrss backup <目标文件路径>")
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		return runBackup(ctx, cfg, subArgs[0], stdout)
	default:
		return fmt.Errorf("未知子命令：%s（支持 serve、migrate、backup）", cmd)
	}
}

func runMigrate(ctx context.Context, cfg config.Config, stdout io.Writer) error {
	database, err := db.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer database.Close()

	if err := database.Migrate(ctx); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "数据库迁移完成")
	return nil
}

func runBackup(ctx context.Context, cfg config.Config, destPath string, stdout io.Writer) error {
	if err := db.BackupFile(ctx, cfg.DatabasePath, destPath); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "数据库一致性备份已生成：%s\n", destPath)
	return nil
}

// Runtime holds an assembled PushRSS HTTP handler and background lifecycle.
type Runtime struct {
	Handler     http.Handler
	DB          *db.DB
	Queue       *db.Queue
	Scheduler   *scheduler.Scheduler
	assetCloser io.Closer
}

// Close gracefully stops the scheduler and closes the static asset root and SQLite database.
func (r *Runtime) Close() error {
	if r == nil {
		return nil
	}
	if r.Scheduler != nil {
		r.Scheduler.Close()
	}
	var closeErr error
	if r.assetCloser != nil {
		closeErr = errors.Join(closeErr, r.assetCloser.Close())
	}
	if r.DB != nil {
		closeErr = errors.Join(closeErr, r.DB.Close())
	}
	return closeErr
}

// RuntimeOptions allows injecting test doubles (e.g. HTTP client or notifiers)
// while keeping production defaults intact.
type RuntimeOptions struct {
	HTTPClient *http.Client
	Notifiers  map[string]notifier.Notifier
}

func buildRuntime(ctx context.Context, cfg config.Config, opts *RuntimeOptions) (*Runtime, error) {
	rt := &Runtime{}

	var apiHandler http.Handler
	if cfg.IsConfigured() {
		secrets, err := core.NewSecretStore(cfg.MasterKey)
		if err != nil {
			return nil, err
		}
		database, err := db.Open(cfg.DatabasePath)
		if err != nil {
			return nil, err
		}
		if err := database.Migrate(ctx); err != nil {
			_ = database.Close()
			return nil, err
		}

		repos := db.NewRepositories(database)
		queue := db.NewQueue(database, nil)

		var httpClient *http.Client
		var notifiersMap map[string]notifier.Notifier
		if opts != nil {
			httpClient = opts.HTTPClient
			notifiersMap = opts.Notifiers
		}
		if notifiersMap == nil {
			reg, err := notifier.NewRegistry(notifier.Options{Client: httpClient})
			if err != nil {
				_ = database.Close()
				return nil, err
			}
			notifiersMap = reg.Map()
		}

		sched := scheduler.New(scheduler.Options{
			Queue: queue,
			Services: core.NotificationServices{
				Secrets:   secrets,
				Notifiers: notifiersMap,
			},
			FetchOptions: core.FetchOptions{
				Client: httpClient,
			},
			Workers:              cfg.Workers,
			CheckInterval:        cfg.CheckInterval,
			FetchIntervalSeconds: cfg.FetchIntervalSeconds,
		})
		sched.Start(ctx)

		apiHandler = api.NewHandler(&api.Services{
			Repos:                repos,
			Secrets:              secrets,
			Queue:                queue,
			Notifiers:            notifiersMap,
			HTTPClient:           httpClient,
			FetchIntervalSeconds: cfg.FetchIntervalSeconds,
			AdminPassword:        cfg.AdminPassword,
			SessionSecret:        api.SessionSigningSecret(cfg.MasterKey, cfg.AdminPassword),
			Notify:               sched.Notify,
		})

		rt.DB = database
		rt.Queue = queue
		rt.Scheduler = sched
	} else {
		slog.Warn("管理密码或主密钥未配置，/api/* 将返回 503，仅提供 /health 与静态界面")
		apiHandler = api.NewHandler(nil)
	}

	var assetHandler http.Handler
	if cfg.WebDir != "" {
		h, err := web.NewDirHandler(cfg.WebDir)
		if err != nil {
			_ = rt.Close()
			return nil, err
		}
		assetHandler = h
		if c, ok := h.(io.Closer); ok {
			rt.assetCloser = c
		}
	} else {
		h, err := web.NewEmbeddedHandler()
		if err != nil {
			if !errors.Is(err, web.ErrIndexMissing) {
				_ = rt.Close()
				return nil, err
			}
			slog.Warn("内嵌前端资源未构建，仅提供 API 服务")
		} else {
			assetHandler = h
		}
	}

	rt.Handler = web.Combine(apiHandler, assetHandler)
	return rt, nil
}

func runServe(ctx context.Context, cfg config.Config, opts *RuntimeOptions) error {
	rt, err := buildRuntime(ctx, cfg, opts)
	if err != nil {
		return err
	}
	defer func() { _ = rt.Close() }()

	ln, err := net.Listen("tcp", cfg.ListenAddr())
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", cfg.ListenAddr(), err)
	}

	srv := &http.Server{
		Handler:           rt.Handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("PushRSS 服务已启动", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("收到退出信号，正在优雅关闭服务")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return <-errCh
	}
}
