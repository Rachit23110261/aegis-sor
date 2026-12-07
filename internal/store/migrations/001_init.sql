CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS users (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    google_sub  TEXT UNIQUE NOT NULL,
    email       TEXT UNIQUE NOT NULL,
    username    TEXT UNIQUE NOT NULL,
    avatar_url  TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_sessions (
    token_hash  TEXT PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_user_sessions_expires_at ON user_sessions(expires_at);

CREATE TABLE IF NOT EXISTS strategies (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    is_shareable        BOOLEAN NOT NULL DEFAULT FALSE,
    champion_version_id UUID NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_strategies_owner ON strategies(owner_id);
CREATE INDEX IF NOT EXISTS idx_strategies_shareable ON strategies(is_shareable) WHERE is_shareable = TRUE;

-- Immutable snapshots: editing an alpha inserts a new row so saved rooms and leaderboards stay reproducible
CREATE TABLE IF NOT EXISTS strategy_versions (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id           UUID NOT NULL REFERENCES strategies(id) ON DELETE CASCADE,
    version_num           INT NOT NULL,
    dsl_source            JSONB NOT NULL,
    param_schema          JSONB NOT NULL,
    is_liquidity_provider BOOLEAN NOT NULL DEFAULT FALSE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (strategy_id, version_num)
);

CREATE INDEX IF NOT EXISTS idx_strategy_versions_lookup
    ON strategy_versions(strategy_id, version_num DESC);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_strategies_champion_version'
    ) THEN
        ALTER TABLE strategies
            ADD CONSTRAINT fk_strategies_champion_version
            FOREIGN KEY (champion_version_id)
            REFERENCES strategy_versions(id)
            ON DELETE SET NULL;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS leaderboard_entries (
    user_id             UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE CASCADE,
    sharpe_ratio        DOUBLE PRECISION NOT NULL,
    mean_return_bps     DOUBLE PRECISION NOT NULL,
    max_drawdown_pct    DOUBLE PRECISION NOT NULL,
    episodes_played     INT NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_leaderboard_sharpe ON leaderboard_entries(sharpe_ratio DESC);