package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/samucap/orion2.0/internal/cache"
	"github.com/samucap/orion2.0/internal/db"
)

// TODO: need to return market and events objects withtout much manipulation, because now that I think about it,
// data returned can be used for subsequent routes so no need to manipulate it here

// Package-level cache instance (initialized in main.go)
var eventCache cache.Cache

// SetCache sets the global cache instance
func SetCache(c cache.Cache) {
	eventCache = c
}

// ClearCache handles POST /api/cache/clear (requires auth)
// Manually clears the in-memory event cache
func ClearCache(w http.ResponseWriter, r *http.Request) {
	if eventCache != nil {
		eventCache.Clear(r.Context())
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"cache_cleared"}`))
}

// GetEventsV2Request is the allow-listed query for GET /api/events-v2.
// Uses Polymarket Gamma keyset pagination (after_cursor); offset is not supported.
// IDs and limit are digits only; amounts may be decimals.
type GetEventsV2Request struct {
	TagID        string `json:"tag_id" validate:"omitempty,number,max=20"`
	Cat          string `json:"cat" validate:"omitempty,number,max=20"`
	Order        string `json:"order" validate:"omitempty,alphanum,max=32"`
	Ascending    string `json:"ascending" validate:"omitempty,oneof=true false"`
	Limit        string `json:"limit" validate:"omitempty,uint_lte=100"`
	Closed       string `json:"closed" validate:"omitempty,oneof=true false any"`
	AfterCursor  string `json:"after_cursor" validate:"omitempty,max=512,safe_string"`
	EndDateMin   string `json:"end_date_min" validate:"omitempty,max=35,date_or_rfc3339"`
	EndDateMax   string `json:"end_date_max" validate:"omitempty,max=35,date_or_rfc3339"`
	StartDateMin string `json:"start_date_min" validate:"omitempty,max=35,date_or_rfc3339"`
	StartDateMax string `json:"start_date_max" validate:"omitempty,max=35,date_or_rfc3339"`
	VolumeMin    string `json:"volume_min" validate:"omitempty,numeric,max=20"`
	VolumeMax    string `json:"volume_max" validate:"omitempty,numeric,max=20"`
	LiquidityMin string `json:"liquidity_min" validate:"omitempty,numeric,max=20"`
	LiquidityMax string `json:"liquidity_max" validate:"omitempty,numeric,max=20"`
	ExcludeTagID string `json:"exclude_tag_id" validate:"omitempty,number,max=20"`
}

// gammaKeysetEventsResponse matches Polymarket Gamma's GET /events/keyset payload.
type gammaKeysetEventsResponse struct {
	Events     []RawGammaEvent `json:"events"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// V2EventsResponse is the keyset-paginated response returned by GET /api/events-v2.
type V2EventsResponse struct {
	Events     []V2Event `json:"events"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

const (
	gammaEventsKeysetURL = "https://gamma-api.polymarket.com/events/keyset"
	// maxGammaResponseBytes bounds memory used per upstream response.
	// /events/keyset includes nested markets/rewards/teams and can exceed 10 MiB at limit=50.
	maxGammaResponseBytes = 50 << 20
)

// gammaClient bounds every upstream call; http.DefaultClient has no timeout.
var gammaClient = &http.Client{Timeout: 10 * time.Second}

// BuildGammaEventsURL builds the Polymarket Gamma /events/keyset URL from a
// validated request. Values are encoded with url.Values, so no input can add or
// override query parameters.
func BuildGammaEventsURL(req GetEventsV2Request) string {
	orDefault := func(val, fallback string) string {
		if val != "" {
			return val
		}
		return fallback
	}

	q := url.Values{}
	q.Set("include_chat", "false")
	q.Set("cyom", "false")
	q.Set("include_template", "false")
	q.Set("closed", orDefault(req.Closed, "false"))
	q.Set("ascending", orDefault(req.Ascending, "false"))
	q.Set("limit", orDefault(req.Limit, "50"))
	q.Set("order", orDefault(req.Order, "volume24hr"))

	// tag_id: accept both "tag_id" and legacy "cat" (tag_id takes priority)
	tagID := orDefault(req.TagID, req.Cat)
	if tagID != "" {
		q.Set("tag_id", tagID)
		if tagID == "100215" {
			q.Set("related_tags", "true")
		}
	}

	optional := []struct{ key, val string }{
		{"after_cursor", req.AfterCursor},
		{"volume_min", req.VolumeMin},
		{"volume_max", req.VolumeMax},
		{"liquidity_min", req.LiquidityMin},
		{"liquidity_max", req.LiquidityMax},
		{"end_date_min", req.EndDateMin},
		{"end_date_max", req.EndDateMax},
		{"start_date_min", req.StartDateMin},
		{"start_date_max", req.StartDateMax},
		{"exclude_tag_id", req.ExcludeTagID},
	}
	for _, p := range optional {
		if p.val != "" {
			q.Set(p.key, p.val)
		}
	}

	return gammaEventsKeysetURL + "?" + q.Encode()
}

// GetEventsV2 handles GET /events-v2 endpoint
// Returns events with fixed classification logic and standardized V2 schema for frontend Event Cards
func GetEventsV2(w http.ResponseWriter, r *http.Request, req GetEventsV2Request) {
	ctx := r.Context()

	writeUpstreamError := func(status int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(`{"error":"Failed to fetch events from external API"}`))
	}

	upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodGet, BuildGammaEventsURL(req), nil)
	if err != nil {
		slog.Error("Failed to build Gamma request", "error", err)
		writeUpstreamError(http.StatusInternalServerError)
		return
	}

	resp, err := gammaClient.Do(upstreamReq)
	if err != nil {
		slog.Error("Gamma request failed", "error", err)
		writeUpstreamError(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnprocessableEntity {
		slog.Warn("Gamma rejected keyset query", "status", resp.StatusCode)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"Invalid query parameters or cursor"}`))
		return
	}

	if resp.StatusCode != http.StatusOK {
		slog.Error("Gamma returned non-200", "status", resp.StatusCode)
		writeUpstreamError(http.StatusBadGateway)
		return
	}

	// Stream-decode bounded response directly to avoid buffering 10+ MiB in memory.
	lr := &io.LimitedReader{R: resp.Body, N: maxGammaResponseBytes}
	var keysetResp gammaKeysetEventsResponse
	if err := json.NewDecoder(lr).Decode(&keysetResp); err != nil {
		if lr.N == 0 {
			slog.Error("Gamma keyset response exceeded size limit", "limit_bytes", maxGammaResponseBytes)
		} else {
			slog.Error("Failed to parse Gamma keyset response", "error", err)
		}
		writeUpstreamError(http.StatusBadGateway)
		return
	}
	rawEvents := keysetResp.Events

	// Load static league metadata (cached for 15m; live event prices are never cached)
	leaguesBySlug := loadLeaguesCached(ctx)

	// Identify sports events and collect team names + league slugs in a single pass
	var teamLabels []string
	leagueSlugs := make(map[string]bool)

	for _, raw := range rawEvents {
		if !IsSportsEvent(raw) {
			continue
		}

		// Collect unique league slugs
		for _, tag := range raw.Tags {
			if tag.Slug != "" && tag.Slug != "sports" && tag.Slug != "esports" {
				leagueSlugs[tag.Slug] = true
			}
		}

		// Collect team labels from sports events
		for _, market := range raw.Markets {
			if s := strings.TrimSpace(market.GroupItemTitle); s != "" {
				teamLabels = append(teamLabels, s)
			}
		}
		for _, team := range raw.Teams {
			if s := strings.TrimSpace(team.Name); s != "" {
				teamLabels = append(teamLabels, s)
			}
		}
		for _, market := range raw.Markets {
			if market.OutcomesRaw != "" {
				var outcomes []string
				if err := json.Unmarshal([]byte(market.OutcomesRaw), &outcomes); err == nil {
					for _, outcome := range outcomes {
						s := strings.TrimSpace(outcome)
						if s != "" && s != "Yes" && s != "No" {
							teamLabels = append(teamLabels, s)
						}
					}
				}
			}
		}
	}

	// Deduplicate team labels by normalized key (similar to old system)
	uniqueLabels := make(map[string]string)
	for _, label := range teamLabels {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		key := db.NormalizeTeamKey(label)
		if key != "" && uniqueLabels[key] == "" {
			uniqueLabels[key] = label
		}
	}

	dedupedLabels := make([]string, 0, len(uniqueLabels))
	for _, label := range uniqueLabels {
		dedupedLabels = append(dedupedLabels, label)
	}

	// Convert to slices and resolve teams with the new unified query
	var targetLeagues []string
	for slug := range leagueSlugs {
		targetLeagues = append(targetLeagues, slug)
	}

	teamsByName := loadTeamsCached(ctx, dedupedLabels, targetLeagues)

	// Sort sports markets so moneyline appears first (ensures Outcomes[0] uses moneyline)
	for i := range rawEvents {
		if IsSportsEvent(rawEvents[i]) {
			sortMarketsMoneylineFirst(rawEvents[i].Markets)
		}
	}

	// Transform each event using fresh live market data (never serve cached prices/volumes)
	v2Events := make([]V2Event, 0, len(rawEvents))
	for _, raw := range rawEvents {
		v2Event := TransformEventV2(raw, teamsByName, leaguesBySlug)
		if v2Event == nil {
			continue
		}
		v2Events = append(v2Events, *v2Event)
	}

	// Return V2 keyset response (events + next_cursor for pagination)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(V2EventsResponse{
		Events:     v2Events,
		NextCursor: keysetResp.NextCursor,
	})
}

const (
	leaguesMetaCacheKey = "meta:leagues"
	leaguesMetaCacheTTL = 15 * time.Minute
	teamsMetaCacheTTL   = 10 * time.Minute
)

func loadLeaguesCached(ctx context.Context) map[string]db.League {
	if eventCache != nil {
		if cached, found := eventCache.Get(ctx, leaguesMetaCacheKey); found {
			var leagues map[string]db.League
			if err := json.Unmarshal(cached, &leagues); err == nil {
				return leagues
			}
		}
	}

	leagues, err := db.QueryAllLeagues(ctx)
	if err != nil {
		return map[string]db.League{}
	}

	if eventCache != nil {
		if raw, err := json.Marshal(leagues); err == nil {
			eventCache.Set(ctx, leaguesMetaCacheKey, raw, leaguesMetaCacheTTL)
		}
	}
	return leagues
}

func loadTeamsCached(ctx context.Context, labels, leagues []string) map[string]db.PlyMktTeam {
	if len(labels) == 0 || len(leagues) == 0 {
		return map[string]db.PlyMktTeam{}
	}

	var cacheKey string
	if eventCache != nil {
		sortedLabels := append([]string(nil), labels...)
		sortedLeagues := append([]string(nil), leagues...)
		sort.Strings(sortedLabels)
		sort.Strings(sortedLeagues)

		h := sha256.New()
		h.Write([]byte(strings.Join(sortedLeagues, ",")))
		h.Write([]byte("|"))
		h.Write([]byte(strings.Join(sortedLabels, ",")))
		cacheKey = fmt.Sprintf("meta:teams:%s", hex.EncodeToString(h.Sum(nil))[:16])

		if cached, found := eventCache.Get(ctx, cacheKey); found {
			var teams map[string]db.PlyMktTeam
			if err := json.Unmarshal(cached, &teams); err == nil {
				return teams
			}
		}
	}

	teams, err := db.QueryTeamsResolved(ctx, labels, leagues)
	if err != nil {
		return map[string]db.PlyMktTeam{}
	}

	if eventCache != nil && cacheKey != "" {
		if raw, err := json.Marshal(teams); err == nil {
			eventCache.Set(ctx, cacheKey, raw, teamsMetaCacheTTL)
		}
	}
	return teams
}
