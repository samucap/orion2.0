-- Indexes for the navigation query in internal/db/db.go
-- Serves both "children of a parent tag" lookups and the top-20 trending
-- subcategory ordering (log-weighted 24h volume + liquidity).
-- The expression must match the query's ORDER BY exactly.
CREATE INDEX IF NOT EXISTS idx_tags_parent_trending
    ON tags (
        parent_tag_id,
        (0.75 * LN(1 + GREATEST(COALESCE(total_vol_24hr, 0), 0)) + 0.25 * LN(1 + GREATEST(COALESCE(total_liq, 0), 0))) DESC,
        (COALESCE(total_vol_24hr, 0)) DESC
    );
