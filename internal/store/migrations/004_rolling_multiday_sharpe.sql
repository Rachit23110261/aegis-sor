CREATE TABLE IF NOT EXISTS submission_daily_results (
    submission_id UUID NOT NULL REFERENCES leaderboard_submissions(id) ON DELETE CASCADE,
    evaluation_date DATE NOT NULL,
    run_id UUID NOT NULL REFERENCES evaluation_runs(run_id) ON DELETE CASCADE,
    daily_return_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    daily_sharpe DOUBLE PRECISION NOT NULL DEFAULT 0,
    daily_sortino DOUBLE PRECISION NOT NULL DEFAULT 0,
    daily_max_dd_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    daily_fills BIGINT NOT NULL DEFAULT 0,
    daily_win_rate_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    benchmark_ticks INT NOT NULL DEFAULT 4500,
    step_returns JSONB NOT NULL DEFAULT '[]'::jsonb,
    regime_breakdown JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (submission_id, evaluation_date)
);

CREATE INDEX IF NOT EXISTS idx_sub_daily_results_sub_date
    ON submission_daily_results (submission_id, evaluation_date ASC);

ALTER TABLE leaderboard_entries
    ADD COLUMN IF NOT EXISTS days_evaluated INT NOT NULL DEFAULT 1;