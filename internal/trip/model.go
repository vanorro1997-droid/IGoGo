// Package trip describes a door-to-door plan and the selected itinerary.
package trip

import (
	"context"
	"errors"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/providers/weather"
)

var (
	ErrNoRoute     = errors.New("no feasible route")
	ErrUnavailable = errors.New("routing source unavailable")
	ErrNotFound    = errors.New("trip or plan not found")
	ErrExpired     = errors.New("plan expired or departure passed")
)

type Point struct {
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	StationID string  `json:"station_id,omitempty"`
	Name      string  `json:"name,omitempty"`
}

type Request struct {
	From              Point     `json:"from"`
	To                Point     `json:"to"`
	EarliestDeparture time.Time `json:"earliest_departure"`
	Timezone          string    `json:"timezone"`
	Transport         string    `json:"transport,omitempty"`
	BoardingBufferSec int       `json:"boarding_buffer_sec"`
}

type Walk struct {
	DistanceM, DurationSec int
	Source                 string
	IsReal                 bool
	ReceivedAt             time.Time
}

type WalkingProvider interface {
	Walk(context.Context, Point, Point) (Walk, error)
}

type RoutingProvider interface {
	Route(context.Context, Request) ([]Option, error)
}

type Segment struct {
	Type             string    `json:"type"`
	From             Point     `json:"from"`
	To               Point     `json:"to"`
	DepartureAt      time.Time `json:"departure_at"`
	ArrivalAt        time.Time `json:"arrival_at"`
	DurationSec      int       `json:"duration_sec"`
	DistanceM        int       `json:"distance_m,omitempty"`
	RouteID          string    `json:"route_id,omitempty"`
	RouteNumber      string    `json:"route_number,omitempty"`
	TransportSubtype string    `json:"transport_subtype,omitempty"`
	Source           string    `json:"source"`
	IsReal           bool      `json:"is_real"`
	ReceivedAt       time.Time `json:"received_at"`
}

type Weather struct {
	weather.Forecast
	Description string `json:"description"`
	IsReal      bool   `json:"is_real"`
}

type Option struct {
	OptionID    string    `json:"option_id"`
	LeaveAt     time.Time `json:"leave_at"`
	ArrivalAt   time.Time `json:"arrival_at"`
	DurationSec int       `json:"duration_sec"`
	WaitSec     int       `json:"wait_sec"`
	Segments    []Segment `json:"segments"`
	Weather     *Weather  `json:"weather"`
	Warnings    []string  `json:"warnings"`
}

type Plan struct {
	PlanID    int64      `json:"plan_id,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Timezone  string     `json:"timezone"`
	Options   []Option   `json:"options"`
}

type Trip struct {
	ID       int64  `json:"id"`
	PlanID   int64  `json:"plan_id"`
	Timezone string `json:"timezone"`
	Option
}
