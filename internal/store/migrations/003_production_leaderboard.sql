-- 1. Ensure black-box fork columns exist on strategies
ALTER TABLE strategies
    ADD COLUMN IF NOT EXISTS forked_from_strategy_id UUID REFERENCES strategies(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS forked_from_version_id UUID REFERENCES strategy_versions(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS is_code_hidden BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_strategies_forked_from ON strategies(forked_from_strategy_id);

-- 2. Append-Only Submissions Ledger (1 ACTIVE strategy + agent cohort per user, 5-day expiry)
CREATE TABLE IF NOT EXISTS leaderboard_submissions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_strategy_id UUID REFERENCES strategies(id) ON DELETE SET NULL,
    source_version_id UUID REFERENCES strategy_versions(id) ON DELETE SET NULL,
    strategy_name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    is_shareable BOOLEAN NOT NULL DEFAULT TRUE,
    is_liquidity_provider BOOLEAN NOT NULL DEFAULT FALSE,
    snapshot_json JSONB NOT NULL,
    snapshot_hash TEXT NOT NULL,
    submitted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL DEFAULT 'ACTIVE'
        CHECK (status IN ('ACTIVE', 'EXPIRED', 'SUPERSEDED', 'WITHDRAWN')),
    superseded_at TIMESTAMPTZ
);

-- Physically guarantees at most ONE active submission per user even under concurrent double-clicks
CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_submission_per_user
    ON leaderboard_submissions (user_id)
    WHERE status = 'ACTIVE';

CREATE INDEX IF NOT EXISTS idx_lb_submissions_active_expiry
    ON leaderboard_submissions (status, expires_at);

CREATE INDEX IF NOT EXISTS idx_lb_submissions_user_history
    ON leaderboard_submissions (user_id, submitted_at DESC);

-- 3. Batch Control Table (Idempotent per evaluation_date)
CREATE TABLE IF NOT EXISTS evaluation_runs (
    run_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    evaluation_date DATE NOT NULL UNIQUE,
    engine_version TEXT NOT NULL,
    market_seed_hash TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'RUNNING'
        CHECK (state IN ('RUNNING', 'PUBLISHED', 'FAILED')),
    submissions_total INT NOT NULL DEFAULT 0,
    submissions_completed INT NOT NULL DEFAULT 0,
    error_message TEXT,
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ
);

-- 4. Immutable Batch Results (Web API reads strictly from latest PUBLISHED 
DO $$
BEGIN
	IF EXISTS (
		SELECT 1
		FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name = 'leaderboard_entries'
	) AND NOT EXISTS (
		SELECT 1
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name = 'leaderboard_entries'
		  AND column_name = 'run_id'
	) THEN
		DROP TABLE IF EXISTS leaderboard_entries_legacy;
		ALTER TABLE leaderboard_entries RENAME TO leaderboard_entries_legacy;
	END IF;
END $$;
CREATE TABLE IF NOT EXISTS leaderboard_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id UUID NOT NULL REFERENCES evaluation_runs(run_id) ON DELETE CASCADE,
    submission_id UUID NOT NULL REFERENCES leaderboard_submissions(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    aegis_score DOUBLE PRECISION NOT NULL DEFAULT 0,
    sharpe_ratio DOUBLE PRECISION NOT NULL DEFAULT 0,
    sortino_ratio DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_return_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_drawdown_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_fills BIGINT NOT NULL DEFAULT 0,
    win_rate_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    benchmark_ticks INT NOT NULL DEFAULT 4500,
    regime_breakdown JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (run_id, submission_id)
);

CREATE INDEX IF NOT EXISTS idx_lb_entries_run_score
    ON leaderboard_entries (run_id, aegis_score DESC, sharpe_ratio DESC);