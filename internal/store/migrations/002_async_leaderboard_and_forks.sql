ALTER TABLE strategies
    ADD COLUMN IF NOT EXISTS forked_from_strategy_id UUID REFERENCES strategies(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS forked_from_version_id UUID REFERENCES strategy_versions(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS is_code_hidden BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_strategies_forked_from ON strategies(forked_from_strategy_id);

CREATE TABLE IF NOT EXISTS async_leaderboard_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id UUID NOT NULL REFERENCES strategies(id) ON DELETE CASCADE,
    version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE CASCADE,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    aegis_score DOUBLE PRECISION NOT NULL DEFAULT 0,
    sharpe_ratio DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_return_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_drawdown_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_fills BIGINT NOT NULL DEFAULT 0,
    win_rate_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    benchmark_ticks INT NOT NULL DEFAULT 4500,
    regime_breakdown JSONB NOT NULL DEFAULT '[]'::jsonb,
    evaluated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (strategy_id)
);

CREATE INDEX IF NOT EXISTS idx_async_leaderboard_score
    ON async_leaderboard_entries (aegis_score DESC, sharpe_ratio DESC);