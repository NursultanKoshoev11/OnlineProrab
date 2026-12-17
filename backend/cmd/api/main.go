package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/app"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/database"
)

func main() {
	if len(os.Args) > 1 {
		if err := databaseCommand(os.Args[1:]); err != nil {
			// The database driver may include connection details in errors.
			slog.Error("database deployment step failed", "action", os.Args[1])
			os.Exit(1)
		}
		return
	}
	app.Run()
}

func databaseCommand(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if len(args) == 1 && args[0] == "migrate" {
		return db.ApplyMigrations(ctx)
	}
	if len(args) != 2 || args[0] != "check-role" {
		return os.ErrInvalid
	}
	var restricted bool
	err = db.Pool.QueryRow(ctx, `SELECT rolname=$1 AND NOT (rolsuper OR rolcreaterole
        OR rolcreatedb OR rolreplication OR rolbypassrls OR has_schema_privilege('public','CREATE'))
        FROM pg_roles WHERE rolname=current_user`, args[1]).Scan(&restricted)
	if err != nil || !restricted {
		return os.ErrPermission
	}
	switch args[1] {
	case "stroy_api":
		return db.CheckRuntimeSchema(ctx)
	case "stroy_access_bot":
		_, err = db.Pool.Exec(ctx, "SELECT phone, name FROM users LIMIT 0")
	case "stroy_watchdog":
		_, err = db.Pool.Exec(ctx, "SELECT count(*) FROM cost_items WHERE false")
	default:
		return os.ErrInvalid
	}
	return err
}
