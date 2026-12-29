package reminder

import (
	"context"
	"log"
	"time"
)

type Job struct {
	Reminder
	LeaveAt time.Time
	Token   string // Одна аренда задания. При повторном захвате токен меняется.
}

type Queue interface {
	ClaimReminder(ctx context.Context, now time.Time) (*Job, error)
	FinishReminder(ctx context.Context, job Job, nextAttempt time.Time) error
}

type Worker struct {
	queue  Queue
	sender Sender
	Now    func() time.Time
}

func NewWorker(queue Queue, sender Sender) *Worker {
	return &Worker{queue: queue, sender: sender, Now: time.Now}
}

// Run разбирает очередь сразу при старте. Пауза нужна только при простое или ошибке БД.
func (w *Worker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		claimed, err := w.process(ctx)
		if err == nil && claimed {
			continue
		}
		if err != nil && ctx.Err() == nil {
			log.Print("reminder queue unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// ProcessOnce обрабатывает до одного задания. Ошибка доставки отражается
// в статусе задания. Ошибки обращения к очереди возвращаются вызывающему коду.
func (w *Worker) ProcessOnce(ctx context.Context) error {
	_, err := w.process(ctx)
	return err
}

func (w *Worker) process(ctx context.Context) (bool, error) {
	// Ограничение на весь цикл короче срока аренды в PostgreSQL (30 с).
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	job, err := w.queue.ClaimReminder(ctx, w.Now())
	if err != nil || job == nil {
		return false, err
	}
	deadline := job.DueAt.Add(2 * time.Minute)
	if job.Kind == "prepare" && job.LeaveAt.Before(deadline) {
		deadline = job.LeaveAt
	}
	remaining := deadline.Sub(w.Now())
	if remaining <= 0 {
		job.Status = "expired"
		return true, w.queue.FinishReminder(ctx, *job, job.DueAt)
	}

	sendCtx, stop := context.WithTimeout(ctx, min(5*time.Second, remaining))
	job.Attempts++
	err = w.sender.Send(sendCtx, job.Reminder)
	stop()
	next := job.DueAt
	job.Status = "sent"
	if err != nil {
		job.Status = "failed"
		delays := [...]time.Duration{5 * time.Second, 15 * time.Second}
		if job.Attempts <= len(delays) {
			next = w.Now().Add(delays[job.Attempts-1])
			if next.Before(deadline) {
				job.Status = "pending"
			}
		}
		log.Printf("reminder id=%d attempt=%d delivery failed, status=%s", job.ID, job.Attempts, job.Status)
	}
	return true, w.queue.FinishReminder(ctx, *job, next)
}
