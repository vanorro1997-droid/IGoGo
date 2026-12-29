package storage

import (
	"context"
	"time"
)

func (s *Store) ReadAPIResponse(ctx context.Context, key string) ([]byte, time.Time, error) {
	var body []byte
	var received time.Time
	err := s.db.QueryRowContext(ctx, `
		UPDATE external_api_cache SET hit_count = hit_count + 1
		WHERE cache_key = $1 AND expires_at > now()
		RETURNING payload, created_at`, key).Scan(&body, &received)
	return body, received.UTC(), err
}

func (s *Store) WriteAPIResponse(ctx context.Context, key, provider string, body []byte, received, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO external_api_cache (cache_key, provider, payload, created_at, expires_at)
		VALUES ($1, $2, $3::jsonb, $4, $5)
		ON CONFLICT (cache_key) DO UPDATE SET
			payload = EXCLUDED.payload, created_at = EXCLUDED.created_at,
			expires_at = EXCLUDED.expires_at, hit_count = 0
		WHERE external_api_cache.expires_at <= now()`, key, provider, body, received, expires)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		DELETE FROM external_api_cache WHERE cache_key IN (
			SELECT cache_key FROM external_api_cache WHERE expires_at <= now()
			ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
		)`)
	return err
}
