package dashboard

import (
	"context"
	"sync"
	"time"

	"github.com/samucap/orion2.0/internal/db"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// RefreshResult summarizes a manual dashboard snapshot refresh.
type RefreshResult struct {
	Status        string    `json:"status"`
	RefreshedAt   time.Time `json:"refreshedAt"`
	ActiveMarkets int       `json:"activeMarkets"`
	TrendingCount int       `json:"trendingCount"`
	TreemapCount  int       `json:"treemapCount"`
}

// Service maintains in-memory snapshots for the heaviest dashboard endpoints
// (/stats, /trending, /treemap) to avoid redundant DB work on every request.
//
// TODO: Convert this into a background service that refreshes on a fixed
// interval (e.g., 15s for /stats & /trending, 30s for /treemap) once running
// off free-tier compute limits. For now, snapshots populate lazily on first
// request and can be refreshed on demand via POST /api/dashboard/refresh.
type Service struct {
	mu          sync.RWMutex
	stats       *db.DashboardStats
	trending    []db.TrendingMarket
	treemap     []db.TreemapLeaf
	refreshedAt time.Time

	sf singleflight.Group

	queryStats    func(context.Context) (db.DashboardStats, error)
	queryTrending func(context.Context) ([]db.TrendingMarket, error)
	queryTreemap  func(context.Context) ([]db.TreemapLeaf, error)
}

// NewService creates a dashboard snapshot service backed by the DB queries.
func NewService() *Service {
	return &Service{
		queryStats:    db.QueryDashboardStats,
		queryTrending: db.QueryTrendingMarkets,
		queryTreemap:  db.QueryTreemap,
	}
}

// NewServiceWithQueries creates a dashboard service with custom query funcs (for testing).
func NewServiceWithQueries(
	queryStats func(context.Context) (db.DashboardStats, error),
	queryTrending func(context.Context) ([]db.TrendingMarket, error),
	queryTreemap func(context.Context) ([]db.TreemapLeaf, error),
) *Service {
	return &Service{
		queryStats:    queryStats,
		queryTrending: queryTrending,
		queryTreemap:  queryTreemap,
	}
}

// Stats returns the cached dashboard stats snapshot, loading it lazily if empty.
func (s *Service) Stats(ctx context.Context) (db.DashboardStats, error) {
	s.mu.RLock()
	if s.stats != nil {
		val := *s.stats
		s.mu.RUnlock()
		return val, nil
	}
	s.mu.RUnlock()

	v, err, _ := s.sf.Do("stats", func() (any, error) {
		res, err := s.queryStats(ctx)
		if err != nil {
			return db.DashboardStats{}, err
		}
		s.mu.Lock()
		cp := res
		s.stats = &cp
		s.refreshedAt = time.Now().UTC()
		s.mu.Unlock()
		return res, nil
	})
	if err != nil {
		return db.DashboardStats{}, err
	}
	return v.(db.DashboardStats), nil
}

// Trending returns the cached trending markets snapshot, loading it lazily if empty.
func (s *Service) Trending(ctx context.Context) ([]db.TrendingMarket, error) {
	s.mu.RLock()
	if s.trending != nil {
		val := s.trending
		s.mu.RUnlock()
		return val, nil
	}
	s.mu.RUnlock()

	v, err, _ := s.sf.Do("trending", func() (any, error) {
		res, err := s.queryTrending(ctx)
		if err != nil {
			return ([]db.TrendingMarket)(nil), err
		}
		s.mu.Lock()
		s.trending = res
		s.refreshedAt = time.Now().UTC()
		s.mu.Unlock()
		return res, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]db.TrendingMarket), nil
}

// Treemap returns the cached treemap snapshot, loading it lazily if empty.
func (s *Service) Treemap(ctx context.Context) ([]db.TreemapLeaf, error) {
	s.mu.RLock()
	if s.treemap != nil {
		val := s.treemap
		s.mu.RUnlock()
		return val, nil
	}
	s.mu.RUnlock()

	v, err, _ := s.sf.Do("treemap", func() (any, error) {
		res, err := s.queryTreemap(ctx)
		if err != nil {
			return ([]db.TreemapLeaf)(nil), err
		}
		s.mu.Lock()
		s.treemap = res
		s.refreshedAt = time.Now().UTC()
		s.mu.Unlock()
		return res, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]db.TreemapLeaf), nil
}

// Refresh recomputes stats, trending, and treemap snapshots concurrently and
// atomically swaps them into memory.
func (s *Service) Refresh(ctx context.Context) (RefreshResult, error) {
	v, err, _ := s.sf.Do("refresh", func() (any, error) {
		var (
			stats    db.DashboardStats
			trending []db.TrendingMarket
			treemap  []db.TreemapLeaf
		)

		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var err error
			stats, err = s.queryStats(gctx)
			return err
		})
		g.Go(func() error {
			var err error
			trending, err = s.queryTrending(gctx)
			return err
		})
		g.Go(func() error {
			var err error
			treemap, err = s.queryTreemap(gctx)
			return err
		})

		if err := g.Wait(); err != nil {
			return RefreshResult{}, err
		}

		now := time.Now().UTC()
		s.mu.Lock()
		cp := stats
		s.stats = &cp
		s.trending = trending
		s.treemap = treemap
		s.refreshedAt = now
		s.mu.Unlock()

		return RefreshResult{
			Status:        "refreshed",
			RefreshedAt:   now,
			ActiveMarkets: stats.ActiveMarkets,
			TrendingCount: len(trending),
			TreemapCount:  len(treemap),
		}, nil
	})
	if err != nil {
		return RefreshResult{}, err
	}
	return v.(RefreshResult), nil
}
