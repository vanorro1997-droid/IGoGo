package walking

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestMock(t *testing.T) {
	// 0.001° along the equator is about 111.195 m before the detour.
	walk, err := NewMock().Walk(t.Context(), trip.Point{}, trip.Point{Lon: 0.001})
	if err != nil || walk.DistanceM != 139 || walk.DurationSec != 107 ||
		walk.IsReal || walk.Source != "mock" || walk.ReceivedAt.IsZero() {
		t.Fatalf("walk = %+v, error = %v", walk, err)
	}
}

func TestCoincidentAndCanceled(t *testing.T) {
	y := NewYandex("test")
	y.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected external call")
		return nil, nil
	})
	for _, provider := range []trip.WalkingProvider{NewMock(), y} {
		walk, err := provider.Walk(t.Context(), trip.Point{}, trip.Point{StationID: "station"})
		if err != nil || walk.DurationSec != 0 || walk.DistanceM != 0 || walk.Source == "" {
			t.Fatalf("%T returned %+v, error = %v", provider, walk, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := provider.Walk(ctx, trip.Point{}, trip.Point{Lat: 1}); !errors.Is(err, context.Canceled) {
			t.Fatalf("%T ignored cancellation: %v", provider, err)
		}
	}
}

func TestYandexRoute(t *testing.T) {
	y := NewYandex("test&key")
	y.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "api.routing.yandex.net" ||
			r.URL.Path != "/v2/route" || q.Get("waypoints") != "55.76,37.61|55.761,37.612" ||
			q.Get("mode") != "walking" || q.Get("apikey") != y.key {
			t.Fatal("incorrect routing request")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("request must have a deadline")
		}
		return response(200, `{"route":{"legs":[{"status":"OK","steps":[
			{"mode":"walking","duration":55.2,"length":80.1},
			{"mode":"walking","duration":74.1,"length":111.4}
		]}]}}`), nil
	})
	walk, err := y.Walk(t.Context(), trip.Point{Lat: 55.76, Lon: 37.61}, trip.Point{Lat: 55.761, Lon: 37.612})
	if err != nil || walk.DistanceM != 192 || walk.DurationSec != 130 ||
		!walk.IsReal || walk.Source != "yandex-routing" || walk.ReceivedAt.IsZero() {
		t.Fatalf("walk = %+v, error = %v", walk, err)
	}
}

func TestYandexErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unreachable", 200, `{"route":{"legs":[{"status":"FAIL"}]}}`, trip.ErrNoRoute},
		{"empty", 200, `{"route":{"legs":[]}}`, trip.ErrUnavailable},
		{"truncated", 200, `{"route":`, trip.ErrUnavailable},
		{"missing steps", 200, `{"route":{"legs":[{"status":"OK"}]}}`, trip.ErrUnavailable},
		{"missing duration", 200, `{"route":{"legs":[{"status":"OK","steps":[{"mode":"walking","length":1}]}]}}`, trip.ErrUnavailable},
		{"driving", 200, `{"route":{"legs":[{"status":"OK","steps":[{"mode":"driving","length":2,"duration":1}]}]}}`, trip.ErrUnavailable},
		{"negative", 200, `{"route":{"legs":[{"status":"OK","steps":[{"mode":"walking","length":-2,"duration":1}]}]}}`, trip.ErrUnavailable},
		{"provider error", 200, `{"errors":["private-value"]}`, trip.ErrUnavailable},
		{"rate limit", 429, "private-value", trip.ErrUnavailable},
		{"redirect", 302, "", trip.ErrUnavailable},
		{"network", 0, "", trip.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			y := NewYandex("private-value")
			calls := 0
			y.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					t.Fatal("unexpected retry or redirect")
				}
				if tc.status == 0 {
					return nil, errors.New(r.URL.String())
				}
				resp := response(tc.status, tc.body)
				if tc.status == 302 {
					resp.Header = http.Header{"Location": {"https://example.invalid/"}}
				}
				return resp, nil
			})
			_, err := y.Walk(t.Context(), trip.Point{}, trip.Point{Lon: 1})
			if calls != 1 || !errors.Is(err, tc.want) || strings.Contains(err.Error(), y.key) {
				t.Fatalf("wrong error or leaked URL: %v", err)
			}
		})
	}
}
