package database_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/analytics"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/database"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/subscriptions"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/watchdog"
)

// Only use an isolated, migrated fixture. The runtime roles have no DDL, so
// this cannot share the database reset by the migration integration suite.
func TestRuntimeGrants(t *testing.T) {
	if os.Getenv("TEST_ROLE_API_URL") == "" {
		t.Skip("run with the runtime role fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	open := func(key string) *database.DB {
		t.Helper()
		url := os.Getenv(key)
		if url == "" {
			t.Fatal("missing " + key)
		}
		db, err := database.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db
	}
	api, bot, monitor := open("TEST_ROLE_API_URL"), open("TEST_ROLE_BOT_URL"), open("TEST_ROLE_MONITOR_URL")
	if err := api.CheckRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := open("TEST_ROLE_OWNER_URL").CheckRuntimeSchema(ctx); err == nil {
		t.Fatal("unsafe runtime accepted")
	}
	for _, q := range []struct {
		db        *database.DB
		statement string
	}{
		{api, "DELETE FROM schema_migrations WHERE false"},
		{bot, "SELECT code_hash FROM sms_login_codes LIMIT 0"},
		{bot, "SELECT storage_path FROM files LIMIT 0"},
		{monitor, "SELECT phone FROM users LIMIT 0"},
		{monitor, "SELECT token FROM push_tokens LIMIT 0"},
		{monitor, "UPDATE users SET name=NULL WHERE false"},
	} {
		if _, err := q.db.Pool.Exec(ctx, q.statement); err == nil {
			t.Fatal("forbidden statement accepted: " + q.statement)
		}
	}
	const phone = "+996700000027"
	if _, err := api.Pool.Exec(ctx, "INSERT INTO users (phone,name) VALUES ($1,'fixture')", phone); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = api.Pool.Exec(ctx, "DELETE FROM users WHERE phone=$1", phone) }()
	tx, err := bot.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := subscriptions.GrantByPhone(ctx, tx, phone, "standard", 30, "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := analytics.LoadClientStats(ctx, tx, phone); err != nil {
		t.Fatal(err)
	}
	if ok, err := subscriptions.RevokeByPhone(ctx, tx, phone); !ok || err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE account_subscriptions SET status='active',current_period_end=now()-interval '1 day' WHERE user_id=(SELECT id FROM users WHERE phone=$1)", phone); err != nil {
		t.Fatal(err)
	}
	status, err := subscriptions.LoadStatus(ctx, tx, phone)
	if err != nil || status.Status != "expired" {
		t.Fatalf("stale subscription status: %v %v", status.Status, err)
	}
	if stats := watchdog.CollectStats(ctx, monitor.Pool); len(stats.Problems) > 0 {
		t.Fatal(stats.Problems)
	}
}
