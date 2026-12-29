package weather

import (
	"context"
	"time"
)

type MockProvider struct{}

func NewMockProvider() Provider { return &MockProvider{} }

func (m *MockProvider) GetForecast(
	ctx context.Context,
	lat float64,
	lon float64,
	arrivalTime time.Time,
) (*Forecast, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return &Forecast{
		Latitude:        lat,
		Longitude:       lon,
		Time:            arrivalTime.UTC(),
		TemperatureC:    15.5,
		PrecipitationMm: 0.0,
		WeatherCode:     0,
		WindSpeedKmh:    3.2,
		Source:          "mock",
		ReceivedAt:      time.Now().UTC(),
	}, nil
}
