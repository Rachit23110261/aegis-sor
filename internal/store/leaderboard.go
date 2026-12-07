package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

type RegimeResult struct {
	RegimeName  string  `json:"regimeName"`
	ReturnPct   float64 `json:"returnPct"`
	SharpeRatio float64 `json:"sharpeRatio"`
	MaxDrawdown float64 `json:"maxDrawdownPct"`
	Fills       uint64  `json:"fills"`
}

type LeaderboardRow struct {
	Rank              int            `json:"rank"`
	EntryID           string         `json:"entryId"`
	StrategyID        string         `json:"strategyId"`
	VersionID         string         `json:"versionId"`
	VersionNum        int            `json:"versionNum"`
	StrategyName      string         `json:"strategyName"`
	Description       string         `json:"description"`
	OwnerID           string         `json:"ownerId"`
	OwnerUsername     string         `json:"ownerUsername"`
	IsShareable       bool           `json:"isShareable"`
	IsLiquidityProv   bool           `json:"isLiquidityProvider"`
	IsFork            bool           `json:"isFork"`
	ForkedFromHandle  string         `json:"forkedFromHandle,omitempty"`
	ForksCount        int            `json:"forksCount"`
	AegisScore        float64        `json:"aegisScore"`
	SharpeRatio       float64        `json:"sharpeRatio"`
	TotalReturnPct    float64        `json:"totalReturnPct"`
	MaxDrawdownPct    float64        `json:"maxDrawdownPct"`
	TotalFills        int64          `json:"totalFills"`
	WinRatePct        float64        `json:"winRatePct"`
	BenchmarkTicks    int            `json:"benchmarkTicks"`
	RegimeBreakdown   []RegimeResult `json:"regimeBreakdown"`
	EvaluatedAt       time.Time      `json:"evaluatedAt"`
	IsMine            bool           `json:"isMine"`
	AlreadyForkedByMe bool           `json:"alreadyForkedByMe"`
}

type UpsertBenchmarkScoreInput struct {
	StrategyID      string
	VersionID       string
	OwnerID         string
	AegisScore      float64
	SharpeRatio     float64
	TotalReturnPct  float64
	MaxDrawdownPct  float64
	TotalFills      int64
	WinRatePct      float64
	BenchmarkTicks  int
	RegimeBreakdown []RegimeResult
}

var (
	lbSchemaOnce sync.Once
	lbSchemaErr  error
)

func (s *PostgresStore) ensureLeaderboardSchema(ctx context.Context) error {
	lbSchemaOnce.Do(func() {
		_, lbSchemaErr = s.pool.Exec(ctx, `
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
		`)
	})
	return lbSchemaErr
}

func (s *PostgresStore) UpsertLeaderboardScore(ctx context.Context, in UpsertBenchmarkScoreInput) error {
	if err := s.ensureLeaderboardSchema(ctx); err != nil {
		return fmt.Errorf("ensure leaderboard schema: %w", err)
	}

	regimesJSON, err := json.Marshal(in.RegimeBreakdown)
	if err != nil {
		regimesJSON = []byte("[]")
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO async_leaderboard_entries (
			strategy_id, version_id, owner_id,
			aegis_score, sharpe_ratio, total_return_pct, max_drawdown_pct,
			total_fills, win_rate_pct, benchmark_ticks, regime_breakdown, evaluated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, NOW())
		ON CONFLICT (strategy_id) DO UPDATE SET
			version_id       = EXCLUDED.version_id,
			aegis_score      = EXCLUDED.aegis_score,
			sharpe_ratio     = EXCLUDED.sharpe_ratio,
			total_return_pct = EXCLUDED.total_return_pct,
			max_drawdown_pct = EXCLUDED.max_drawdown_pct,
			total_fills      = EXCLUDED.total_fills,
			win_rate_pct     = EXCLUDED.win_rate_pct,
			benchmark_ticks  = EXCLUDED.benchmark_ticks,
			regime_breakdown = EXCLUDED.regime_breakdown,
			evaluated_at     = NOW()
	`,
		in.StrategyID, in.VersionID, in.OwnerID,
		in.AegisScore, in.SharpeRatio, in.TotalReturnPct, in.MaxDrawdownPct,
		in.TotalFills, in.WinRatePct, in.BenchmarkTicks, string(regimesJSON),
	)
	return err
}

func (s *PostgresStore) ListLeaderboard(ctx context.Context, callerUserID string, sortBy string) ([]LeaderboardRow, error) {
	if err := s.ensureLeaderboardSchema(ctx); err != nil {
		return nil, fmt.Errorf("ensure leaderboard schema: %w", err)
	}

	orderClause := "e.aegis_score DESC, e.sharpe_ratio DESC"
	switch sortBy {
	case "sharpe":
		orderClause = "e.sharpe_ratio DESC, e.aegis_score DESC"
	case "return":
		orderClause = "e.total_return_pct DESC, e.sharpe_ratio DESC"
	case "drawdown":
		orderClause = "e.max_drawdown_pct ASC, e.sharpe_ratio DESC"
	}

	var callerParam any = nil
	if callerUserID != "" {
		callerParam = callerUserID
	}

	query := fmt.Sprintf(`
		SELECT
			e.id::text, e.strategy_id::text, e.version_id::text, sv.version_num,
			st.name, COALESCE(st.description, ''),
			st.owner_id::text,
			COALESCE(
				NULLIF(to_jsonb(u)->>'username', ''),
				NULLIF(to_jsonb(u)->>'display_name', ''),
				NULLIF(to_jsonb(u)->>'name', ''),
				NULLIF(split_part(COALESCE(to_jsonb(u)->>'email', ''), '@', 1), ''),
				'quant'
			) AS owner_handle,
			st.is_shareable, sv.is_liquidity_provider,
			(st.forked_from_strategy_id IS NOT NULL) AS is_fork,
			COALESCE(
				NULLIF(to_jsonb(orig_u)->>'username', ''),
				NULLIF(to_jsonb(orig_u)->>'display_name', ''),
				NULLIF(to_jsonb(orig_u)->>'name', ''),
				NULLIF(split_part(COALESCE(to_jsonb(orig_u)->>'email', ''), '@', 1), ''),
				''
			) AS forked_from_handle,
			(SELECT COUNT(*) FROM strategies f WHERE f.forked_from_strategy_id = st.id) AS forks_count,
			e.aegis_score, e.sharpe_ratio, e.total_return_pct, e.max_drawdown_pct,
			e.total_fills, e.win_rate_pct, e.benchmark_ticks,
			e.regime_breakdown, e.evaluated_at,
			CASE
				WHEN $1::uuid IS NULL THEN FALSE
				ELSE EXISTS (
					SELECT 1 FROM strategies mf
					WHERE mf.owner_id = $1::uuid
					  AND mf.forked_from_strategy_id = st.id
				)
			END AS already_forked_by_me
		FROM async_leaderboard_entries e
		JOIN strategies st ON st.id = e.strategy_id
		JOIN strategy_versions sv ON sv.id = e.version_id
		JOIN users u ON u.id = st.owner_id
		LEFT JOIN strategies orig_st ON orig_st.id = st.forked_from_strategy_id
		LEFT JOIN users orig_u ON orig_u.id = orig_st.owner_id
		WHERE st.is_shareable = TRUE OR ($1::uuid IS NOT NULL AND st.owner_id = $1::uuid)
		ORDER BY %s
		LIMIT 100
	`, orderClause)

	rows, err := s.pool.Query(ctx, query, callerParam)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LeaderboardRow
	rank := 1
	for rows.Next() {
		var r LeaderboardRow
		var regimesRaw []byte
		if err := rows.Scan(
			&r.EntryID, &r.StrategyID, &r.VersionID, &r.VersionNum,
			&r.StrategyName, &r.Description,
			&r.OwnerID, &r.OwnerUsername,
			&r.IsShareable, &r.IsLiquidityProv,
			&r.IsFork, &r.ForkedFromHandle, &r.ForksCount,
			&r.AegisScore, &r.SharpeRatio, &r.TotalReturnPct, &r.MaxDrawdownPct,
			&r.TotalFills, &r.WinRatePct, &r.BenchmarkTicks,
			&regimesRaw, &r.EvaluatedAt, &r.AlreadyForkedByMe,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(regimesRaw, &r.RegimeBreakdown)
		r.Rank = rank
		r.IsMine = callerUserID != "" && r.OwnerID == callerUserID
		rank++
		out = append(out, r)
	}
	return out, rows.Err()
}

// ForkStrategyAsBlackBox clones an upstream shareable strategy into the caller's catalog
// with is_code_hidden = TRUE so the caller can deploy and benchmark it without seeing its source code.
func (s *PostgresStore) ForkStrategyAsBlackBox(
	ctx context.Context,
	callerUserID string,
	sourceStrategyID string,
	customName string,
) (newStrategyID string, newVersionID string, err error) {
	if err := s.ensureLeaderboardSchema(ctx); err != nil {
		return "", "", fmt.Errorf("ensure leaderboard schema: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var origOwnerID, origName, origDesc, latestVerID string
	var isShareable, isLP bool
	var dslSource, paramSchema []byte

	err = tx.QueryRow(ctx, `
		SELECT
			st.owner_id::text, st.name, COALESCE(st.description, ''), st.is_shareable,
			sv.id::text, sv.dsl_source, sv.param_schema, sv.is_liquidity_provider
		FROM strategies st
		JOIN strategy_versions sv ON sv.strategy_id = st.id
		WHERE st.id = $1::uuid
		ORDER BY sv.version_num DESC
		LIMIT 1
	`, sourceStrategyID).Scan(
		&origOwnerID, &origName, &origDesc, &isShareable,
		&latestVerID, &dslSource, &paramSchema, &isLP,
	)
	if err != nil {
		return "", "", fmt.Errorf("source strategy not found")
	}
	if origOwnerID == callerUserID {
		return "", "", fmt.Errorf("you already own this strategy")
	}
	if !isShareable {
		return "", "", fmt.Errorf("author has not enabled black-box sharing for this strategy")
	}

	forkName := customName
	if forkName == "" {
		forkName = origName + " (Black-Box Fork)"
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO strategies (
			owner_id, name, description, is_shareable,
			forked_from_strategy_id, forked_from_version_id, is_code_hidden
		) VALUES ($1::uuid, $2, $3, FALSE, $4::uuid, $5::uuid, TRUE)
		RETURNING id::text
	`, callerUserID, forkName, origDesc, sourceStrategyID, latestVerID).Scan(&newStrategyID)
	if err != nil {
		return "", "", err
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (
			strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider
		) VALUES ($1::uuid, 1, $2::jsonb, $3::jsonb, $4)
		RETURNING id::text
	`, newStrategyID, string(dslSource), string(paramSchema), isLP).Scan(&newVersionID)
	if err != nil {
		return "", "", err
	}

	_, _ = tx.Exec(ctx, `
		UPDATE strategies SET champion_version_id = $1::uuid WHERE id = $2::uuid
	`, newVersionID, newStrategyID)

	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return newStrategyID, newVersionID, nil
}
