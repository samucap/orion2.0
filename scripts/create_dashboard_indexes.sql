-- Indexes for dashboard queries in internal/db/dashboard.go
-- Eliminates multi-GB sequential scans on plymkt_markets (~3.2 GB) and trades (~188 MB).
-- Run with psql or a migration runner outside a transaction block (CONCURRENTLY).

-- 1. Instant O(1) lookup for WITH asof AS (SELECT max(updated_at) FROM plymkt_markets)
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_plymkt_markets_updated_at
    ON plymkt_markets (updated_at DESC);

-- 2. Partial covering index for live markets (~17k rows in 2-day updated_at window)
-- Serves /dashboard/stats via Index-Only Scan and accelerates /dashboard/trending & /dashboard/treemap.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_plymkt_markets_live_updated
    ON plymkt_markets (updated_at DESC, end_date)
    INCLUDE (volume_24hr, liquidity_clob, category, one_day_price_change)
    WHERE active AND NOT closed AND volume_24hr > 0;

-- 3. Covering timestamp index on trades for max(timestamp), 48h active traders, and /dashboard/activity
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_trades_timestamp_wallet
    ON trades (timestamp DESC)
    INCLUDE (proxy_wallet);
