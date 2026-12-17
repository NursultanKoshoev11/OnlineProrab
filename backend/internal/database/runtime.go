package database

import (
	"context"
	"fmt"
	"io/fs"
)

// CheckRuntimeSchema runs without DDL, including on restarts. A newer ledger
// is allowed so a backwards-compatible release can be rolled back.
func (db *DB) CheckRuntimeSchema(ctx context.Context) error {
	var safe bool
	err := db.Pool.QueryRow(ctx, `SELECT NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls
        OR has_schema_privilege('public','CREATE')
        OR has_table_privilege('public.schema_migrations','INSERT, UPDATE, DELETE, TRUNCATE'))
        FROM pg_roles WHERE rolname=current_user`).Scan(&safe)
	if err != nil {
		return fmt.Errorf("check runtime database role: %w", err)
	}
	if !safe {
		return fmt.Errorf("API database role has administrative or migration privileges")
	}
	names, err := fs.Glob(migrationFiles, "migrations/*.up.sql")
	if err != nil {
		return err
	}
	versions := make([]int64, 0, len(names))
	for _, name := range names {
		version, err := migrationVersion(name[len("migrations/"):])
		if err != nil {
			return err
		}
		versions = append(versions, version)
	}
	var missing int
	err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM unnest($1::bigint[]) v(version)
        WHERE NOT EXISTS (SELECT 1 FROM public.schema_migrations m WHERE m.version=v.version)`, versions).Scan(&missing)
	if err != nil {
		return fmt.Errorf("read migration ledger: %w", err)
	}
	if missing != 0 {
		return fmt.Errorf("run migration job first, missing %d migrations", missing)
	}
	return nil
}
