package walking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

type Yandex struct {
	key    string
	client *http.Client
}

func NewYandex(key string) *Yandex {
	return &Yandex{
		key: strings.TrimSpace(key),
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func coordinates(p trip.Point) string {
	return strconv.FormatFloat(p.Lat, 'f', -1, 64) + "," + strconv.FormatFloat(p.Lon, 'f', -1, 64)
}

func (y *Yandex) Walk(ctx context.Context, from, to trip.Point) (trip.Walk, error) {
	if err := ctx.Err(); err != nil {
		return trip.Walk{}, err
	}
	if from.Lat == to.Lat && from.Lon == to.Lon {
		return trip.Walk{Source: "same-point", IsReal: true, ReceivedAt: time.Now().UTC()}, nil
	}
	if y.key == "" {
		return trip.Walk{}, trip.ErrUnavailable
	}
	q := url.Values{
		"waypoints": {coordinates(from) + "|" + coordinates(to)},
		"mode":      {"walking"},
		"apikey":    {y.key},
	}
	const endpoint = "https://api.routing.yandex.net/v2/route"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return trip.Walk{}, trip.ErrUnavailable
	}
	resp, err := y.client.Do(req)
	if err != nil {
		// net/http errors can contain the complete URL, including the key.
		if ctx.Err() != nil {
			return trip.Walk{}, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return trip.Walk{}, context.DeadlineExceeded
		}
		return trip.Walk{}, trip.ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return trip.Walk{}, fmt.Errorf("yandex routing HTTP %d: %w", resp.StatusCode, trip.ErrUnavailable)
	}
	const maxBytes = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(body) > maxBytes {
		return trip.Walk{}, trip.ErrUnavailable
	}
	return parseRoute(body)
}

func parseRoute(body []byte) (trip.Walk, error) {
	var response struct {
		Errors []string
		Route  struct {
			Legs []struct {
				Status string
				Steps  []struct {
					Mode     string
					Length   *float64
					Duration *float64
				}
			}
		}
	}
	// Exactly two waypoints were requested, so expect a single leg.
	if json.Unmarshal(body, &response) != nil || len(response.Errors) > 0 || len(response.Route.Legs) != 1 {
		return trip.Walk{}, trip.ErrUnavailable
	}
	leg := response.Route.Legs[0]
	if leg.Status == "FAIL" {
		return trip.Walk{}, trip.ErrNoRoute
	}
	if leg.Status != "OK" || len(leg.Steps) == 0 {
		return trip.Walk{}, trip.ErrUnavailable
	}
	var meters, seconds float64
	for _, step := range leg.Steps {
		if step.Mode != "walking" || step.Length == nil || step.Duration == nil ||
			*step.Length < 0 || *step.Duration < 0 {
			return trip.Walk{}, trip.ErrUnavailable
		}
		meters += *step.Length
		seconds += *step.Duration
	}
	if meters <= 0 || seconds <= 0 || meters > math.MaxInt32 || seconds > math.MaxInt32 {
		return trip.Walk{}, trip.ErrUnavailable
	}
	// Round up once, after summing, so the boarding calculation never loses time.
	return trip.Walk{
		DistanceM:   int(math.Ceil(meters)),
		DurationSec: int(math.Ceil(seconds)),
		Source:      "yandex-routing",
		IsReal:      true,
		ReceivedAt:  time.Now().UTC(),
	}, nil
}
