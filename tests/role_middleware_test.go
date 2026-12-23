package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/samucap/orion2.0/internal/auth"
	"github.com/samucap/orion2.0/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthMiddleware_MissingRole(t *testing.T) {
	setAuthEnv(t)
	r := chi.NewRouter()
	r.Use(middleware.Auth(testAuthConfig(t)))
	r.Get("/secure", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	claims := jwt.MapClaims{
		"sub": "1",
		"jti": "jti-no-role",
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(15 * time.Minute).Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(testJWTSecret))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/secure", nil)
	req.Header.Set("Authorization", "Bearer "+signed)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestRequireRole_Hierarchy(t *testing.T) {
	setAuthEnv(t)
	cfg := testAuthConfig(t)

	r := chi.NewRouter()
	r.Use(middleware.Auth(cfg))
	r.Route("/profile", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireRole(auth.RoleUser))
			r.Put("/", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
		})
	})
	r.With(middleware.RequireRole(auth.RoleAdmin)).Post("/cache/clear", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	demoTok, _, err := auth.IssueAccessToken(cfg, 7, auth.RoleDemo)
	require.NoError(t, err)
	userTok, _, err := auth.IssueAccessToken(cfg, 7, auth.RoleUser)
	require.NoError(t, err)
	adminTok, _, err := auth.IssueAccessToken(cfg, 7, auth.RoleAdmin)
	require.NoError(t, err)

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		want   int
	}{
		{"GET /profile allows demo", http.MethodGet, "/profile", demoTok, http.StatusOK},
		{"GET /profile allows user", http.MethodGet, "/profile", userTok, http.StatusOK},
		{"GET /profile allows admin", http.MethodGet, "/profile", adminTok, http.StatusOK},

		{"PUT /profile forbids demo", http.MethodPut, "/profile", demoTok, http.StatusForbidden},
		{"PUT /profile allows user", http.MethodPut, "/profile", userTok, http.StatusOK},
		{"PUT /profile allows admin", http.MethodPut, "/profile", adminTok, http.StatusOK},

		{"POST /cache/clear forbids demo", http.MethodPost, "/cache/clear", demoTok, http.StatusForbidden},
		{"POST /cache/clear forbids user", http.MethodPost, "/cache/clear", userTok, http.StatusForbidden},
		{"POST /cache/clear allows admin", http.MethodPost, "/cache/clear", adminTok, http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			assert.Equal(t, tc.want, w.Code)
		})
	}
}
