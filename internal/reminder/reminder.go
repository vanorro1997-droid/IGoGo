// Package reminder рассчитывает события поездки и обрабатывает очередь отправки.
package reminder

import (
	"context"
	"errors"
	"log"
	"time"
)

var (
	ErrNotFound = errors.New("trip not found")
	ErrTooLate  = errors.New("trip has already started")
	ErrMinutes  = errors.New("prepare_minutes must be between 0 and 1440")
)

type Reminder struct {
	ID        int64     `json:"id"`
	TripID    int64     `json:"trip_id"`
	Kind      string    `json:"kind"`
	DueAt     time.Time `json:"due_at"`
	Status    string    `json:"status"`
	Attempts  int       `json:"attempts"`
	UserID    int64     `json:"-"`
	DedupeKey string    `json:"-"`
}

// Schedule принимает уже рассчитанное время выхода с учётом пути и посадки.
func Schedule(now, leaveAt time.Time, prepareMinutes int) ([]Reminder, error) {
	if prepareMinutes < 0 || prepareMinutes > 1440 {
		return nil, ErrMinutes
	}
	if !leaveAt.After(now) {
		return nil, ErrTooLate
	}
	leaveAt = leaveAt.UTC()
	prepareAt := leaveAt.Add(-time.Duration(prepareMinutes) * time.Minute)
	var events []Reminder
	if prepareMinutes > 0 && prepareAt.After(now) {
		events = append(events, Reminder{Kind: "prepare", DueAt: prepareAt})
	}
	return append(events, Reminder{Kind: "leave", DueAt: leaveAt}), nil
}

// Sender должен дедуплицировать повторные попытки по DedupeKey.
type Sender interface {
	Send(context.Context, Reminder) error
}

type LogSender struct{}

func (LogSender) Send(ctx context.Context, r Reminder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	text := "Пора выходить"
	if r.Kind == "prepare" {
		text = "Пора собираться в дорогу"
	}
	log.Printf("reminder id=%d kind=%s sender=log result=sent %s", r.ID, r.Kind, text)
	return nil
}
