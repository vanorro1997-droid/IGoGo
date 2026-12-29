package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

func (s *Store) SavePlan(ctx context.Context, userID int64, plan *trip.Plan) error {
	data, err := json.Marshal(plan.Options)
	if err != nil {
		return err
	}
	var expires time.Time
	// Bound cleanup work per request. A trip has its own persistent snapshot.
	err = s.db.QueryRowContext(ctx, `
 WITH expired AS (
    DELETE FROM trip_plans WHERE id IN (
       SELECT id FROM trip_plans WHERE expires_at<=now() ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
    )
 )
 INSERT INTO trip_plans(user_id,timezone,options) VALUES ($1,$2,$3)
 RETURNING id,expires_at`, userID, plan.Timezone, data).Scan(&plan.PlanID, &expires)
	if err != nil {
		return err
	}
	expires = expires.UTC()
	plan.ExpiresAt = &expires
	return nil
}

// SaveTrip selects a server-side option. Serializing on the plan also makes
// concurrent retries of a selection return the same trip.
func (s *Store) SaveTrip(ctx context.Context, userID, planID int64, optionID string) (trip.Trip, error) {
	var saved trip.Trip
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return saved, err
	}
	defer tx.Rollback()
	var raw []byte
	var expired bool
	err = tx.QueryRowContext(ctx, `
 SELECT timezone,options,expires_at<=now() FROM trip_plans
 WHERE id=$1 AND user_id=$2 FOR UPDATE`, planID, userID).Scan(&saved.Timezone, &raw, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return saved, trip.ErrNotFound
	}
	if err != nil {
		return saved, err
	}
	if expired {
		return saved, trip.ErrExpired
	}
	var options []trip.Option
	if err = json.Unmarshal(raw, &options); err != nil {
		return saved, err
	}
	for _, o := range options {
		if o.OptionID == optionID {
			saved.Option = o
			break
		}
	}
	if saved.OptionID == "" {
		return saved, trip.ErrNotFound
	}
	if !saved.LeaveAt.After(time.Now()) {
		return saved, trip.ErrExpired
	}
	saved.PlanID = planID

	err = tx.QueryRowContext(ctx, `
 INSERT INTO trips(user_id,plan_id,option_id,timezone,leave_at,arrival_at,wait_sec,weather,warnings)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
 ON CONFLICT (user_id,plan_id,option_id) DO NOTHING RETURNING id`,
		userID, planID, optionID, saved.Timezone, saved.LeaveAt, saved.ArrivalAt, saved.WaitSec, saved.Weather, saved.Warnings).Scan(&saved.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, "SELECT id FROM trips WHERE user_id=$1 AND plan_id=$2 AND option_id=$3", userID, planID, optionID).Scan(&saved.ID)
		return saved, err
	}
	if err != nil {
		return saved, err
	}
	for i, seg := range saved.Segments {
		_, err = tx.ExecContext(ctx, `
     INSERT INTO trip_segments(trip_id,seq,kind,departure_at,arrival_at,details)
     VALUES ($1,$2,$3,$4,$5,$6::jsonb - 'type' - 'departure_at' - 'arrival_at')`,
			saved.ID, i+1, seg.Type, seg.DepartureAt, seg.ArrivalAt, seg)
		if err != nil {
			return saved, err
		}
	}
	return saved, tx.Commit()
}

func (s *Store) Trip(ctx context.Context, userID, id int64) (trip.Trip, error) {
	var t trip.Trip
	var weather, warnings []byte
	err := s.db.QueryRowContext(ctx, `
 SELECT id,plan_id,option_id,timezone,leave_at,arrival_at,wait_sec,weather,warnings
 FROM trips WHERE id=$1 AND user_id=$2`, id, userID).Scan(&t.ID, &t.PlanID, &t.OptionID, &t.Timezone, &t.LeaveAt, &t.ArrivalAt, &t.WaitSec, &weather, &warnings)
	if errors.Is(err, sql.ErrNoRows) {
		return t, trip.ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.LeaveAt, t.ArrivalAt = t.LeaveAt.UTC(), t.ArrivalAt.UTC()
	t.DurationSec = int(t.ArrivalAt.Sub(t.LeaveAt) / time.Second)
	if len(weather) > 0 {
		if err = json.Unmarshal(weather, &t.Weather); err != nil {
			return t, err
		}
	}
	if err = json.Unmarshal(warnings, &t.Warnings); err != nil {
		return t, err
	}
	rows, err := s.db.QueryContext(ctx, `
 SELECT kind,departure_at,arrival_at,details FROM trip_segments WHERE trip_id=$1 ORDER BY seq`, id)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var seg trip.Segment
		var details []byte
		if err = rows.Scan(&seg.Type, &seg.DepartureAt, &seg.ArrivalAt, &details); err != nil {
			return t, err
		}
		if err = json.Unmarshal(details, &seg); err != nil {
			return t, err
		}
		seg.DepartureAt, seg.ArrivalAt = seg.DepartureAt.UTC(), seg.ArrivalAt.UTC()
		t.Segments = append(t.Segments, seg)
	}
	return t, rows.Err()
}
