package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/apicache"
)

type OpenMeteo struct {
	Cache   apicache.Store
	client  *http.Client
	baseURL string
}

func NewOpenMeteo() *OpenMeteo {
	return &OpenMeteo{
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				// Эта строка заставляет Go читать HTTP_PROXY и HTTPS_PROXY из окружения (.env)
				Proxy: http.ProxyFromEnvironment,
			},
		},
		baseURL: "https://api.open-meteo.com/v1/forecast",
	}
}

type openMeteoResponse struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone"`
	Hourly    struct {
		Time          []string   `json:"time"`
		Temperature2m []*float64 `json:"temperature_2m"`
		Precipitation []*float64 `json:"precipitation"`
		WeatherCode   []*int     `json:"weathercode"`
		WindSpeed10m  []*float64 `json:"windspeed_10m"`
	} `json:"hourly"`
}

func (o *OpenMeteo) GetForecast(
	ctx context.Context,
	lat float64,
	lon float64,
	arrivalTime time.Time,
) (*Forecast, error) {
	q := url.Values{}

	q.Set("latitude", strconv.FormatFloat(lat, 'f', 6, 64))
	q.Set("longitude", strconv.FormatFloat(lon, 'f', 6, 64))
	q.Set("hourly", "temperature_2m,precipitation,weathercode,windspeed_10m")
	q.Set("forecast_days", "3")
	q.Set("timezone", "UTC")

	reqURL := o.baseURL + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("open-meteo new request: %w", err)
	}

	req.Header.Set("Accept", "application/json")

	resp, err := apicache.Fetch(o.client, o.Cache, req, nil, apicache.Policy{
		Provider: "open-meteo", Expires: time.Now().Add(30 * time.Minute), MaxBytes: 5 << 20,
		Valid: func(body []byte) bool {
			var data openMeteoResponse
			return json.Unmarshal(body, &data) == nil && data.complete()
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open-meteo request failed: %w", err)
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("open-meteo returned status %d", resp.Status)
	}

	var raw openMeteoResponse
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return nil, fmt.Errorf("open-meteo decode json: %w", err)
	}

	if len(raw.Hourly.Time) == 0 {
		return nil, ErrForecastUnavailable
	}

	if !raw.complete() {
		return nil, fmt.Errorf("open-meteo response arrays are inconsistent")
	}

	times, err := parseTimes(raw.Hourly.Time)
	if err != nil {
		return nil, err
	}

	target := arrivalTime.UTC()

	// Если запрошенное время сильно вне доступного горизонта прогноза,
	// возвращаем ErrForecastUnavailable.
	if target.Before(times[0].Add(-1*time.Hour)) ||
		target.After(times[len(times)-1].Add(1*time.Hour)) {
		return nil, ErrForecastUnavailable
	}

	idx := closestIndex(times, target)
	if idx < 0 || idx >= len(times) || times[idx].Sub(target).Abs() > time.Hour ||
		raw.Hourly.Temperature2m[idx] == nil || raw.Hourly.Precipitation[idx] == nil ||
		raw.Hourly.WeatherCode[idx] == nil || raw.Hourly.WindSpeed10m[idx] == nil {
		return nil, ErrForecastUnavailable
	}

	return &Forecast{
		Latitude:        lat,
		Longitude:       lon,
		Time:            times[idx],
		TemperatureC:    *raw.Hourly.Temperature2m[idx],
		PrecipitationMm: *raw.Hourly.Precipitation[idx],
		WeatherCode:     *raw.Hourly.WeatherCode[idx],
		WindSpeedKmh:    *raw.Hourly.WindSpeed10m[idx],
		Source:          "open-meteo",
		ReceivedAt:      resp.ReceivedAt,
	}, nil
}

func (r openMeteoResponse) complete() bool {
	n := len(r.Hourly.Time)
	return n > 0 && len(r.Hourly.Temperature2m) == n && len(r.Hourly.Precipitation) == n &&
		len(r.Hourly.WeatherCode) == n && len(r.Hourly.WindSpeed10m) == n
}

func parseTimes(values []string) ([]time.Time, error) {
	times := make([]time.Time, 0, len(values))

	for _, v := range values {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			t, err = time.Parse("2006-01-02T15:04", v)
			if err != nil {
				return nil, fmt.Errorf("open-meteo invalid time %q: %w", v, err)
			}
		}

		times = append(times, t.UTC())
	}

	return times, nil
}

func closestIndex(times []time.Time, target time.Time) int {
	best := -1
	var bestDiff time.Duration

	for i, t := range times {
		diff := t.Sub(target)
		if diff < 0 {
			diff = -diff
		}

		if best == -1 || diff < bestDiff {
			best = i
			bestDiff = diff
		}
	}

	return best
}
