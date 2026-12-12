// Command devvault runs the DevVault web server and its maintenance commands.
//
//	devvault                   start the HTTP server (same as "devvault serve")
//	devvault migrate up|down|status
//	devvault create-admin -username admin -email admin@example.com
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/config"
	"github.com/nexusknox/devvault/internal/database"
	"github.com/nexusknox/devvault/internal/handlers"
	"github.com/nexusknox/devvault/internal/jobs"
	"github.com/nexusknox/devvault/internal/logging"
	"github.com/nexusknox/devvault/internal/mail"
	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/storage"
	"github.com/nexusknox/devvault/migrations"
	"github.com/nexusknox/devvault/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if err := config.LoadDotEnv(".env"); err != nil && !errors.Is(err, config.ErrNoEnvFile) {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := logging.New(os.Stdout, cfg.App.LogLevel, cfg.App.IsProduction())
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}

	db, err := database.Open(ctx, database.Options{
		DSN:          cfg.DB.DSN(),
		MaxOpenConns: cfg.DB.MaxOpenConns,
		MaxIdleConns: cfg.DB.MaxIdleConns,
	})
	if err != nil {
		return err
	}
	defer db.Close()

	switch cmd {
	case "serve":
		return serve(ctx, cfg, db, logger)
	case "migrate":
		return migrate(ctx, db, args)
	case "create-admin":
		return createAdmin(ctx, cfg, db, logger, args)
	default:
		return fmt.Errorf("unknown command %q (want serve, migrate or create-admin)", cmd)
	}
}

func newAuthService(cfg *config.Config, db *sql.DB, hasher *auth.PasswordHasher, logger *slog.Logger) *service.AuthService {
	return service.NewAuthService(
		repository.NewUserRepository(db),
		repository.NewSessionRepository(db),
		hasher, cfg.Session.Duration, logger,
	)
}

func serve(ctx context.Context, cfg *config.Config, db *sql.DB, logger *slog.Logger) error {
	if err := checkSchema(ctx, db); err != nil {
		return err
	}

	hasher, err := auth.NewPasswordHasher(auth.DefaultBcryptCost)
	if err != nil {
		return err
	}
	authSvc := newAuthService(cfg, db, hasher, logger)
	renderer, err := render.New(web.Templates(), logger)
	if err != nil {
		return err
	}
	users := repository.NewUserRepository(db)
	sessions := repository.NewSessionRepository(db)

	files, err := storage.OpenLocal(cfg.Storage.Root)
	if err != nil {
		return err
	}
	defer files.Close()
	orgSvc := service.NewOrgService(
		repository.NewOrganizationRepository(db),
		func(ctx context.Context, fn func(service.OrgStore) error) error {
			return repository.WithTx(ctx, db, func(tx *sql.Tx) error {
				return fn(repository.NewOrganizationRepository(tx))
			})
		},
		users, files, newMailer(cfg, logger),
		service.OrgConfig{BaseURL: cfg.App.BaseURL, InvitationTTL: cfg.Org.InvitationTTL},
		logger,
	)

	projects := repository.NewProjectRepository(db)
	projectSvc := service.NewProjectService(
		projects,
		func(ctx context.Context, fn func(service.ProjectStore) error) error {
			return repository.WithTx(ctx, db, func(tx *sql.Tx) error {
				return fn(repository.NewProjectRepository(tx))
			})
		},
		users, files,
		service.ProjectConfig{MaxFileSize: cfg.Repo.MaxFileSize, MaxFilesPerUpload: cfg.Repo.MaxFilesPerUpload},
		logger,
	)

	h := handlers.New(handlers.Deps{
		Auth:           authSvc,
		Account:        service.NewAccountService(users, sessions, hasher, logger),
		Admin:          service.NewAdminService(users),
		Orgs:           orgSvc,
		Projects:       projectSvc,
		Renderer:       renderer,
		Cookie:         middleware.SessionCookie{Name: cfg.Session.CookieName, Secure: cfg.App.IsProduction()},
		Logger:         logger,
		DB:             db,
		Production:     cfg.App.IsProduction(),
		SecretKey:      cfg.App.SecretKey,
		MaxUploadBytes: cfg.Storage.MaxUploadSize,
	})

	scheduler := jobs.NewScheduler(logger)
	scheduler.Add(jobs.SessionCleanupTask(authSvc, cfg.Session.CleanupInterval, logger))
	scheduler.Add(jobs.InvitationExpiryTask(orgSvc, cfg.Session.CleanupInterval, logger))
	// Stored files are only considered orphaned after an hour, so uploads
	// that are still being committed are never removed.
	scheduler.Add(jobs.StorageCleanupTask(service.NewStorageCleaner(files, projects, time.Hour, logger),
		cfg.Session.CleanupInterval, logger))
	scheduler.Start(ctx)

	srv := &http.Server{
		Addr:              cfg.App.Addr(),
		Handler:           h.Routes(web.Static()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("server starting", "addr", srv.Addr, "env", cfg.App.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	scheduler.Wait()
	logger.Info("server stopped")
	return nil
}

// newMailer returns an SMTP sender when SMTP is configured, otherwise a
// sender that logs messages. Message bodies (which contain invitation
// links) are only logged in development.
func newMailer(cfg *config.Config, logger *slog.Logger) mail.Sender {
	if cfg.SMTP.Enabled() {
		return &mail.SMTPSender{
			Host: cfg.SMTP.Host, Port: cfg.SMTP.Port,
			Username: cfg.SMTP.Username, Password: cfg.SMTP.Password,
			From: cfg.SMTP.From,
		}
	}
	if cfg.App.IsProduction() {
		logger.Warn("SMTP is not configured; invitation emails will not be sent")
	}
	return &mail.LogSender{Logger: logger, IncludeBody: !cfg.App.IsProduction()}
}

// checkSchema refuses to start the server when migrations are pending, so a
// deployment never runs new code against an old schema.
func checkSchema(ctx context.Context, db *sql.DB) error {
	m, err := database.NewMigrator(db, migrations.FS)
	if err != nil {
		return err
	}
	status, err := m.Status(ctx)
	if err != nil {
		return err
	}
	var pending []string
	for _, s := range status {
		if s.AppliedAt == nil {
			pending = append(pending, fmt.Sprintf("%04d_%s", s.Version, s.Name))
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("database has pending migrations (%s); run `devvault migrate up` first", strings.Join(pending, ", "))
	}
	return nil
}

func migrate(ctx context.Context, db *sql.DB, args []string) error {
	m, err := database.NewMigrator(db, migrations.FS)
	if err != nil {
		return err
	}
	action := "up"
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "up":
		applied, err := m.Up(ctx)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			fmt.Println("database is up to date")
		}
		for _, mig := range applied {
			fmt.Printf("applied %04d_%s\n", mig.Version, mig.Name)
		}
	case "down":
		mig, err := m.Down(ctx)
		if err != nil {
			return err
		}
		if mig == nil {
			fmt.Println("nothing to roll back")
		} else {
			fmt.Printf("rolled back %04d_%s\n", mig.Version, mig.Name)
		}
	case "status":
		status, err := m.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range status {
			state := "pending"
			if s.AppliedAt != nil {
				state = "applied " + s.AppliedAt.Format(time.RFC3339)
			}
			fmt.Printf("%04d_%-30s %s\n", s.Version, s.Name, state)
		}
	default:
		return fmt.Errorf("unknown migrate action %q (want up, down or status)", action)
	}
	return nil
}

// createAdmin creates an administrator. The password is read from the
// DEVVAULT_ADMIN_PASSWORD environment variable or the first line of stdin, so
// it never appears in shell history or the process list.
func createAdmin(ctx context.Context, cfg *config.Config, db *sql.DB, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	username := fs.String("username", "", "administrator username (required)")
	email := fs.String("email", "", "administrator email (required)")
	name := fs.String("name", "", "administrator full name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" || *email == "" {
		return errors.New("-username and -email are required")
	}

	password := os.Getenv("DEVVAULT_ADMIN_PASSWORD")
	if password == "" {
		fmt.Fprint(os.Stderr, "Admin password: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	}

	hasher, err := auth.NewPasswordHasher(auth.DefaultBcryptCost)
	if err != nil {
		return err
	}
	u, err := newAuthService(cfg, db, hasher, logger).CreateAdmin(ctx, service.RegisterInput{
		Username: *username, Email: *email, FullName: *name, Password: password,
	})
	if err != nil {
		return err
	}
	fmt.Printf("created administrator @%s <%s> (id %d)\n", u.Username, u.Email, u.ID)
	return nil
}
