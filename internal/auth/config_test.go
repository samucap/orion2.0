package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfig_RejectsMissingSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", "")
	_, err := LoadConfig()
	require.Error(t, err)
}

func TestLoadConfig_RejectsShortSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", strings.Repeat("a", MinJWTSecretBytes-1))
	_, err := LoadConfig()
	require.Error(t, err)
}

func TestLoadConfig_RejectsInvalidExpiry(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	t.Setenv("JWT_EXPIRY_MINUTES", "abc")
	_, err := LoadConfig()
	require.Error(t, err)
}

func TestLoadConfig_Defaults(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	t.Setenv("JWT_EXPIRY_MINUTES", "")
	cfg, err := LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, DefaultAccessTTL, cfg.AccessTTL)
	assert.Equal(t, DefaultRefreshTTL, cfg.RefreshTTL)
}

func TestIssueAccessToken_IncludesSubExpJti(t *testing.T) {
	cfg, err := NewConfig(testSecret, 15*time.Minute)
	require.NoError(t, err)

	for _, role := range []string{RoleDemo, RoleUser, RoleAdmin} {
		tokenStr, expiresAt, err := IssueAccessToken(cfg, 42, role)
		require.NoError(t, err, "role=%s", role)

		claims := &accessClaims{}
		parsed, err := jwt.ParseWithClaims(tokenStr, claims, func(*jwt.Token) (interface{}, error) {
			return []byte(testSecret), nil
		}, jwt.WithValidMethods([]string{"HS256"}))
		require.NoError(t, err)
		require.True(t, parsed.Valid)
		assert.Equal(t, "42", claims.Subject)
		assert.Equal(t, role, claims.Role)
		assert.NotEmpty(t, claims.ID)
		assert.WithinDuration(t, time.Now().Add(15*time.Minute), expiresAt, 5*time.Second)
	}
}

func TestIssueAccessToken_RejectsUnknownRole(t *testing.T) {
	cfg, err := NewConfig(testSecret, 15*time.Minute)
	require.NoError(t, err)

	for _, bad := range []string{"", "superadmin", "guest", "ADMIN"} {
		_, _, err = IssueAccessToken(cfg, 42, bad)
		require.Error(t, err, "role=%q", bad)
	}
}

func TestRoleAtLeast_Hierarchy(t *testing.T) {
	assert.True(t, RoleAtLeast(RoleDemo, RoleDemo))
	assert.False(t, RoleAtLeast(RoleDemo, RoleUser))
	assert.False(t, RoleAtLeast(RoleDemo, RoleAdmin))

	assert.True(t, RoleAtLeast(RoleUser, RoleDemo))
	assert.True(t, RoleAtLeast(RoleUser, RoleUser))
	assert.False(t, RoleAtLeast(RoleUser, RoleAdmin))

	assert.True(t, RoleAtLeast(RoleAdmin, RoleDemo))
	assert.True(t, RoleAtLeast(RoleAdmin, RoleUser))
	assert.True(t, RoleAtLeast(RoleAdmin, RoleAdmin))

	assert.False(t, RoleAtLeast("unknown", RoleDemo))
	assert.False(t, RoleAtLeast(RoleAdmin, "unknown"))
}
