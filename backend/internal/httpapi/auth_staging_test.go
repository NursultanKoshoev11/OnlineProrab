package httpapi

import (
	"context"
	"fmt"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/testsupport"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/database"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRequestSMSCodeFailsClosedWhenStagingSMSDeliveryIsUnavailable(t *testing.T) {
	db := openSMSAuthTestDB(t)
	oldState := appState
	defer func() { appState = oldState }()
	appState = State{
		DB:                db,
		JWTSecret:         "staging-test-signing-key-1234567890",
		AccessTokenTTL:    time.Hour,
		IsProductionLike:  true,
		IsDevelopment:     false,
		DevSMSCodeEnabled: true, // Simulate a hostile environment override.
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sms/request", strings.NewReader(`{"phone":"+996700000001"}`))
	rec := httptest.NewRecorder()
	RequestSMSCode(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status %d when staging has no SMS sender, got %d: %s", http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "dev_code") || strings.Contains(rec.Body.String(), developmentSMSCode) {
		t.Fatalf("staging response exposed a development code: %s", rec.Body.String())
	}

	var storedCodes int
	if err := db.Pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM sms_login_codes`).Scan(&storedCodes); err != nil {
		t.Fatalf("count stored SMS codes: %v", err)
	}
	if storedCodes != 0 {
		t.Fatalf("expected no unusable SMS code to remain in the database, got %d", storedCodes)
	}
}

func TestPruneAuthHistoryDeletesExpiredRowsAcrossBatches(t *testing.T) {
	db := openSMSAuthTestDB(t)
	oldState := appState
	defer func() { appState = oldState }()
	appState = State{DB: db}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO auth_attempts (phone, remote_key, action, succeeded, created_at)
		SELECT '+996700000001', '198.51.100.8', 'sms_request', TRUE, now() - interval '8 days'
		FROM generate_series(1, $1)
	`, authAttemptPruneBatch+1); err != nil {
		t.Fatalf("seed expired SMS attempts: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO auth_attempts (phone, remote_key, action, succeeded, created_at)
		VALUES ('+996700000002', '198.51.100.9', 'sms_request', TRUE, now() - interval '6 days')
	`); err != nil {
		t.Fatalf("seed recent SMS attempt: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO sms_login_codes (phone, code_hash, expires_at)
		VALUES
			('+996700000001', 'expired-hash-1', now() - interval '25 hours'),
			('+996700000002', 'expired-hash-2', now() - interval '23 hours')
	`); err != nil {
		t.Fatalf("seed expired SMS codes: %v", err)
	}

	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO idempotency_keys (route, expires_at) VALUES
		('files/upload', now() - interval '1 hour'),
		('files/upload', now() + interval '1 hour'),
		('unrelated', now() - interval '1 hour')
	`); err != nil {
		t.Fatal(err)
	}
	if err := pruneAuthHistory(ctx); err != nil {
		t.Fatalf("prune expired login records: %v", err)
	}

	var attempts, codes int
	var keys, expired int
	if err := db.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE route='files/upload' AND expires_at < now())
		FROM idempotency_keys
	`).Scan(&keys, &expired); err != nil || keys != 2 || expired != 0 {
		t.Fatalf("unexpected retry keys after cleanup: %d, expired %d, err %v", keys, expired, err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM auth_attempts`).Scan(&attempts); err != nil {
		t.Fatalf("count SMS attempts after pruning: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected only the recent SMS attempt to remain, got %d", attempts)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM sms_login_codes`).Scan(&codes); err != nil {
		t.Fatalf("count SMS codes after pruning: %v", err)
	}
	if codes != 1 {
		t.Fatalf("expected the code less than 24 hours past expiry to remain, got %d", codes)
	}
}

func openSMSAuthTestDB(t *testing.T) *database.DB {
	t.Helper()
	url := testsupport.DatabaseURL(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adminDB, err := database.Open(ctx, url)
	if err != nil {
		t.Fatalf("open auth test database: %v", err)
	}
	schema := fmt.Sprintf("auth_sms_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, err := adminDB.Pool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		adminDB.Close()
		t.Fatalf("create isolated auth test schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = adminDB.Pool.Exec(cleanupCtx, `DROP SCHEMA `+schema+` CASCADE`)
		adminDB.Close()
	})

	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse auth test database URL: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("create isolated auth test connection pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated auth test database: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE sms_login_codes (
			id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			phone TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			consumed_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		t.Fatalf("create isolated SMS code table: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE auth_attempts (
			id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			phone TEXT,
			remote_key TEXT NOT NULL,
			action TEXT NOT NULL,
			succeeded BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		t.Fatalf("create isolated auth attempt table: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE users (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			phone TEXT NOT NULL UNIQUE,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		t.Fatalf("create isolated user table: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE refresh_sessions (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			token_hash TEXT NOT NULL UNIQUE,
			previous_token_hash TEXT,
			device_name TEXT,
			expires_at TIMESTAMPTZ NOT NULL,
			revoked_at TIMESTAMPTZ,
			last_used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE TABLE auth_session_bootstrap_tokens (
			token_hash TEXT PRIMARY KEY,
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			expires_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
	`); err != nil {
		t.Fatalf("create isolated refresh session tables: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE expense_ai_search_attempts (
			id BIGSERIAL PRIMARY KEY,
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX idx_test_expense_ai_search_attempts_user_created
			ON expense_ai_search_attempts(user_id, created_at DESC);
		CREATE INDEX idx_test_expense_ai_search_attempts_created
			ON expense_ai_search_attempts(created_at);
		CREATE TABLE idempotency_keys (
			id BIGSERIAL PRIMARY KEY,
			route TEXT NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL
		);
		-- The retention pruner also trims the audit log.
		CREATE TABLE audit_logs (
			id BIGSERIAL PRIMARY KEY,
			actor_id UUID,
			project_id UUID,
			action TEXT NOT NULL,
			entity_type TEXT,
			entity_id TEXT,
			metadata JSONB,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
	`); err != nil {
		t.Fatalf("create isolated AI search table: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE project_invites (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			project_id UUID NOT NULL,
			phone TEXT NOT NULL,
			role TEXT NOT NULL,
			accepted_at TIMESTAMPTZ,
			revoked_at TIMESTAMPTZ,
			expires_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		t.Fatalf("create isolated project invite table: %v", err)
	}
	return &database.DB{Pool: pool}
}
