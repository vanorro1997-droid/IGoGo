package routing

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

func TestTwoGISRouteWithTransfer(t *testing.T) {
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request routeRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if r.Method != http.MethodPost || r.URL.Query().Get("key") != "test-key" ||
			request.StartTime != start.Unix() || !request.EnableSchedule ||
			!slices.Contains(request.Transport, "metro") || request.Source.Point.Lat != 55.7 {
			t.Errorf("unexpected routing request: %+v", request)
		}
		_, _ = w.Write([]byte(`[{"route_id":"test","movements":[
			{"type":"walkway","moving_duration":60,"alternatives":[{"geometry":[{"selection":"LINESTRING(37.6 55.7, 37.61 55.71)"}]}]},
			{"type":"passage","moving_duration":240,"waiting_duration":30,"waypoint":{"name":"Первая","subtype":"bus"},"routes":[{"names":["15"]}],"alternatives":[{"geometry":[{"selection":"LINESTRING(37.61 55.71, 37.62 55.72)"}]}]},
			{"type":"crossing","moving_duration":120,"waypoint":{"name":"Пересадка","subtype":"pedestrian"},"alternatives":[{"geometry":[{"selection":"LINESTRING(37.62 55.72, 37.63 55.73)"}]}]},
			{"type":"passage","moving_duration":300,"waiting_duration":90,"waypoint":{"name":"Станция","subtype":"metro"},"metro":{"line_name":"Линия"},"alternatives":[{"geometry":[{"selection":"LINESTRING(37.63 55.73, 37.64 55.74)"}]}]},
			{"type":"walkway","moving_duration":60,"waypoint":{"name":"Выход"},"alternatives":[{"geometry":[{"selection":"LINESTRING(37.64 55.74, 37.65 55.75)"}]}]},
			{"type":"walkway","moving_duration":0,"waiting_duration":0}
		]}]`))
	}))
	defer server.Close()

	provider := NewTwoGIS("test-key")
	provider.endpoint = server.URL
	request := trip.Request{
		From: trip.Point{Lat: 55.7, Lon: 37.6}, To: trip.Point{Lat: 55.75, Lon: 37.65},
		EarliestDeparture: start,
	}
	options, err := provider.Route(t.Context(), request)
	if err != nil || len(options) != 1 {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
	option := options[0]
	if option.WaitSec != 120 || option.DurationSec != 900 || !option.ArrivalAt.Equal(start.Add(15*time.Minute)) {
		t.Fatalf("unexpected timing: %+v", option)
	}
	wantKinds := []string{"walk", "wait", "bus", "walk", "wait", "metro", "walk"}
	kinds := make([]string, 0, len(option.Segments))
	for _, step := range option.Segments {
		if !step.IsReal || step.Source != "2gis" {
			t.Errorf("unexpected source: %+v", step)
		}
		kinds = append(kinds, step.Type)
	}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("segments = %v, want %v", kinds, wantKinds)
	}
	if option.Segments[2].RouteNumber != "15" || option.Segments[2].TransportSubtype != "bus" ||
		option.Segments[5].RouteNumber != "Линия" || option.Segments[5].TransportSubtype != "metro" ||
		option.Segments[6].To != request.To {
		t.Fatalf("unexpected routes or destination: %+v", option.Segments)
	}
}
