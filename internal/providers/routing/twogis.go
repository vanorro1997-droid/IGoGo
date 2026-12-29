package routing

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/apicache"
	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

const routingEndpoint = "https://routing.api.2gis.com/public_transport/2.0"
const source = "2gis"

type TwoGIS struct {
	Cache    apicache.Store
	key      string
	endpoint string
	client   *http.Client
}

func NewTwoGIS(key string) *TwoGIS {
	return &TwoGIS{key: key, endpoint: routingEndpoint, client: &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

type requestPoint struct {
	Point trip.Point `json:"point"`
}

type routeRequest struct {
	Source         requestPoint `json:"source"`
	Target         requestPoint `json:"target"`
	Transport      []string     `json:"transport"`
	StartTime      int64        `json:"start_time"`
	EnableSchedule bool         `json:"enable_schedule"`
	Locale         string       `json:"locale"`
}

type routeResult struct {
	ID        string     `json:"route_id"`
	Movements []movement `json:"movements"`
}

type movement struct {
	Type     string `json:"type"`
	Moving   int    `json:"moving_duration"`
	Waiting  int    `json:"waiting_duration"`
	Distance int    `json:"distance"`
	Waypoint struct {
		Name    string `json:"name"`
		Subtype string `json:"subtype"`
	} `json:"waypoint"`
	Routes []struct {
		Names []string `json:"names"`
	} `json:"routes"`
	Metro struct {
		Line string `json:"line_name"`
	} `json:"metro"`
	Alternatives []struct {
		Geometry []struct {
			Selection string `json:"selection"`
		} `json:"geometry"`
	} `json:"alternatives"`
}

func transportModes(filter string) []string {
	switch filter {
	case "train":
		return []string{"suburban_train", "mcc", "mcd"}
	case "bus":
		return []string{"bus", "shuttle_bus", "trolleybus"}
	default:
		return []string{"bus", "shuttle_bus", "trolleybus", "suburban_train", "mcc", "mcd", "metro", "tram"}
	}
}

func (g *TwoGIS) Route(ctx context.Context, req trip.Request) ([]trip.Option, error) {
	payload, err := json.Marshal(routeRequest{
		Source: requestPoint{req.From}, Target: requestPoint{req.To},
		Transport: transportModes(req.Transport), StartTime: req.EarliestDeparture.Unix(),
		EnableSchedule: true, Locale: "ru",
	})
	if err != nil {
		return nil, trip.ErrUnavailable
	}
	endpoint := g.endpoint + "?" + url.Values{"key": {g.key}}.Encode()
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, trip.ErrUnavailable
	}
	call.Header.Set("Content-Type", "application/json")
	call.Header.Set("Accept", "application/json")
	expires := time.Now().Add(24 * time.Hour)
	if req.EarliestDeparture.Before(expires) {
		expires = req.EarliestDeparture
	}
	response, err := apicache.Fetch(g.client, g.Cache, call, payload, apicache.Policy{
		Provider: source, Expires: expires, MaxBytes: 12 << 20,
		Valid: func(body []byte) bool {
			var routes []routeResult
			return json.Unmarshal(body, &routes) == nil && len(routes) > 0
		},
	})
	if err != nil || response.Status != http.StatusOK {
		return nil, trip.ErrUnavailable
	}
	var routes []routeResult
	if err := json.Unmarshal(response.Body, &routes); err != nil || routes == nil {
		return nil, trip.ErrUnavailable
	}
	options := make([]trip.Option, 0, len(routes))
	received := response.ReceivedAt
	for _, route := range routes {
		if option, ok := convertRoute(route, req, received); ok {
			options = append(options, option)
		}
	}
	if len(options) == 0 {
		if len(routes) == 0 {
			return nil, trip.ErrNoRoute
		}
		return nil, trip.ErrUnavailable
	}
	return options, nil
}

func convertRoute(route routeResult, req trip.Request, received time.Time) (trip.Option, bool) {
	start := req.EarliestDeparture.UTC()
	current := start
	option := trip.Option{LeaveAt: start}
	hasRide := false
	for i, leg := range route.Movements {
		if leg.Moving == 0 && leg.Waiting == 0 {
			continue
		}
		kind := leg.kind()
		if kind == "" || leg.Moving < 0 || leg.Waiting < 0 || leg.Distance < 0 {
			return trip.Option{}, false
		}
		from, to, ok := leg.endpoints()
		if !ok {
			return trip.Option{}, false
		}
		if len(option.Segments) == 0 {
			from = req.From
		}
		if len(route.Movements) > i+1 {
			to.Name = route.Movements[i+1].Waypoint.Name
		}
		if leg.Waiting > 0 {
			wait := segment("wait", from, from, current, leg.Waiting, received)
			option.Segments = append(option.Segments, wait)
			current = wait.ArrivalAt
			option.WaitSec += leg.Waiting
		}
		part := segment(kind, from, to, current, leg.Moving, received)
		part.DistanceM = leg.Distance
		if kind != "walk" {
			hasRide = true
			part.TransportSubtype = leg.Waypoint.Subtype
			part.RouteID = route.ID
			part.RouteNumber = leg.Metro.Line
			if part.RouteNumber == "" && len(leg.Routes) > 0 {
				part.RouteNumber = strings.Join(leg.Routes[0].Names, ", ")
			}
		}
		option.Segments = append(option.Segments, part)
		current = part.ArrivalAt
	}
	if !hasRide || !current.After(start) {
		return trip.Option{}, false
	}
	option.Segments[len(option.Segments)-1].To = req.To
	option.ArrivalAt = current
	option.DurationSec = int(current.Sub(start) / time.Second)
	return option, true
}

func segment(kind string, from, to trip.Point, departure time.Time, seconds int, received time.Time) trip.Segment {
	return trip.Segment{
		Type: kind, From: from, To: to, DepartureAt: departure,
		ArrivalAt: departure.Add(time.Duration(seconds) * time.Second), DurationSec: seconds,
		Source: source, IsReal: true, ReceivedAt: received,
	}
}

func (m movement) kind() string {
	switch m.Type {
	case "walkway", "crossing":
		return "walk"
	case "passage":
		switch m.Waypoint.Subtype {
		case "bus", "shuttle_bus", "trolleybus":
			return "bus"
		case "suburban_train", "mcc", "mcd":
			return "train"
		case "metro", "tram":
			return m.Waypoint.Subtype
		}
	}
	return ""
}

func (m movement) endpoints() (trip.Point, trip.Point, bool) {
	if len(m.Alternatives) == 0 || len(m.Alternatives[0].Geometry) == 0 {
		return trip.Point{}, trip.Point{}, false
	}
	geometry := m.Alternatives[0].Geometry
	first := strings.TrimSuffix(strings.TrimPrefix(geometry[0].Selection, "LINESTRING("), ")")
	last := strings.TrimSuffix(strings.TrimPrefix(geometry[len(geometry)-1].Selection, "LINESTRING("), ")")
	start, _, _ := strings.Cut(first, ",")
	end := last[strings.LastIndex(last, ",")+1:]
	from, firstOK := coordinate(start)
	to, lastOK := coordinate(end)
	from.Name = m.Waypoint.Name
	return from, to, firstOK && lastOK
}

func coordinate(value string) (trip.Point, bool) {
	parts := strings.Fields(value)
	if len(parts) != 2 {
		return trip.Point{}, false
	}
	lon, lonErr := strconv.ParseFloat(parts[0], 64)
	lat, latErr := strconv.ParseFloat(parts[1], 64)
	return trip.Point{Lat: lat, Lon: lon}, lonErr == nil && latErr == nil &&
		lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}
