package trip

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/providers/transport"
	"github.com/vanorro1997-droid/IGoGo/internal/providers/weather"
)

type testWalk struct{ err error }

func (w testWalk) Walk(ctx context.Context, from, to Point) (Walk, error) {
	if _, ok := ctx.Deadline(); !ok {
		return Walk{}, errors.New("missing walk deadline")
	}
	seconds := 120
	if from.StationID != "" {
		seconds = 300
	}
	return Walk{DurationSec: seconds, DistanceM: seconds, Source: "mock", ReceivedAt: time.Now()}, w.err
}

type timetable struct {
	transport.MockTimetableProvider
	search func(from string, localDate, earliest time.Time) ([]*transport.Route, error)
}

func (tt timetable) SearchRoutes(ctx context.Context, from, to *transport.Station, date, earliest time.Time, zone string) (*transport.RoutesSearchResult, *transport.ResponseMetadata, error) {
	if _, ok := ctx.Deadline(); !ok || date.Location().String() != zone {
		return nil, nil, errors.New("missing deadline or timezone")
	}
	routes, err := tt.search(from.ExternalID, date, earliest)
	return &transport.RoutesSearchResult{Routes: routes}, &transport.ResponseMetadata{Source: "mock", Timestamp: time.Now()}, err
}

func train(id string, at time.Time, minutes int) *transport.Route {
	return &transport.Route{
		ExternalID: id, IsAvailable: true, TransportType: transport.TransportTypeTrain,
		DepartureTime: at, ArrivalTime: at.Add(time.Duration(minutes) * time.Minute),
	}
}

func setupPlan() (Planner, Request) {
	return Planner{
		Stations: transport.NewMockStationProvider(), Timetable: transport.NewMockTimetableProvider(),
		Weather: weather.NewMockProvider(), Walking: testWalk{},
	}, Request{
		From: Point{Lat: 55.755, Lon: 37.617}, To: Point{Lat: 55.801, Lon: 37.523},
		EarliestDeparture: time.Date(2028, 1, 1, 10, 0, 0, 0, time.UTC),
		Timezone:          "Europe/Moscow", BoardingBufferSec: 180,
	}
}

func TestFeasibleOptionsAndArrivalForecast(t *testing.T) {
	p, req := setupPlan()
	p.Timetable = &timetable{search: func(from string, date, earliest time.Time) ([]*transport.Route, error) {
		cancelled := train("cancelled", earliest, 1)
		cancelled.IsAvailable = false
		return []*transport.Route{
			train("too early", earliest.Add(-time.Second), 1), cancelled,
			train("slow", earliest, 60), train("exact", earliest, 20),
			train("later", earliest.Add(time.Minute), 20), train("express", earliest.Add(time.Minute), 10),
			train("outside window", earliest.Add(7*time.Hour), 5),
		}, nil
	}}
	options, err := p.Plan(t.Context(), req)
	if err != nil || len(options) != 3 {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
	for i, id := range []string{"express", "exact", "later"} {
		o := options[i]
		if len(o.Segments) != 3 || o.Segments[1].RouteID != id || len(o.Warnings) != 0 {
			t.Fatalf("option %d = %+v", i, o)
		}
		if o.Weather == nil || !o.Weather.Time.Equal(o.ArrivalAt) || o.Weather.Latitude != req.To.Lat ||
			o.Weather.Longitude != req.To.Lon || o.Weather.IsReal || o.Weather.Description != "Ясно" {
			t.Fatalf("weather = %+v", o.Weather)
		}
	}
	o := options[1]
	first, ride, last := o.Segments[0], o.Segments[1], o.Segments[2]
	if o.OptionID != "2" || o.LeaveAt != req.EarliestDeparture || o.WaitSec != 180 || o.DurationSec != 1800 ||
		first.From != req.From || first.To != ride.From || ride.To != last.From || last.To != req.To ||
		first.DepartureAt != o.LeaveAt || first.ArrivalAt.Add(3*time.Minute) != ride.DepartureAt ||
		ride.ArrivalAt != last.DepartureAt || last.ArrivalAt != o.ArrivalAt || ride.From.StationID == "" {
		t.Fatalf("inconsistent timeline = %+v", o)
	}
}

func TestBusWithUnavailableWeather(t *testing.T) {
	p, req := setupPlan()
	req.From = Point{Lat: 55.70, Lon: 37.60}
	req.To = Point{Lat: 55.75, Lon: 37.70}
	req.Transport = "bus"
	p.Weather = unavailableWeather{}
	options, err := p.Plan(t.Context(), req)
	if err != nil || len(options) != 1 || options[0].Segments[1].Type != "bus" ||
		options[0].Weather != nil || !slices.Equal(options[0].Warnings, []string{"weather_unavailable"}) {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
	req.Transport = "train"
	if _, err := p.Plan(t.Context(), req); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("expected no train, got %v", err)
	}
}

type unavailableWeather struct{}

func (unavailableWeather) GetForecast(context.Context, float64, float64, time.Time) (*weather.Forecast, error) {
	return nil, weather.ErrForecastUnavailable
}

func TestMidnightUsesLocalCalendar(t *testing.T) {
	p, req := setupPlan()
	// 23:50 Moscow. The next local calendar day starts before midnight UTC.
	req.EarliestDeparture = time.Date(2028, 12, 31, 20, 50, 0, 0, time.UTC)
	p.Timetable = &timetable{search: func(_ string, date, earliest time.Time) ([]*transport.Route, error) {
		if date.Format(time.DateOnly) != "2029-01-01" {
			return nil, nil
		}
		return []*transport.Route{train("night", earliest.Add(10*time.Minute), 15)}, nil
	}}
	options, err := p.Plan(t.Context(), req)
	if err != nil || len(options) != 1 || options[0].LeaveAt != req.EarliestDeparture.Add(10*time.Minute) ||
		options[0].ArrivalAt != req.EarliestDeparture.Add(35*time.Minute) {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
}

type alternateStation struct{ *transport.MockStationProvider }

func (s alternateStation) SearchNearby(ctx context.Context, lat, lon float64, radius int) (*transport.StationSearchResult, *transport.ResponseMetadata, error) {
	result, meta, err := s.MockStationProvider.SearchNearby(ctx, lat, lon, radius)
	if lat < 55.78 {
		result.Stations = append(result.Stations, &transport.Station{
			ExternalID: "alternate", Latitude: lat + 0.01, Longitude: lon, Type: transport.TransportTypeTrain,
		})
	}
	return result, meta, err
}

func TestAlternativeStationWhenNearestTimetableTimesOut(t *testing.T) {
	p, req := setupPlan()
	p.Stations = alternateStation{transport.NewMockStationProvider()}
	p.Timetable = &timetable{search: func(from string, date, earliest time.Time) ([]*transport.Route, error) {
		if from != "alternate" {
			return nil, context.DeadlineExceeded
		}
		return []*transport.Route{train("backup", earliest, 15)}, nil
	}}
	options, err := p.Plan(t.Context(), req)
	if err != nil || len(options) != 1 || options[0].Segments[1].From.StationID != "alternate" ||
		!slices.Equal(options[0].Warnings, []string{"partial_routes"}) {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
}

func TestNoRouteVersusSourceFailure(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		walkErr, scheduleErr, want error
	}{
		{"unreachable", ErrNoRoute, nil, ErrNoRoute},
		{"walk failed", context.DeadlineExceeded, nil, ErrUnavailable},
		{"empty schedule", nil, nil, ErrNoRoute},
		{"schedule failed", nil, context.DeadlineExceeded, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, req := setupPlan()
			p.Walking = testWalk{tc.walkErr}
			p.Timetable = &timetable{search: func(string, time.Time, time.Time) ([]*transport.Route, error) {
				return nil, tc.scheduleErr
			}}
			if options, err := p.Plan(t.Context(), req); !errors.Is(err, tc.want) || len(options) != 0 {
				t.Fatalf("options = %+v, error = %v", options, err)
			}
		})
	}
}

func TestWeatherDescription(t *testing.T) {
	for code, want := range map[int]string{
		0: "Ясно", 1: "Малооблачно", 2: "Переменная облачность", 3: "Пасмурно",
		48: "Туман", 53: "Морось", 57: "Переохлаждённая морось", 63: "Дождь",
		67: "Ледяной дождь", 73: "Снег", 97: "Гроза", 99: "Гроза с градом", -1: "Нет описания",
	} {
		if got := description(code); got != want {
			t.Errorf("code %d: got %q, want %q", code, got, want)
		}
	}
}
