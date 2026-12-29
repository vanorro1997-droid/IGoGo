package trip

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"
	_ "time/tzdata" // IANA zones are also needed on Windows and minimal images.

	"github.com/vanorro1997-droid/IGoGo/internal/providers/transport"
	"github.com/vanorro1997-droid/IGoGo/internal/providers/weather"
)

const (
	radiusM       = 3000
	maxStations   = 3
	maxOptions    = 3
	searchWindow  = 6 * time.Hour
	sourceTimeout = 3 * time.Second
)

type Planner struct {
	Stations  transport.StationProvider
	Timetable transport.TimetableProvider
	Weather   weather.Provider
	Walking   WalkingProvider
	Routing   RoutingProvider
}

// Each end has one walk. Its direction is important for pedestrian routing.
type end struct {
	station *transport.Station
	point   Point
	walk    Walk
}

type connection struct{ from, to end }

// Plan works on a validated request. Never fabricate a missing walk or ride.
func (p Planner) Plan(ctx context.Context, req Request) ([]Option, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var options []Option
	var partial bool
	var err error
	if p.Routing != nil {
		options, err = p.Routing.Route(ctx, req)
	} else {
		options, partial, err = p.directOptions(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(options, func(a, b Option) int {
		if c := a.ArrivalAt.Compare(b.ArrivalAt); c != 0 {
			return c
		}
		return b.LeaveAt.Compare(a.LeaveAt)
	})
	options = options[:min(len(options), maxOptions)]
	parallel(len(options), func(i int) {
		o := &options[i]
		o.OptionID = strconv.Itoa(i + 1)
		o.Warnings = []string{}
		if partial {
			o.Warnings = append(o.Warnings, "partial_routes")
		}
		o.Weather = p.forecast(ctx, req.To, o.ArrivalAt)
		if o.Weather == nil {
			o.Warnings = append(o.Warnings, "weather_unavailable")
		}
	})
	return options, nil
}

func (p Planner) directOptions(ctx context.Context, req Request) ([]Option, bool, error) {
	if p.Stations == nil || p.Timetable == nil || p.Walking == nil {
		return nil, false, ErrUnavailable
	}
	loc, err := time.LoadLocation(req.Timezone)
	if err != nil {
		return nil, false, err
	}

	var sides [2][]end
	var failed [2]bool
	parallel(2, func(i int) {
		sides[i], failed[i] = p.candidates(ctx, req, i == 0)
	})
	partial := failed[0] || failed[1]
	var pairs []connection
	for _, from := range sides[0] {
		for _, to := range sides[1] {
			if from.station.Type == to.station.Type && from.station.ExternalID != to.station.ExternalID {
				pairs = append(pairs, connection{from, to})
			}
		}
	}

	// Merge in candidate order so provider latency cannot break ties.
	results := make([][]Option, len(pairs))
	missing := make([]bool, len(pairs))
	parallel(len(pairs), func(i int) {
		results[i], missing[i] = p.search(ctx, req, loc, pairs[i])
	})
	var options []Option
	for i, result := range results {
		options = append(options, result...)
		partial = partial || missing[i]
	}
	if len(options) == 0 {
		if partial || ctx.Err() != nil {
			return nil, false, ErrUnavailable
		}
		return nil, false, ErrNoRoute
	}
	return options, partial, nil
}

func (p Planner) candidates(ctx context.Context, req Request, origin bool) ([]end, bool) {
	point := req.To
	if origin {
		point = req.From
	}
	call, cancel := context.WithTimeout(ctx, sourceTimeout)
	result, _, err := p.Stations.SearchNearby(call, point.Lat, point.Lon, radiusM)
	cancel()
	if err != nil || result == nil || result.Error != "" {
		return nil, true
	}
	var ends []end
	partial := false
	seen := map[string]bool{}
	for _, s := range result.Stations {
		if s == nil || s.ExternalID == "" || math.Abs(s.Latitude) > 90 || math.Abs(s.Longitude) > 180 {
			partial = true
			continue
		}
		if seen[s.ExternalID] || (s.Type != transport.TransportTypeTrain && s.Type != transport.TransportTypeBus) ||
			(req.Transport != "" && string(s.Type) != req.Transport) {
			continue
		}
		pt := Point{Lat: s.Latitude, Lon: s.Longitude, StationID: s.ExternalID, Name: s.Name}
		if DistanceM(point, pt) <= radiusM {
			seen[s.ExternalID] = true
			ends = append(ends, end{station: s, point: pt})
		}
	}
	slices.SortStableFunc(ends, func(a, b end) int {
		return cmp.Compare(DistanceM(point, a.point), DistanceM(point, b.point))
	})
	ends = ends[:min(maxStations, len(ends))]
	failures := make([]error, len(ends))
	parallel(len(ends), func(i int) {
		from, to := point, ends[i].point
		if !origin {
			from, to = to, from
		}
		call, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		ends[i].walk, failures[i] = p.Walking.Walk(call, from, to)
	})
	valid := ends[:0]
	for i, e := range ends {
		if errors.Is(failures[i], ErrNoRoute) {
			continue
		}
		if failures[i] != nil || e.walk.DurationSec < 0 || e.walk.DistanceM < 0 || e.walk.Source == "" {
			partial = true
			continue
		}
		valid = append(valid, e)
	}
	return valid, partial
}

func (p Planner) search(ctx context.Context, req Request, loc *time.Location, pair connection) ([]Option, bool) {
	from, to := pair.from.station, pair.to.station
	lead := time.Duration(pair.from.walk.DurationSec+req.BoardingBufferSec) * time.Second
	earliest := req.EarliestDeparture.Add(lead).In(loc)
	until := earliest.Add(searchWindow)
	var options []Option
	partial := false
	// If necessary, query the next local service day, including on DST changes.
	dates := []time.Time{earliest}
	if earliest.YearDay() != until.YearDay() {
		dates = append(dates, until)
	}
	for _, date := range dates {
		if ctx.Err() != nil {
			return options, true
		}
		call, cancel := context.WithTimeout(ctx, sourceTimeout)
		result, meta, err := p.Timetable.SearchRoutes(call, from, to, date, earliest, req.Timezone)
		cancel()
		if err != nil || result == nil || result.Error != "" || meta == nil || meta.Source == "" {
			return options, true
		}
		for _, r := range result.Routes {
			if r == nil || r.ExternalID == "" || r.DepartureTime.IsZero() || !r.ArrivalTime.After(r.DepartureTime) ||
				(r.StartStation != nil && r.StartStation.ExternalID != from.ExternalID) ||
				(r.EndStation != nil && r.EndStation.ExternalID != to.ExternalID) {
				partial = true
				continue
			}
			if !r.IsAvailable || r.TransportType != from.Type || r.DepartureTime.Before(earliest) || r.DepartureTime.After(until) {
				continue
			}
			options = append(options, buildOption(req, pair, r, meta))
		}
		if len(options) > 0 {
			break
		}
	}
	return options, partial
}

func buildOption(req Request, pair connection, r *transport.Route, meta *transport.ResponseMetadata) Option {
	departure, arrival := r.DepartureTime.UTC(), r.ArrivalTime.UTC()
	atStation := departure.Add(-time.Duration(req.BoardingBufferSec) * time.Second)
	leave := atStation.Add(-time.Duration(pair.from.walk.DurationSec) * time.Second)
	first := walkSegment(req.From, pair.from.point, leave, pair.from.walk)
	ride := Segment{
		Type: string(r.TransportType), From: pair.from.point, To: pair.to.point,
		DepartureAt: departure, ArrivalAt: arrival, DurationSec: int(arrival.Sub(departure).Seconds()),
		RouteID: r.ExternalID, RouteNumber: r.RouteNumber,
		Source: meta.Source, IsReal: meta.IsReal, ReceivedAt: meta.Timestamp.UTC(),
	}
	last := walkSegment(pair.to.point, req.To, arrival, pair.to.walk)
	return Option{
		LeaveAt: leave, ArrivalAt: last.ArrivalAt, DurationSec: int(last.ArrivalAt.Sub(leave).Seconds()),
		WaitSec: req.BoardingBufferSec, Segments: []Segment{first, ride, last},
	}
}

func walkSegment(from, to Point, start time.Time, walk Walk) Segment {
	return Segment{
		Type: "walk", From: from, To: to, DepartureAt: start, ArrivalAt: start.Add(time.Duration(walk.DurationSec) * time.Second),
		DurationSec: walk.DurationSec, DistanceM: walk.DistanceM,
		Source: walk.Source, IsReal: walk.IsReal, ReceivedAt: walk.ReceivedAt.UTC(),
	}
}

func (p Planner) forecast(ctx context.Context, to Point, at time.Time) *Weather {
	if p.Weather == nil || ctx.Err() != nil {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	f, err := p.Weather.GetForecast(call, to.Lat, to.Lon, at)
	if err != nil || f == nil || f.Source == "" || f.Time.Sub(at).Abs() > time.Hour {
		return nil
	}
	return &Weather{Forecast: *f, Description: description(f.WeatherCode), IsReal: f.Source != "mock"}
}

// WMO weather interpretation codes from https://open-meteo.com/en/docs
func description(code int) string {
	switch code {
	case 0:
		return "Ясно"
	case 1:
		return "Малооблачно"
	case 2:
		return "Переменная облачность"
	case 3:
		return "Пасмурно"
	case 45, 48:
		return "Туман"
	case 51, 53, 55:
		return "Морось"
	case 56, 57:
		return "Переохлаждённая морось"
	case 61, 63, 65, 80, 81, 82:
		return "Дождь"
	case 66, 67:
		return "Ледяной дождь"
	case 71, 73, 75, 77, 85, 86:
		return "Снег"
	case 95, 97:
		return "Гроза"
	case 96, 99:
		return "Гроза с градом"
	default:
		return "Нет описания"
	}
}

// DistanceM returns the great-circle distance in metres, not a walking route.
func DistanceM(a, b Point) float64 {
	const rad = math.Pi / 180
	dLat := math.Sin((a.Lat - b.Lat) * rad / 2)
	dLon := math.Sin((a.Lon - b.Lon) * rad / 2)
	h := dLat*dLat + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*dLon*dLon
	return 2 * 6371000 * math.Asin(math.Sqrt(min(1, h)))
}

// Each call is bounded to three concurrent requests. Results use disjoint slots.
func parallel(n int, fn func(int)) {
	var wg sync.WaitGroup
	limit := make(chan struct{}, 3)
	for i := range n {
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			fn(i)
		})
	}
	wg.Wait()
}
