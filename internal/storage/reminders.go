package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/reminder"
)

func (s *Store) SetReminders(ctx context.Context, userID, tripID int64, prepareMinutes int) ([]reminder.Reminder, error) {
	return s.configureReminders(ctx, userID, tripID, &prepareMinutes)
}

func (s *Store) CancelReminders(ctx context.Context, userID, tripID int64) error {
	_, err := s.configureReminders(ctx, userID, tripID, nil)
	return err
}

// Блокировка поездки сериализует одновременные настройки и отмены одного владельца.
func (s *Store) configureReminders(ctx context.Context, userID, tripID int64, minutes *int) ([]reminder.Reminder, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var leaveAt, now time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT leave_at, now() FROM trips WHERE id = $1 AND user_id = $2 FOR UPDATE
	`, tripID, userID).Scan(&leaveAt, &now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, reminder.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	var events []reminder.Reminder
	var prepareAt time.Time
	if minutes != nil {
		events, err = reminder.Schedule(now, leaveAt, *minutes)
		if err != nil {
			return nil, err
		}
		prepareAt = leaveAt.Add(-time.Duration(*minutes) * time.Minute)
	}
	if len(events) < 2 {
		// Повтор настройки в момент отправки не должен отменять то же задание.
		_, err = tx.ExecContext(ctx, `
			UPDATE reminders SET status = 'cancelled', locked_until = NULL, lease_token = NULL
			WHERE trip_id = $1 AND status IN ('pending', 'processing')
			  AND ($2 OR (kind = 'prepare' AND due_at <> $3))
		`, tripID, minutes == nil, prepareAt)
		if err != nil {
			return nil, err
		}
	}
	for i := range events {
		e := &events[i]
		// Не сбрасываем активную аренду и счётчик попыток при повторном PUT.
		_, err = tx.ExecContext(ctx, `
			INSERT INTO reminders (trip_id, kind, due_at, next_attempt_at) VALUES ($1, $2, $3, $3)
			ON CONFLICT (trip_id, kind) DO UPDATE SET
				due_at = EXCLUDED.due_at, next_attempt_at = EXCLUDED.due_at,
				status = 'pending', attempts = 0, locked_until = NULL, lease_token = NULL
			WHERE reminders.status <> 'sent'
			  AND (reminders.status = 'cancelled' OR reminders.due_at <> EXCLUDED.due_at)
		`, tripID, e.Kind, e.DueAt)
		if err != nil {
			return nil, err
		}
		e.TripID = tripID
		err = tx.QueryRowContext(ctx, `
			SELECT id, due_at, status, attempts FROM reminders WHERE trip_id = $1 AND kind = $2
		`, tripID, e.Kind).Scan(&e.ID, &e.DueAt, &e.Status, &e.Attempts)
		if err != nil {
			return nil, err
		}
		e.DueAt = e.DueAt.UTC()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

// ClaimReminder фиксирует аренду одной SQL-командой до вызова Sender.
func (s *Store) ClaimReminder(ctx context.Context, now time.Time) (*reminder.Job, error) {
	var job reminder.Job
	err := s.db.QueryRowContext(ctx, `
		WITH candidate AS (
			SELECT r.id, t.user_id, t.leave_at
			FROM reminders r JOIN trips t ON t.id = r.trip_id
			WHERE r.next_attempt_at <= $1
			  AND (r.status = 'pending' OR (r.status = 'processing' AND r.locked_until <= $1))
			ORDER BY r.next_attempt_at, r.id
			LIMIT 1 FOR UPDATE OF r SKIP LOCKED
		)
		UPDATE reminders r SET status = 'processing', lease_token = gen_random_uuid(),
		    locked_until = $1::timestamptz + interval '30 seconds'
		FROM candidate c WHERE r.id = c.id
		RETURNING r.id, r.trip_id, r.kind, r.due_at, r.status, r.attempts, r.dedupe_key::text,
		          c.user_id, c.leave_at, r.lease_token::text
	`, now).Scan(&job.ID, &job.TripID, &job.Kind, &job.DueAt, &job.Status, &job.Attempts,
		&job.DedupeKey, &job.UserID, &job.LeaveAt, &job.Token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job.DueAt = job.DueAt.UTC()
	return &job, nil
}

func (s *Store) FinishReminder(ctx context.Context, job reminder.Job, nextAttempt time.Time) error {
	// После отмены или нового захвата старый worker не меняет задание.
	_, err := s.db.ExecContext(ctx, `
		UPDATE reminders SET status = $3, attempts = $4, next_attempt_at = $5,
			lease_token = NULL, locked_until = NULL
		WHERE id = $1 AND lease_token = $2 AND status = 'processing'
	`, job.ID, job.Token, job.Status, job.Attempts, nextAttempt)
	return err
}
