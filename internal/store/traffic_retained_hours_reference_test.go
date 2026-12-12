package store

import (
	"context"
	"errors"
	"time"
)

func (s *Store) previousRetainedTrafficHistoryRange(ctx context.Context, nodeID string, start, end time.Time, bucketSeconds int, includeHidden bool) ([]TrafficHistoryPoint, error) {
	args, err := historyQueryArgs(nodeID, start, end, bucketSeconds, includeHidden)
	if err != nil {
		return nil, err
	}
	// Retention moves counters into rollups atomically. Both scans must see one
	// snapshot so a concurrent retention commit cannot lose or count them twice.
	read, err := s.historyQueryDB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer read.Rollback()
	deltas := make(map[int64]trafficSample)
	if err := accumulateTrafficCounters(ctx, read, trafficHistoryRangeQuery, args, bucketSeconds, deltas); errors.Is(err, errTrafficCounterOrder) {
		// Nothing has been returned. Discard only the bounded partial buckets
		// and rescan the same snapshot in exact legacy order.
		deltas = make(map[int64]trafficSample)
		if err := accumulateTrafficCounters(ctx, read, trafficHistoryLegacyOrderQuery, args, bucketSeconds, deltas); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := accumulateTrafficRollups(ctx, read, args, bucketSeconds, deltas); err != nil {
		return nil, err
	}
	if err := read.Commit(); err != nil {
		return nil, err
	}
	return trafficHistoryPoints(deltas), nil
}
