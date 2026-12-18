package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/bootstrap"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/config"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/httpapi"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/notifications"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/observability"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/sms"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/storage"
)

// prepareUploadScratchDir makes sure the directory Go writes multipart spill
// files into exists, and clears what a previous crash left behind.
//
// A multipart upload keeps only the first megabyte in memory and spills the
// rest to os.TempDir(). In production that used to be a 64 MB tmpfs, which is
// RAM and holds about six 10 MB photos: beyond that, uploads were rejected
// while the request was still arriving. Pointing TMPDIR at the disk-backed
// uploads volume keeps memory flat and bounds concurrent uploads by disk
// instead. Go does not create the directory, so this does.
func prepareUploadScratchDir() {
	dir := os.TempDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Error("upload_scratch_dir_unavailable", "dir", dir, "error", err)
		os.Exit(1)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn("upload_scratch_dir_unreadable", "dir", dir, "error", err)
		return
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "multipart-") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err == nil {
			removed++
		}
	}
	if removed > 0 {
		slog.Info("upload_scratch_files_cleared", "dir", dir, "count", removed)
	}
}

func Run() {
	observability.Configure(os.Getenv("APP_ENV"))
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		slog.Error("configuration_load_failed", "error", cfgErr)
		os.Exit(1)
	}
	observability.Configure(cfg.Env)
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid_configuration", "error", err)
		os.Exit(1)
	}

	var smsSender httpapi.SMSSender
	if cfg.SMSProvider == config.SMSProviderTwilio {
		sender, err := sms.NewTwilioSender(sms.TwilioConfig{
			AccountSID:          cfg.TwilioAccountSID,
			APIKeySID:           cfg.TwilioAPIKeySID,
			APIKeySecret:        cfg.TwilioAPIKeySecret,
			From:                cfg.TwilioFrom,
			MessagingServiceSID: cfg.TwilioMessagingServiceSID,
		})
		if err != nil {
			slog.Error("sms_provider_initialization_failed", "provider", cfg.SMSProvider, "error", err)
			os.Exit(1)
		}
		smsSender = sender
	} else if cfg.SMSProvider == config.SMSProviderNikita {
		sender, err := sms.NewNikitaSender(sms.NikitaConfig{
			APIURL:   cfg.NikitaAPIURL,
			Login:    cfg.NikitaLogin,
			Password: cfg.NikitaPassword,
			Sender:   cfg.NikitaSender,
			TestMode: cfg.NikitaTestMode,
		})
		if err != nil {
			slog.Error("sms_provider_initialization_failed", "provider", cfg.SMSProvider, "error", err)
			os.Exit(1)
		}
		smsSender = sender
	}
	if cfg.IsProductionLike() && smsSender == nil && !allowsNoSMSProvider(cfg) {
		slog.Error("sms_provider_missing")
		os.Exit(1)
	}

	prepareUploadScratchDir()

	var fileStore storage.ObjectStore
	var storageErr error
	if cfg.StorageDriver == "s3" {
		fileStore, storageErr = storage.NewS3(context.Background(), storage.S3Options{
			Region:               cfg.S3Region,
			Bucket:               cfg.S3Bucket,
			DeletionLedgerBucket: cfg.S3DeletionLedgerBucket,
		})
	} else {
		fileStore, storageErr = storage.NewLocal(cfg.UploadDir)
	}
	if storageErr != nil {
		slog.Error("file_storage_initialization_failed", "error", storageErr)
		os.Exit(1)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db := bootstrap.OpenDatabase(rootCtx, cfg)
	defer db.Close()

	migrationCtx, migrationCancel := context.WithTimeout(rootCtx, 60*time.Second)
	migrate := db.ApplyMigrations
	if cfg.IsProduction() {
		// Deployment applies DDL with a separate short-lived identity.
		migrate = db.CheckRuntimeSchema
	}
	if err := migrate(migrationCtx); err != nil {
		migrationCancel()
		slog.Error("database_migration_failed", "error", err)
		os.Exit(1)
	}
	migrationCancel()

	httpapi.SetState(cfg, db, smsSender, fileStore)
	if cfg.FCMProjectID != "" && cfg.FCMServiceAccountJSON != "" {
		pushSender, err := notifications.NewFirebaseSender(rootCtx, cfg.FCMProjectID, cfg.FCMServiceAccountJSON)
		if err != nil {
			slog.Error("firebase_push_initialization_failed", "error", err)
		} else {
			if cfg.FCMAPIBaseURL != "" {
				pushSender.WithAPIBaseURL(cfg.FCMAPIBaseURL)
				slog.Warn("firebase_push_api_overridden", "base_url", cfg.FCMAPIBaseURL)
			}
			httpapi.SetPushSender(pushSender)
		}
	} else {
		slog.Warn("firebase_push_disabled", "reason", "FCM_PROJECT_ID or FCM_SERVICE_ACCOUNT_JSON is missing")
	}
	deletionWorkerDone := make(chan struct{})
	go func() {
		defer close(deletionWorkerDone)
		storage.RunDeletionWorker(rootCtx, db.Pool, fileStore)
	}()
	authPrunerDone := make(chan struct{})
	go func() {
		defer close(authPrunerDone)
		httpapi.RunAuthHistoryPruner(rootCtx)
	}()
	// A lost payment callback must not leave a paid subscription switched off.
	paymentReconcilerDone := make(chan struct{})
	go func() {
		defer close(paymentReconcilerDone)
		httpapi.RunSubscriptionPaymentReconciler(rootCtx)
	}()
	httpapi.SetCORSAllowedOrigins(cfg.CORSAllowedOrigins)
	httpapi.SetReadyCheck(func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if db.Ping(ctx) != nil {
			return false
		}
		checker, ok := fileStore.(storage.HealthChecker)
		return ok && checker.Check(ctx) == nil
	})

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewRouter(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		slog.Info("api_starting", "environment", cfg.Env, "listen_address", cfg.HTTPAddr)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case <-rootCtx.Done():
		slog.Info("shutdown_signal_received")
	case err := <-serverErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http_server_stopped_unexpectedly", "error", err)
		}
		stop()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful_shutdown_failed", "error", err)
		_ = server.Close()
	}
	<-deletionWorkerDone
	<-authPrunerDone
	<-paymentReconcilerDone
	slog.Info("api_stopped")
}

func allowsNoSMSProvider(cfg config.Config) bool {
	if cfg.IsStaging() {
		return cfg.StagingTestSMSPhone != "" && cfg.StagingTestSMSCode != ""
	}
	return cfg.IsProduction() && cfg.ReviewOnlyMode
}
