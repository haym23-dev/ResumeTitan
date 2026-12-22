package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"resumetitan/internal/auth"
	"resumetitan/internal/config"
	"resumetitan/internal/db"
	"resumetitan/internal/httpx"
	"resumetitan/internal/mail"
	"resumetitan/web"
	"syscall"
	"time"
)

func main() {
	// Listen for SIGINT (CTRL+C) and SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, stop); err != nil {
		slog.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, stop func()) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config error: %v", err)
	}

	database, err := db.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			slog.Error("closing database", "err", err)
		}
	}()

	if err := database.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}

	// Snapshot the database once at startup. A failure is logged but never
	// blocks serving; snapshots are pulled off the machine separately (E14).
	if snapshot, err := database.Backup(ctx, cfg.BackupDir, cfg.BackupKeep); err != nil {
		slog.Error("database backup failed", "err", err)
	} else {
		slog.Info("database backup written", "path", snapshot)
	}

	mux := http.NewServeMux()

	// Static frontend is served at /; the JSON API lives under /api/ in its own
	// mux so the session middleware only runs for API requests.
	static, err := httpx.NewStaticHandler(web.Files)
	if err != nil {
		return fmt.Errorf("static assets: %w", err)
	}
	mux.Handle("/", static)

	renderer, err := mail.NewRenderer(cfg.AppBaseURL)
	if err != nil {
		return fmt.Errorf("mail templates: %w", err)
	}
	mailer := mail.New(mail.Config{
		Host:    cfg.SMTPHost,
		Port:    cfg.SMTPPort,
		User:    cfg.SMTPUser,
		Pass:    cfg.SMTPPass,
		From:    cfg.MailFrom,
		DevMode: cfg.DevMode,
	})

	authSvc := auth.NewService(database, cfg.SessionTTL, mailer, renderer)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/health", httpx.HealthHandler(database))
	api.HandleFunc("GET /api/ping", httpx.HandlePing)
	api.HandleFunc("POST /api/auth/signup", authSvc.SignupHandler())
	api.HandleFunc("POST /api/auth/login", authSvc.LoginHandler())
	api.HandleFunc("POST /api/auth/logout", authSvc.LogoutHandler())
	api.HandleFunc("POST /api/auth/reset/request", authSvc.ResetRequestHandler())
	api.HandleFunc("POST /api/auth/reset/confirm", authSvc.ResetConfirmHandler())
	api.HandleFunc("POST /api/auth/verify", authSvc.VerifyEmailHandler())
	api.Handle("GET /api/auth/me", authSvc.RequireUser(authSvc.MeHandler()))
	api.Handle("DELETE /api/auth/me", authSvc.RequireUser(authSvc.DeleteAccountHandler()))
	api.Handle("POST /api/auth/password", authSvc.RequireUser(authSvc.ChangePasswordHandler()))
	api.HandleFunc("/api/", httpx.NotFoundHandler)

	mux.Handle("/api/", authSvc.SessionMiddleware(api))

	// Drop expired sessions at startup and hourly while the process runs.
	authSvc.StartSessionCleanup(ctx)

	// ---Add middleware---
	// Panic shutdown recovery
	middlewareHandler := httpx.RecoveryMiddleware(mux)
	// Body Size (1 << 20 = 1 MB)
	middlewareHandler = httpx.MaxBodySizeMiddleware(1 << 20)(middlewareHandler)
	// Logging
	middlewareHandler = httpx.LoggingMiddleware(middlewareHandler)
	// Request ID
	middlewareHandler = httpx.RequestIdMiddleware(middlewareHandler)
	// Security Headers
	middlewareHandler = httpx.SecurityHeadersMiddleware(middlewareHandler)
	// Cross origin protection
	middlewareHandler = http.NewCrossOriginProtection().Handler(middlewareHandler)

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, cfg.Port),
		Handler:           middlewareHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Start server in background go-routine, not blocking signal listening
	errCh := make(chan error, 1)
	go func() {
		slog.Info("server listening", "addr", srv.Addr)
		err := srv.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		slog.Info("shutting down gracefully")
	case serveErr = <-errCh:
		if serveErr != nil {
			slog.Error("server failed", "err", err)
		}
	}

	// Restore default signal behavior so second CTRL+C forces immediate exit
	stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("forced shutdown due to timeout", "err", err)
		_ = srv.Close()
		return fmt.Errorf("graceful shutdown: %w", serveErr)
	}

	slog.Info("server stopped cleanly")
	return serveErr
}
