package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/reminder"
	"github.com/vanorro1997-droid/IGoGo/internal/storage"
	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

type tripHandlers struct {
	planner trip.Planner
	store   *storage.Store
}

func (h tripHandlers) ready(w http.ResponseWriter, r *http.Request) {
	if h.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if h.store.Ping(ctx) != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// Pointers distinguish missing coordinates from points on a zero meridian.
type coordinates struct {
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

func (c coordinates) valid() bool {
	return c.Lat != nil && c.Lon != nil && *c.Lat >= -90 && *c.Lat <= 90 && *c.Lon >= -180 && *c.Lon <= 180
}

func planRequest(r *http.Request, now time.Time) (trip.Request, error) {
	var req trip.Request
	var body struct {
		From              coordinates `json:"from"`
		To                coordinates `json:"to"`
		EarliestDeparture time.Time   `json:"earliest_departure"`
		Timezone          string      `json:"timezone"`
		Transport         string      `json:"transport"`
		Buffer            *int        `json:"boarding_buffer_sec"`
	}
	if decodeJSONBody(r, &body) != nil {
		return req, errors.New("invalid request, expected JSON with an RFC3339 earliest_departure")
	}
	if !body.From.valid() || !body.To.valid() {
		return req, errors.New("from and to require lat in [-90,90] and lon in [-180,180]")
	}
	req.From = trip.Point{Lat: *body.From.Lat, Lon: *body.From.Lon}
	req.To = trip.Point{Lat: *body.To.Lat, Lon: *body.To.Lon}
	if req.From == req.To {
		return req, errors.New("from and to must differ")
	}
	if !body.EarliestDeparture.After(now) || body.EarliestDeparture.After(now.Add(30*24*time.Hour)) {
		return req, errors.New("earliest_departure must be in the next 30 days")
	}
	// Never move the earliest permitted departure backwards when normalizing.
	req.EarliestDeparture = body.EarliestDeparture.UTC().Add(time.Second - 1).Truncate(time.Second)
	if _, err := time.LoadLocation(body.Timezone); err != nil || body.Timezone == "" || body.Timezone == "Local" {
		return req, errors.New("timezone must be an IANA name, e.g. Europe/Moscow")
	}
	req.Timezone = body.Timezone
	if body.Transport != "" && body.Transport != "bus" && body.Transport != "train" {
		return req, errors.New("transport must be bus or train")
	}
	req.Transport = body.Transport
	req.BoardingBufferSec = 300
	if body.Buffer != nil {
		req.BoardingBufferSec = *body.Buffer
	}
	if req.BoardingBufferSec < 0 || req.BoardingBufferSec > 1800 {
		return req, errors.New("boarding_buffer_sec must be between 0 and 1800")
	}
	return req, nil
}

func (h tripHandlers) plan(w http.ResponseWriter, r *http.Request) {
	req, err := planRequest(r, time.Now())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	options, err := h.planner.Plan(r.Context(), req)
	if errors.Is(err, trip.ErrNoRoute) {
		writeJSONError(w, http.StatusUnprocessableEntity, "no feasible direct route")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "routing source unavailable")
		return
	}
	plan := trip.Plan{Options: options, Timezone: req.Timezone}
	if h.store != nil {
		user, _ := userFromContext(r.Context())
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := h.store.SavePlan(ctx, user.ID, &plan); err != nil {
			tripError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, plan)
}

func (h tripHandlers) save(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PlanID   int64  `json:"plan_id"`
		OptionID string `json:"option_id"`
	}
	if decodeJSONBody(r, &body) != nil || body.PlanID < 1 || body.OptionID == "" {
		writeJSONError(w, http.StatusBadRequest, "expected plan_id and option_id only")
		return
	}
	user, _ := userFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	saved, err := h.store.SaveTrip(ctx, user.ID, body.PlanID, body.OptionID)
	if err != nil {
		tripError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func tripID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSONError(w, http.StatusBadRequest, "expected a positive trip id")
		return 0, false
	}
	return id, true
}

func (h tripHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := tripID(w, r)
	if !ok {
		return
	}
	user, _ := userFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	saved, err := h.store.Trip(ctx, user.ID, id)
	if err != nil {
		tripError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h tripHandlers) reminders(w http.ResponseWriter, r *http.Request) {
	id, ok := tripID(w, r)
	if !ok {
		return
	}
	user, _ := userFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if r.Method == http.MethodDelete {
		if err := h.store.CancelReminders(ctx, user.ID, id); err != nil {
			tripError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body struct {
		Minutes *int `json:"prepare_minutes"`
	}
	if decodeJSONBody(r, &body) != nil || body.Minutes == nil || *body.Minutes < 0 || *body.Minutes > 1440 {
		writeJSONError(w, http.StatusBadRequest, reminder.ErrMinutes.Error())
		return
	}
	events, err := h.store.SetReminders(ctx, user.ID, id, *body.Minutes)
	if err != nil {
		tripError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reminders": events})
}

func tripError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, trip.ErrNotFound), errors.Is(err, reminder.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "trip, plan or option not found")
	case errors.Is(err, trip.ErrExpired):
		writeJSONError(w, http.StatusGone, trip.ErrExpired.Error())
	case errors.Is(err, reminder.ErrTooLate):
		writeJSONError(w, http.StatusConflict, reminder.ErrTooLate.Error())
	default:
		writeJSONError(w, http.StatusServiceUnavailable, "trip storage unavailable")
	}
}
