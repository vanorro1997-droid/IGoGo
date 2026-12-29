// Package walking provides walking times and distances for trip planning.
package walking

import (
	"context"
	"math"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

type Mock struct{}

func NewMock() *Mock { return &Mock{} }

func (*Mock) Walk(ctx context.Context, from, to trip.Point) (trip.Walk, error) {
	if err := ctx.Err(); err != nil {
		return trip.Walk{}, err
	}
	// Approximate street detours in demo mode only. No path is verified.
	const detourFactor, metersPerSecond = 1.25, 1.3
	meters := trip.DistanceM(from, to) * detourFactor
	return trip.Walk{
		DistanceM:   int(math.Ceil(meters)),
		DurationSec: int(math.Ceil(meters / metersPerSecond)),
		Source:      "mock",
		ReceivedAt:  time.Now().UTC(),
	}, nil
}
