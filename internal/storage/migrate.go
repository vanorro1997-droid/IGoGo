package storage

import (
	"context"
	"embed"
	"fmt"
	"strings"

	"github.com/vanorro1997-droid/IGoGo/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Migrate upgrades both existing Compose volumes and empty databases.
// Concurrent app instances wait until the entire schema is visible.
func (s *Store) Migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(4809461)"); err != nil {
		return err
	}
	var initialized bool
	if err = tx.QueryRowContext(ctx, "SELECT to_regclass('app_user') IS NOT NULL").Scan(&initialized); err != nil {
		return err
	}
	if !initialized {
		// schema.sql is also an independent transaction for docker-entrypoint-initdb.d.
		_, base, start := strings.Cut(db.Schema, "BEGIN;")
		base, end := strings.CutSuffix(strings.TrimSpace(base), "COMMIT;")
		if !start || !end {
			return fmt.Errorf("invalid schema.sql transaction")
		}
		if _, err = tx.ExecContext(ctx, base); err != nil {
			return fmt.Errorf("base schema: %w", err)
		}
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
 name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, f := range files {
		result, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(name) VALUES ($1) ON CONFLICT DO NOTHING", f.Name())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		script, err := migrations.ReadFile("migrations/" + f.Name())
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("migration %s: %w", f.Name(), err)
		}
	}
	return tx.Commit()
}
