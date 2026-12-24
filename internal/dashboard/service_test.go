package dashboard_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samucap/orion2.0/internal/dashboard"
	"github.com/samucap/orion2.0/internal/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceLazyLoadAndManualRefresh(t *testing.T) {
	var statsCalls, trendingCalls, treemapCalls atomic.Int32

	svc := dashboard.NewServiceWithQueries(
		func(ctx context.Context) (db.DashboardStats, error) {
			n := int(statsCalls.Add(1))
			return db.DashboardStats{ActiveMarkets: n * 100}, nil
		},
		func(ctx context.Context) ([]db.TrendingMarket, error) {
			n := int(trendingCalls.Add(1))
			return []db.TrendingMarket{{ID: "m1", Volume24h: float64(n * 1000)}}, nil
		},
		func(ctx context.Context) ([]db.TreemapLeaf, error) {
			n := int(treemapCalls.Add(1))
			return []db.TreemapLeaf{{Category: "Crypto", Size: float64(n * 500)}}, nil
		},
	)

	ctx := context.Background()

	// First call populates lazily; second call serves from snapshot.
	s1, err := svc.Stats(ctx)
	require.NoError(t, err)
	assert.Equal(t, 100, s1.ActiveMarkets)

	s2, err := svc.Stats(ctx)
	require.NoError(t, err)
	assert.Equal(t, 100, s2.ActiveMarkets)
	assert.Equal(t, int32(1), statsCalls.Load())

	// Manual refresh recomputes all 3 snapshots.
	res, err := svc.Refresh(ctx)
	require.NoError(t, err)
	assert.Equal(t, "refreshed", res.Status)
	assert.Equal(t, 200, res.ActiveMarkets)
	assert.Equal(t, 1, res.TrendingCount)
	assert.Equal(t, 1, res.TreemapCount)

	// Subsequent reads serve refreshed values without hitting DB again.
	s3, err := svc.Stats(ctx)
	require.NoError(t, err)
	assert.Equal(t, 200, s3.ActiveMarkets)
	assert.Equal(t, int32(2), statsCalls.Load())

	tr, err := svc.Trending(ctx)
	require.NoError(t, err)
	require.Len(t, tr, 1)
	assert.Equal(t, 1000.0, tr[0].Volume24h)
	assert.Equal(t, int32(1), trendingCalls.Load())

	tm, err := svc.Treemap(ctx)
	require.NoError(t, err)
	require.Len(t, tm, 1)
	assert.Equal(t, 500.0, tm[0].Size)
	assert.Equal(t, int32(1), treemapCalls.Load())
}

func TestServiceSingleflightDeduplicatesColdStart(t *testing.T) {
	var calls atomic.Int32

	svc := dashboard.NewServiceWithQueries(
		func(ctx context.Context) (db.DashboardStats, error) {
			calls.Add(1)
			time.Sleep(25 * time.Millisecond)
			return db.DashboardStats{ActiveMarkets: 42}, nil
		},
		nil,
		nil,
	)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := svc.Stats(context.Background())
			assert.NoError(t, err)
			assert.Equal(t, 42, st.ActiveMarkets)
		}()
	}
	wg.Wait()

	assert.Equal(t, int32(1), calls.Load())
}
