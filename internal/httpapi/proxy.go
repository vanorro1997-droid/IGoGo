package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/apicache"
	"github.com/vanorro1997-droid/IGoGo/internal/storage"
)

const (
	twoGISItemsURL = "https://catalog.api.2gis.com/3.0/items"
	twoGISKeyEnv   = "TWOGIS_API_KEY"

	weatherAPIURL    = "https://api.weatherapi.com/v1/current.json"
	weatherAPIKeyEnv = "WEATHERAPI_KEY"
	weatherAPILang   = "ru"

	maxResponseSize = 5 << 20 // 5 MB
)

var twoGISClient = &http.Client{Timeout: 10 * time.Second}
var weatherClient = &http.Client{Timeout: 10 * time.Second}

// apiServer связывает HTTP-хендлеры с хранилищем (пользователи и история запросов).
type apiServer struct {
	store              *storage.Store
	twoGISCacheEnabled bool
}

func (s *apiServer) twoGISSearchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	key := strings.TrimSpace(os.Getenv(twoGISKeyEnv))
	if key == "" {
		log.Printf("2GIS: API key is not configured (set %s)", twoGISKeyEnv)
		writeJSONError(w, http.StatusInternalServerError, "2GIS API key is not configured")
		return
	}

	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, `query parameter "q" is required`)
		return
	}

	// 2GIS requires a georestriction for text search.
	if query.Get("location") == "" && query.Get("region_id") == "" && query.Get("city_id") == "" {
		writeJSONError(w, http.StatusBadRequest, `one of "location", "region_id" or "city_id" is required`)
		return
	}

	// Only forward known parameters, so the client cannot override the key.
	params := url.Values{}
	params.Set("q", q)
	for _, name := range []string{
		"location", "region_id", "city_id", "type", "fields",
		"sort", "page", "page_size", "radius", "locale",
	} {
		if v := strings.TrimSpace(query.Get(name)); v != "" {
			params.Set(name, v)
		}
	}
	params.Set("key", key)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, twoGISItemsURL+"?"+params.Encode(), nil)
	if err != nil {
		log.Printf("2GIS: failed to build request: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to build 2GIS request")
		return
	}

	var cache apicache.Store
	if s.twoGISCacheEnabled && s.store != nil {
		cache = s.store
	}
	resp, err := apicache.Fetch(twoGISClient, cache, req, nil, apicache.Policy{
		Provider: "2gis", Expires: time.Now().Add(24 * time.Hour), MaxBytes: maxResponseSize,
		Valid: func(body []byte) bool { return twoGISMetaCode(body) == http.StatusOK },
	})
	if err != nil {
		log.Printf("2GIS: upstream request failed")
		writeJSONError(w, http.StatusBadGateway, "2GIS API is unavailable")
		return
	}

	// 2GIS may return HTTP 200 with an error code inside meta.code.
	status := resp.Status
	body := resp.Body
	if code := twoGISMetaCode(body); code >= 400 && code < 600 {
		status = code
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		log.Printf("2GIS: failed to write response: %v", err)
	}

	// Сохраняем результат поиска в search_run / place / search_result.
	if status >= 200 && status < 300 {
		user, ok := userFromContext(r.Context())
		if ok {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.store.SaveSearchRun(ctx, user.ID, query, body); err != nil {
				log.Printf("2GIS: failed to save search history: %v", err)
			}
		}
	}
}

func twoGISMetaCode(body []byte) int {
	var response struct {
		Meta struct {
			Code int `json:"code"`
		} `json:"meta"`
	}
	if json.Unmarshal(body, &response) != nil {
		return 0
	}
	return response.Meta.Code
}

// weatherLocation converts the client's "longitude,latitude" (the same format
// used by /api/2gis/search) to WeatherAPI's "latitude,longitude". Non-numeric
// values such as city names are passed through unchanged.
func weatherLocation(location string) string {
	parts := strings.Split(location, ",")
	if len(parts) != 2 {
		return location
	}
	lon, lonErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lat, latErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if lonErr != nil || latErr != nil {
		return location
	}
	return fmt.Sprintf("%g,%g", lat, lon)
}

// weatherHandler returns current weather at the given location via WeatherAPI.
// The API key is read from the environment and never exposed to the client.
//
// Example (client sends longitude,latitude):
//
//	GET /api/weather?location=37.630866,55.752256
func (s *apiServer) weatherHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	key := strings.TrimSpace(os.Getenv(weatherAPIKeyEnv))
	if key == "" {
		log.Printf("weather: API key is not configured (set %s)", weatherAPIKeyEnv)
		writeJSONError(w, http.StatusInternalServerError, "weather API key is not configured")
		return
	}

	query := r.URL.Query()
	location := strings.TrimSpace(query.Get("location"))
	if location == "" {
		writeJSONError(w, http.StatusBadRequest, `query parameter "location" is required`)
		return
	}

	// Only forward known parameters, so the client cannot override the key.
	params := url.Values{}
	params.Set("q", weatherLocation(location))
	params.Set("lang", weatherAPILang)
	params.Set("aqi", "no")
	params.Set("key", key)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, weatherAPIURL+"?"+params.Encode(), nil)
	if err != nil {
		log.Printf("weather: failed to build request: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to build weather request")
		return
	}

	var cache apicache.Store
	if s.store != nil {
		cache = s.store
	}
	resp, err := apicache.Fetch(weatherClient, cache, req, nil, apicache.Policy{
		Provider: "weatherapi", Expires: time.Now().Add(10 * time.Minute), MaxBytes: maxResponseSize,
		Valid: func(body []byte) bool {
			var data struct {
				Current map[string]json.RawMessage `json:"current"`
				Error   json.RawMessage            `json:"error"`
			}
			return json.Unmarshal(body, &data) == nil && len(data.Current) > 0 && data.Error == nil
		},
	})
	if err != nil {
		log.Printf("weather: upstream request failed")
		writeJSONError(w, http.StatusBadGateway, "weather API is unavailable")
		return
	}
	body := resp.Body

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.Status)
	if _, err := w.Write(body); err != nil {
		log.Printf("weather: failed to write response: %v", err)
	}

	// Сохраняем город и текущую погоду в city / weather_current.
	if resp.Status >= 200 && resp.Status < 300 {
		_, ok := userFromContext(r.Context())
		if ok {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.store.SaveWeather(ctx, body); err != nil {
				log.Printf("weather: failed to save history: %v", err)
			}
		}
	}
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
