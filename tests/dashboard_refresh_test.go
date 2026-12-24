package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/samucap/orion2.0/handlers"
	"github.com/samucap/orion2.0/internal/auth"
	"github.com/samucap/orion2.0/internal/dashboard"
	"github.com/samucap/orion2.0/internal/db"
	"github.com/samucap/orion2.0/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoStoreMiddlewareSetsHeaders(t *testing.T) {
	h := middleware.NoStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/dashboard/stats", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "no-cache", w.Header().Get("Pragma"))
}

func TestDashboardRefreshRequiresAdmin(t *testing.T) {
	origBlacklist := db.TokenBlacklist
	db.TokenBlacklist = &mockTokenBlacklist{}
	t.Cleanup(func() { db.TokenBlacklist = origBlacklist })

	mockSvc := dashboard.NewServiceWithQueries(
		func(ctx context.Context) (db.DashboardStats, error) {
			return db.DashboardStats{ActiveMarkets: 12}, nil
		},
		func(ctx context.Context) ([]db.TrendingMarket, error) {
			return []db.TrendingMarket{{ID: "1"}}, nil
		},
		func(ctx context.Context) ([]db.TreemapLeaf, error) {
			return []db.TreemapLeaf{{Category: "Crypto"}}, nil
		},
	)
	handlers.SetDashboardService(mockSvc)
	t.Cleanup(func() { handlers.SetDashboardService(dashboard.NewService()) })

	cfg := testAuthConfig(t)
	r := chi.NewRouter()
	r.Use(middleware.Auth(cfg))
	r.With(middleware.RequireRole(auth.RoleAdmin)).Post("/api/dashboard/refresh", handlers.DashboardRefresh)

	userTok, _, err := auth.IssueAccessToken(cfg, 10, auth.RoleUser)
	require.NoError(t, err)
	adminTok, _, err := auth.IssueAccessToken(cfg, 1, auth.RoleAdmin)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/dashboard/refresh", nil)
	req.Header.Set("Authorization", "Bearer "+userTok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/dashboard/refresh", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"refreshed"`)
}
