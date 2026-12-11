package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const SubmissionTTL = 5 * 24 * time.Hour

// FrozenSubmissionSnapshot is the immutable payload frozen at opt-in time.
// Never modified after insertion into leaderboard_submissions.
type FrozenSubmissionSnapshot struct {
	StrategyID          string                        `json:"strategyId"`
	VersionID           string                        `json:"versionId"`
	VersionNum          int                           `json:"versionNum"`
	StrategyName        string                        `json:"strategyName"`
	DSLSource           json.RawMessage               `json:"dslSource"`
	ParamSchema         []ParamSpec                   `json:"paramSchema"`
	IsLiquidityProvider bool                          `json:"isLiquidityProvider"`
	AgentCount          int                           `json:"agentCount"`
	MinCapitalRupees    float64                       `json:"minCapitalRupees"`
	MaxCapitalRupees    float64                       `json:"maxCapitalRupees"`
	AgentParams         map[string]ParamRangeOverride `json:"agentParams"`
}

type ParamRangeOverride struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type ActiveSubmissionRecord struct {
	ID                  string                   `json:"id"`
	UserID              string                   `json:"userId"`
	SourceStrategyID    string                   `json:"sourceStrategyId"`
	SourceVersionID     string                   `json:"sourceVersionId"`
	StrategyName        string                   `json:"strategyName"`
	Description         string                   `json:"description"`
	IsShareable         bool                     `json:"isShareable"`
	IsLiquidityProvider bool                     `json:"isLiquidityProvider"`
	Snapshot            FrozenSubmissionSnapshot `json:"snapshot"`
	SnapshotHash        string                   `json:"snapshotHash"`
	SubmittedAt         time.Time                `json:"submittedAt"`
	ExpiresAt           time.Time                `json:"expiresAt"`
	Status              string                   `json:"status"`
	SupersededAt        *time.Time               `json:"supersededAt,omitempty"`
}

type EvaluationRunRecord struct {
	RunID                string     `json:"runId"`
	EvaluationDate       string     `json:"evaluationDate"`
	EngineVersion        string     `json:"engineVersion"`
	MarketSeedHash       string     `json:"marketSeedHash"`
	State                string     `json:"state"`
	SubmissionsTotal     int        `json:"submissionsTotal"`
	SubmissionsCompleted int        `json:"submissionsCompleted"`
	ErrorMessage         string     `json:"errorMessage,omitempty"`
	StartedAt            time.Time  `json:"startedAt"`
	PublishedAt          *time.Time `json:"publishedAt,omitempty"`
}

type RegimeResult struct {
	RegimeName  string  `json:"regimeName"`
	ReturnPct   float64 `json:"returnPct"`
	SharpeRatio float64 `json:"sharpeRatio"`
	Sortino     float64 `json:"sortinoRatio"`
	MaxDrawdown float64 `json:"maxDrawdownPct"`
	Fills       uint64  `json:"fills"`
}

type LeaderboardRow struct {
	Rank              int            `json:"rank"`
	EntryID           string         `json:"entryId"`
	RunID             string         `json:"runId"`
	SubmissionID      string         `json:"submissionId"`
	StrategyID        string         `json:"strategyId"`
	VersionID         string         `json:"versionId"`
	VersionNum        int            `json:"versionNum"`
	StrategyName      string         `json:"strategyName"`
	Description       string         `json:"description"`
	OwnerID           string         `json:"ownerId"`
	OwnerUsername     string         `json:"ownerUsername"`
	SnapshotHash      string         `json:"snapshotHash"`
	IsShareable       bool           `json:"isShareable"`
	IsLiquidityProv   bool           `json:"isLiquidityProvider"`
	ForksCount        int            `json:"forksCount"`
	AegisScore        float64        `json:"aegisScore"`
	SharpeRatio       float64        `json:"sharpeRatio"`
	SortinoRatio      float64        `json:"sortinoRatio"`
	TotalReturnPct    float64        `json:"totalReturnPct"`
	MaxDrawdownPct    float64        `json:"maxDrawdownPct"`
	TotalFills        int64          `json:"totalFills"`
	WinRatePct        float64        `json:"winRatePct"`
	BenchmarkTicks    int            `json:"benchmarkTicks"`
	RegimeBreakdown   []RegimeResult `json:"regimeBreakdown"`
	SubmittedAt       time.Time      `json:"submittedAt"`
	ExpiresAt         time.Time      `json:"expiresAt"`
	IsMine            bool           `json:"isMine"`
	AlreadyForkedByMe bool           `json:"alreadyForkedByMe"`
	DaysEvaluated     int            `json:"daysEvaluated"`
}

type DailyEvaluationOutcome struct {
	RunID           string
	SubmissionID    string
	UserID          string
	EvaluationDate  string
	DailyReturnPct  float64
	DailySharpe     float64
	DailySortino    float64
	DailyMaxDDPct   float64
	DailyFills      int64
	DailyWinRatePct float64
	BenchmarkTicks  int
	StepReturns     []float64
	RegimeBreakdown []RegimeResult
}

type StageEntryInput struct {
	RunID           string
	SubmissionID    string
	UserID          string
	AegisScore      float64
	SharpeRatio     float64
	SortinoRatio    float64
	TotalReturnPct  float64
	MaxDrawdownPct  float64
	TotalFills      int64
	WinRatePct      float64
	BenchmarkTicks  int
	RegimeBreakdown []RegimeResult
}

var (
	prodLBOnce sync.Once
	prodLBErr  error
)

func (s *PostgresStore) EnsureProductionLeaderboardSchema(ctx context.Context) error {
	prodLBOnce.Do(func() {
		_, prodLBErr = s.pool.Exec(ctx, `
			ALTER TABLE strategies
				ADD COLUMN IF NOT EXISTS forked_from_strategy_id UUID REFERENCES strategies(id) ON DELETE SET NULL,
				ADD COLUMN IF NOT EXISTS forked_from_version_id UUID REFERENCES strategy_versions(id) ON DELETE SET NULL,
				ADD COLUMN IF NOT EXISTS is_code_hidden BOOLEAN NOT NULL DEFAULT FALSE;

			CREATE INDEX IF NOT EXISTS idx_strategies_forked_from ON strategies(forked_from_strategy_id);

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

			CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_submission_per_user
				ON leaderboard_submissions (user_id)
				WHERE status = 'ACTIVE';

			CREATE INDEX IF NOT EXISTS idx_lb_submissions_active_expiry
				ON leaderboard_submissions (status, expires_at);

			CREATE INDEX IF NOT EXISTS idx_lb_submissions_user_history
				ON leaderboard_submissions (user_id, submitted_at DESC);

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

			ALTER TABLE leaderboard_entries
				ADD COLUMN IF NOT EXISTS days_evaluated INT NOT NULL DEFAULT 1;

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
				benchmark_ticks INT NOT NULL DEFAULT 0,
				step_returns JSONB NOT NULL DEFAULT '[]'::jsonb,
				regime_breakdown JSONB NOT NULL DEFAULT '[]'::jsonb,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (submission_id, evaluation_date)
			);

			CREATE INDEX IF NOT EXISTS idx_submission_daily_results_sub_date
				ON submission_daily_results (submission_id, evaluation_date ASC);
		`)
	})
	return prodLBErr
}

// ComputeSnapshotHash returns the deterministic SHA-256 hex digest of a FrozenSubmissionSnapshot.
func ComputeSnapshotHash(snap FrozenSubmissionSnapshot) (string, []byte, error) {
	canonical, err := json.Marshal(snap)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), canonical, nil
}

// SubmitFrozenEntry atomically supersedes any existing ACTIVE submission (enforcing cooldownHours)
// and inserts an append-only immutable snapshot with a 5-day expiry.
func (s *PostgresStore) SubmitFrozenEntry(
	ctx context.Context,
	userID string,
	strategyID string,
	versionID string,
	agentCount int,
	minCap float64,
	maxCap float64,
	agentParams map[string]ParamRangeOverride,
	cooldownHours int,
) (*ActiveSubmissionRecord, error) {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Resolve strategy & version owned by caller; block sealed black-box forks from re-submission
	var stratName, stratDesc string
	var isShareable, isCodeHidden, isLP bool
	var verNum int
	var dslRaw, schemaRaw []byte

	err = tx.QueryRow(ctx, `
		SELECT
			st.name, COALESCE(st.description, ''), st.is_shareable, COALESCE(st.is_code_hidden, FALSE),
			sv.version_num, sv.dsl_source, sv.param_schema, sv.is_liquidity_provider
		FROM strategies st
		JOIN strategy_versions sv ON sv.strategy_id = st.id
		WHERE st.id = $1::uuid AND st.owner_id = $2::uuid AND sv.id = $3::uuid
	`, strategyID, userID, versionID).Scan(
		&stratName, &stratDesc, &isShareable, &isCodeHidden,
		&verNum, &dslRaw, &schemaRaw, &isLP,
	)
	if err != nil {
		return nil, fmt.Errorf("strategy version not found in your catalog")
	}
	if isCodeHidden {
		return nil, fmt.Errorf("sealed black-box forks cannot be submitted to the public leaderboard")
	}

	var parsedSchema []ParamSpec
	_ = json.Unmarshal(schemaRaw, &parsedSchema)

	// Normalize & clamp agent parameter overrides against schema bounds
	cleanParams := make(map[string]ParamRangeOverride, len(parsedSchema))
	for _, spec := range parsedSchema {
		lo := spec.DefaultMin
		hi := spec.DefaultMax
		if ov, ok := agentParams[spec.Key]; ok {
			lo = ov.Min
			hi = ov.Max
		}
		if lo < spec.AbsMin {
			lo = spec.AbsMin
		}
		if hi > spec.AbsMax {
			hi = spec.AbsMax
		}
		if lo > hi {
			lo, hi = hi, lo
		}
		cleanParams[spec.Key] = ParamRangeOverride{Min: lo, Max: hi}
	}

	snap := FrozenSubmissionSnapshot{
		StrategyID:          strategyID,
		VersionID:           versionID,
		VersionNum:          verNum,
		StrategyName:        stratName,
		DSLSource:           json.RawMessage(dslRaw),
		ParamSchema:         parsedSchema,
		IsLiquidityProvider: isLP,
		AgentCount:          agentCount,
		MinCapitalRupees:    minCap,
		MaxCapitalRupees:    maxCap,
		AgentParams:         cleanParams,
	}
	hashHex, canonicalJSON, err := ComputeSnapshotHash(snap)
	if err != nil {
		return nil, err
	}

	// 2. Check existing ACTIVE submission & replacement cooldown
	var prevID string
	var prevSubmittedAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT id::text, submitted_at
		FROM leaderboard_submissions
		WHERE user_id = $1::uuid AND status = 'ACTIVE'
		FOR UPDATE
	`, userID).Scan(&prevID, &prevSubmittedAt)

	if err == nil {
		if cooldownHours > 0 {
			nextAllowed := prevSubmittedAt.Add(time.Duration(cooldownHours) * time.Hour)
			if time.Now().Before(nextAllowed) {
				return nil, fmt.Errorf(
					"active slot cooldown active until %s UTC",
					nextAllowed.UTC().Format("2006-01-02 15:04"),
				)
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE leaderboard_submissions
			SET status = 'SUPERSEDED', superseded_at = NOW()
			WHERE id = $1::uuid
		`, prevID); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	// 3. Insert append-only immutable snapshot with 5-day expiry
	now := time.Now().UTC()
	expiresAt := now.Add(SubmissionTTL)

	var rec ActiveSubmissionRecord
	err = tx.QueryRow(ctx, `
		INSERT INTO leaderboard_submissions (
			user_id, source_strategy_id, source_version_id,
			strategy_name, description, is_shareable, is_liquidity_provider,
			snapshot_json, snapshot_hash, submitted_at, expires_at, status
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid,
			$4, $5, $6, $7,
			$8::jsonb, $9, $10, $11, 'ACTIVE'
		)
		RETURNING id::text, submitted_at, expires_at, status
	`,
		userID, strategyID, versionID,
		stratName, stratDesc, isShareable, isLP,
		string(canonicalJSON), hashHex, now, expiresAt,
	).Scan(&rec.ID, &rec.SubmittedAt, &rec.ExpiresAt, &rec.Status)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	rec.UserID = userID
	rec.SourceStrategyID = strategyID
	rec.SourceVersionID = versionID
	rec.StrategyName = stratName
	rec.Description = stratDesc
	rec.IsShareable = isShareable
	rec.IsLiquidityProvider = isLP
	rec.Snapshot = snap
	rec.SnapshotHash = hashHex
	return &rec, nil
}

func (s *PostgresStore) WithdrawActiveSubmission(ctx context.Context, userID string) error {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE leaderboard_submissions
		SET status = 'WITHDRAWN', superseded_at = NOW()
		WHERE user_id = $1::uuid AND status = 'ACTIVE'
	`, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("no active arena submission to withdraw")
	}
	return nil
}

func (s *PostgresStore) GetUserSubmissionState(ctx context.Context, userID string) (*ActiveSubmissionRecord, []ActiveSubmissionRecord, error) {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return nil, nil, err
	}
	if userID == "" {
		return nil, []ActiveSubmissionRecord{}, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT
			id::text, user_id::text,
			COALESCE(source_strategy_id::text, ''), COALESCE(source_version_id::text, ''),
			strategy_name, description, is_shareable, is_liquidity_provider,
			snapshot_json, snapshot_hash, submitted_at, expires_at, status, superseded_at
		FROM leaderboard_submissions
		WHERE user_id = $1::uuid
		ORDER BY submitted_at DESC
		LIMIT 20
	`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var active *ActiveSubmissionRecord
	history := make([]ActiveSubmissionRecord, 0)

	for rows.Next() {
		var r ActiveSubmissionRecord
		var snapRaw []byte
		if err := rows.Scan(
			&r.ID, &r.UserID,
			&r.SourceStrategyID, &r.SourceVersionID,
			&r.StrategyName, &r.Description, &r.IsShareable, &r.IsLiquidityProvider,
			&snapRaw, &r.SnapshotHash, &r.SubmittedAt, &r.ExpiresAt, &r.Status, &r.SupersededAt,
		); err != nil {
			return nil, nil, err
		}
		_ = json.Unmarshal(snapRaw, &r.Snapshot)
		// Never echo raw source code back in submission metadata unless needed; keep metadata lightweight
		r.Snapshot.DSLSource = nil

		if r.Status == "ACTIVE" && active == nil {
			copyRec := r
			active = &copyRec
		}
		history = append(history, r)
	}
	return active, history, rows.Err()
}

// GetPublishedLeaderboard reads strictly from the latest PUBLISHED evaluation_runs batch.
func (s *PostgresStore) GetPublishedLeaderboard(
	ctx context.Context,
	callerUserID string,
	sortBy string,
) (*EvaluationRunRecord, []LeaderboardRow, error) {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return nil, nil, err
	}

	var run EvaluationRunRecord
	err := s.pool.QueryRow(ctx, `
		SELECT
			run_id::text, to_char(evaluation_date, 'YYYY-MM-DD'),
			engine_version, market_seed_hash, state,
			submissions_total, submissions_completed,
			COALESCE(error_message, ''), started_at, published_at
		FROM evaluation_runs
		WHERE state = 'PUBLISHED'
		ORDER BY evaluation_date DESC, published_at DESC
		LIMIT 1
	`).Scan(
		&run.RunID, &run.EvaluationDate,
		&run.EngineVersion, &run.MarketSeedHash, &run.State,
		&run.SubmissionsTotal, &run.SubmissionsCompleted,
		&run.ErrorMessage, &run.StartedAt, &run.PublishedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, []LeaderboardRow{}, nil
	}
	if err != nil {
		return nil, nil, err
	}

	orderClause := "e.aegis_score DESC, e.sharpe_ratio DESC"
	switch sortBy {
	case "sharpe":
		orderClause = "e.sharpe_ratio DESC, e.aegis_score DESC"
	case "sortino":
		orderClause = "e.sortino_ratio DESC, e.aegis_score DESC"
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
			e.id::text, e.run_id::text, e.submission_id::text,
			COALESCE(sub.source_strategy_id::text, ''),
			COALESCE(sub.source_version_id::text, ''),
			COALESCE((sub.snapshot_json->>'versionNum')::int, 1),
			sub.strategy_name, sub.description,
			sub.user_id::text,
			COALESCE(
				NULLIF(to_jsonb(u)->>'username', ''),
				NULLIF(to_jsonb(u)->>'display_name', ''),
				NULLIF(to_jsonb(u)->>'name', ''),
				NULLIF(split_part(COALESCE(to_jsonb(u)->>'email', ''), '@', 1), ''),
				'quant'
			) AS owner_handle,
			sub.snapshot_hash, sub.is_shareable, sub.is_liquidity_provider,
			CASE
				WHEN sub.source_strategy_id IS NULL THEN 0
				ELSE (SELECT COUNT(*) FROM strategies f WHERE f.forked_from_strategy_id = sub.source_strategy_id)
			END AS forks_count,
			e.aegis_score, e.sharpe_ratio, e.sortino_ratio, e.total_return_pct, e.max_drawdown_pct,
			e.total_fills, e.win_rate_pct, e.benchmark_ticks,
			e.regime_breakdown, sub.submitted_at, sub.expires_at,
			CASE
				WHEN $2::uuid IS NULL OR sub.source_strategy_id IS NULL THEN FALSE
				ELSE EXISTS (
					SELECT 1 FROM strategies mf
					WHERE mf.owner_id = $2::uuid
					  AND mf.forked_from_strategy_id = sub.source_strategy_id
				)
			END AS already_forked_by_me,
			COALESCE(e.days_evaluated, 1)
		FROM leaderboard_entries e
		JOIN leaderboard_submissions sub ON sub.id = e.submission_id
		JOIN users u ON u.id = sub.user_id
		WHERE e.run_id = $1::uuid
		ORDER BY %s
		LIMIT 200
	`, orderClause)

	rows, err := s.pool.Query(ctx, query, run.RunID, callerParam)
	if err != nil {
		return &run, nil, err
	}
	defer rows.Close()

	entries := make([]LeaderboardRow, 0)
	rank := 1
	for rows.Next() {
		var r LeaderboardRow
		var regimesRaw []byte
		if err := rows.Scan(
			&r.EntryID, &r.RunID, &r.SubmissionID,
			&r.StrategyID, &r.VersionID, &r.VersionNum,
			&r.StrategyName, &r.Description,
			&r.OwnerID, &r.OwnerUsername,
			&r.SnapshotHash, &r.IsShareable, &r.IsLiquidityProv,
			&r.ForksCount,
			&r.AegisScore, &r.SharpeRatio, &r.SortinoRatio, &r.TotalReturnPct, &r.MaxDrawdownPct,
			&r.TotalFills, &r.WinRatePct, &r.BenchmarkTicks,
			&regimesRaw, &r.SubmittedAt, &r.ExpiresAt,
			&r.AlreadyForkedByMe, &r.DaysEvaluated,
		); err != nil {
			return &run, nil, err
		}
		_ = json.Unmarshal(regimesRaw, &r.RegimeBreakdown)
		r.Rank = rank
		r.IsMine = callerUserID != "" && r.OwnerID == callerUserID
		rank++
		entries = append(entries, r)
	}
	return &run, entries, rows.Err()
}

// StageDailyAndComputeRolling persists today's out-of-sample step returns in submission_daily_results,
// then computes rolling multi-day Sharpe, Sortino, compounded return, and peak-to-trough max drawdown
// across all evaluated days (up to 5 days) of this submission.
func (s *PostgresStore) StageDailyAndComputeRolling(ctx context.Context, in DailyEvaluationOutcome) (StageEntryInput, int, error) {
	stepJSON, err := json.Marshal(in.StepReturns)
	if err != nil {
		stepJSON = []byte("[]")
	}
	regimesJSON, err := json.Marshal(in.RegimeBreakdown)
	if err != nil {
		regimesJSON = []byte("[]")
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO submission_daily_results (
			submission_id, evaluation_date, run_id,
			daily_return_pct, daily_sharpe, daily_sortino, daily_max_dd_pct,
			daily_fills, daily_win_rate_pct, benchmark_ticks, step_returns, regime_breakdown
		) VALUES (
			$1::uuid, $2::date, $3::uuid,
			$4, $5, $6, $7,
			$8, $9, $10, $11::jsonb, $12::jsonb
		)
		ON CONFLICT (submission_id, evaluation_date) DO UPDATE SET
			run_id             = EXCLUDED.run_id,
			daily_return_pct   = EXCLUDED.daily_return_pct,
			daily_sharpe       = EXCLUDED.daily_sharpe,
			daily_sortino      = EXCLUDED.daily_sortino,
			daily_max_dd_pct   = EXCLUDED.daily_max_dd_pct,
			daily_fills        = EXCLUDED.daily_fills,
			daily_win_rate_pct = EXCLUDED.daily_win_rate_pct,
			benchmark_ticks    = EXCLUDED.benchmark_ticks,
			step_returns       = EXCLUDED.step_returns,
			regime_breakdown   = EXCLUDED.regime_breakdown
	`,
		in.SubmissionID, in.EvaluationDate, in.RunID,
		in.DailyReturnPct, in.DailySharpe, in.DailySortino, in.DailyMaxDDPct,
		in.DailyFills, in.DailyWinRatePct, in.BenchmarkTicks,
		string(stepJSON), string(regimesJSON),
	)
	if err != nil {
		return StageEntryInput{}, 0, err
	}

	// Load chronological history (up to 5 days) for this immutable submission
	rows, err := s.pool.Query(ctx, `
		SELECT daily_return_pct, daily_fills, benchmark_ticks, step_returns
		FROM (
			SELECT evaluation_date, daily_return_pct, daily_fills, benchmark_ticks, step_returns
			FROM submission_daily_results
			WHERE submission_id = $1::uuid
			  AND evaluation_date <= $2::date
			ORDER BY evaluation_date DESC
			LIMIT 5
		) recent
		ORDER BY evaluation_date ASC
	`, in.SubmissionID, in.EvaluationDate)
	if err != nil {
		return StageEntryInput{}, 0, err
	}
	defer rows.Close()

	var daysCount int
	var totalFills int64
	var totalTicks int
	compoundedGrowth := 1.0
	pooledSteps := make([]float64, 0, 2250)

	for rows.Next() {
		var dayRetPct float64
		var dayFills int64
		var dayTicks int
		var rawSteps []byte
		if err := rows.Scan(&dayRetPct, &dayFills, &dayTicks, &rawSteps); err != nil {
			return StageEntryInput{}, 0, err
		}
		daysCount++
		totalFills += dayFills
		totalTicks += dayTicks
		compoundedGrowth *= (1.0 + dayRetPct/100.0)

		var daySteps []float64
		_ = json.Unmarshal(rawSteps, &daySteps)
		pooledSteps = append(pooledSteps, daySteps...)
	}
	if err := rows.Err(); err != nil {
		return StageEntryInput{}, 0, err
	}

	cumReturnPct := (compoundedGrowth - 1.0) * 100.0

	// Reconstruct multi-day equity index to compute true peak-to-trough rolling max drawdown
	eqIdx := 1.0
	peakIdx := 1.0
	var rollingMaxDD float64
	var posSteps int
	for _, r := range pooledSteps {
		eqIdx *= (1.0 + r)
		if eqIdx > peakIdx {
			peakIdx = eqIdx
		}
		dd := ((peakIdx - eqIdx) / peakIdx) * 100.0
		if dd > rollingMaxDD {
			rollingMaxDD = dd
		}
		if r > 0 {
			posSteps++
		}
	}

	var rollingSharpe, rollingSortino, rollingWinRate float64
	if len(pooledSteps) > 0 {
		rollingWinRate = (float64(posSteps) / float64(len(pooledSteps))) * 100.0
	}

	if totalFills > 0 && len(pooledSteps) >= 2 {
		var sum float64
		for _, r := range pooledSteps {
			sum += r
		}
		mean := sum / float64(len(pooledSteps))

		var sqDiff, downsideSq float64
		for _, r := range pooledSteps {
			d := r - mean
			sqDiff += d * d
			if r < 0 {
				downsideSq += r * r
			}
		}
		std := math.Sqrt(sqDiff / float64(len(pooledSteps)-1))
		if std > 1e-9 {
			rollingSharpe = (mean / std) * math.Sqrt(252.0)
		}
		downsideDev := math.Sqrt(downsideSq / float64(len(pooledSteps)))
		if downsideDev > 1e-9 {
			rollingSortino = (mean / downsideDev) * math.Sqrt(252.0)
		} else if mean > 0 {
			rollingSortino = rollingSharpe * 1.25
		}
	}

	// Sample-maturity factor rewards multi-day consistency (0.775 on Day 1 -> 1.000 on Day 5)
	aegisScore := 0.0
	if totalFills > 0 {
		rawScore := (rollingSharpe * 30.0) + (rollingSortino * 10.0) + (cumReturnPct * 3.5) - (rollingMaxDD * 2.5)
		if rawScore > 0 {
			maturity := math.Min(1.0, 0.70+0.075*float64(daysCount))
			aegisScore = rawScore * maturity
		} else {
			aegisScore = rawScore
		}
	}

	staged := StageEntryInput{
		RunID:           in.RunID,
		SubmissionID:    in.SubmissionID,
		UserID:          in.UserID,
		AegisScore:      math.Round(aegisScore*100) / 100,
		SharpeRatio:     math.Round(rollingSharpe*100) / 100,
		SortinoRatio:    math.Round(rollingSortino*100) / 100,
		TotalReturnPct:  math.Round(cumReturnPct*100) / 100,
		MaxDrawdownPct:  math.Round(rollingMaxDD*100) / 100,
		TotalFills:      totalFills,
		WinRatePct:      math.Round(rollingWinRate*100) / 100,
		BenchmarkTicks:  totalTicks,
		RegimeBreakdown: in.RegimeBreakdown,
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO leaderboard_entries (
			run_id, submission_id, user_id, days_evaluated,
			aegis_score, sharpe_ratio, sortino_ratio, total_return_pct, max_drawdown_pct,
			total_fills, win_rate_pct, benchmark_ticks, regime_breakdown
		) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb)
		ON CONFLICT (run_id, submission_id) DO UPDATE SET
			days_evaluated   = EXCLUDED.days_evaluated,
			aegis_score      = EXCLUDED.aegis_score,
			sharpe_ratio     = EXCLUDED.sharpe_ratio,
			sortino_ratio    = EXCLUDED.sortino_ratio,
			total_return_pct = EXCLUDED.total_return_pct,
			max_drawdown_pct = EXCLUDED.max_drawdown_pct,
			total_fills      = EXCLUDED.total_fills,
			win_rate_pct     = EXCLUDED.win_rate_pct,
			benchmark_ticks  = EXCLUDED.benchmark_ticks,
			regime_breakdown = EXCLUDED.regime_breakdown
	`,
		staged.RunID, staged.SubmissionID, staged.UserID, daysCount,
		staged.AegisScore, staged.SharpeRatio, staged.SortinoRatio, staged.TotalReturnPct, staged.MaxDrawdownPct,
		staged.TotalFills, staged.WinRatePct, staged.BenchmarkTicks, string(regimesJSON),
	)
	return staged, daysCount, err
}

// ============================================================================
// Daily Worker Batch Operations (Idempotent & Atomic)
// ============================================================================

// ClaimEvaluationRun creates or claims a RUNNING batch for evalDate (YYYY-MM-DD).
// Returns (runID, alreadyPublished, error).
func (s *PostgresStore) ClaimEvaluationRun(
	ctx context.Context,
	evalDate string,
	engineVersion string,
	marketSeedHash string,
	forceRerun bool,
) (string, bool, error) {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return "", false, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existingRunID, state string
	err = tx.QueryRow(ctx, `
		SELECT run_id::text, state
		FROM evaluation_runs
		WHERE evaluation_date = $1::date
		FOR UPDATE
	`, evalDate).Scan(&existingRunID, &state)

	if err == nil {
		if state == "PUBLISHED" && !forceRerun {
			return existingRunID, true, nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM submission_daily_results WHERE evaluation_date = $1::date`, evalDate); err != nil {
			return "", false, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM leaderboard_entries WHERE run_id = $1::uuid`, existingRunID); err != nil {
			return "", false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE evaluation_runs
			SET state = 'RUNNING',
				engine_version = $2,
				market_seed_hash = $3,
				submissions_total = 0,
				submissions_completed = 0,
				error_message = NULL,
				started_at = NOW(),
				published_at = NULL
			WHERE run_id = $1::uuid
		`, existingRunID, engineVersion, marketSeedHash); err != nil {
			return "", false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", false, err
		}
		return existingRunID, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}

	var newRunID string
	err = tx.QueryRow(ctx, `
		INSERT INTO evaluation_runs (
			evaluation_date, engine_version, market_seed_hash, state
		) VALUES ($1::date, $2, $3, 'RUNNING')
		RETURNING run_id::text
	`, evalDate, engineVersion, marketSeedHash).Scan(&newRunID)
	if err != nil {
		return "", false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", false, err
	}
	return newRunID, false, nil
}

// ListActiveSubmissionsForDate returns all immutable snapshots eligible for evaluation on evalDate.
func (s *PostgresStore) ListActiveSubmissionsForDate(ctx context.Context, evalDate string) ([]ActiveSubmissionRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			id::text, user_id::text,
			COALESCE(source_strategy_id::text, ''), COALESCE(source_version_id::text, ''),
			strategy_name, description, is_shareable, is_liquidity_provider,
			snapshot_json, snapshot_hash, submitted_at, expires_at, status
		FROM leaderboard_submissions
		WHERE status = 'ACTIVE'
		  AND expires_at > $1::date
		ORDER BY submitted_at ASC
	`, evalDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ActiveSubmissionRecord
	for rows.Next() {
		var r ActiveSubmissionRecord
		var snapRaw []byte
		if err := rows.Scan(
			&r.ID, &r.UserID,
			&r.SourceStrategyID, &r.SourceVersionID,
			&r.StrategyName, &r.Description, &r.IsShareable, &r.IsLiquidityProvider,
			&snapRaw, &r.SnapshotHash, &r.SubmittedAt, &r.ExpiresAt, &r.Status,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(snapRaw, &r.Snapshot); err != nil {
			return nil, fmt.Errorf("corrupt snapshot_json on submission %s: %w", r.ID, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) StageLeaderboardEntry(ctx context.Context, in StageEntryInput) error {
	regimesJSON, err := json.Marshal(in.RegimeBreakdown)
	if err != nil {
		regimesJSON = []byte("[]")
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO leaderboard_entries (
			run_id, submission_id, user_id,
			aegis_score, sharpe_ratio, sortino_ratio, total_return_pct, max_drawdown_pct,
			total_fills, win_rate_pct, benchmark_ticks, regime_breakdown
		) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb)
		ON CONFLICT (run_id, submission_id) DO UPDATE SET
			aegis_score      = EXCLUDED.aegis_score,
			sharpe_ratio     = EXCLUDED.sharpe_ratio,
			sortino_ratio    = EXCLUDED.sortino_ratio,
			total_return_pct = EXCLUDED.total_return_pct,
			max_drawdown_pct = EXCLUDED.max_drawdown_pct,
			total_fills      = EXCLUDED.total_fills,
			win_rate_pct     = EXCLUDED.win_rate_pct,
			benchmark_ticks  = EXCLUDED.benchmark_ticks,
			regime_breakdown = EXCLUDED.regime_breakdown
	`,
		in.RunID, in.SubmissionID, in.UserID,
		in.AegisScore, in.SharpeRatio, in.SortinoRatio, in.TotalReturnPct, in.MaxDrawdownPct,
		in.TotalFills, in.WinRatePct, in.BenchmarkTicks, string(regimesJSON),
	)
	return err
}

// PublishEvaluationRun atomically marks the batch PUBLISHED and expires submissions past their 5-day window.
func (s *PostgresStore) PublishEvaluationRun(ctx context.Context, runID string, evalDate string, totalCount int) (expiredCount int64, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE leaderboard_submissions
		SET status = 'EXPIRED', superseded_at = NOW()
		WHERE status = 'ACTIVE'
		  AND expires_at <= ($1::date + INTERVAL '1 day')
	`, evalDate)
	if err != nil {
		return 0, err
	}
	expiredCount = tag.RowsAffected()

	if _, err := tx.Exec(ctx, `
		UPDATE evaluation_runs
		SET state = 'PUBLISHED',
			submissions_total = $2,
			submissions_completed = $2,
			published_at = NOW()
		WHERE run_id = $1::uuid
	`, runID, totalCount); err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return expiredCount, nil
}

func (s *PostgresStore) FailEvaluationRun(ctx context.Context, runID string, errMsg string) {
	_, _ = s.pool.Exec(ctx, `
		UPDATE evaluation_runs
		SET state = 'FAILED', error_message = $2
		WHERE run_id = $1::uuid
	`, runID, errMsg)
}

// ForkSubmissionAsBlackBox clones the frozen snapshot of a ranked leaderboard submission
// into the caller's catalog with is_code_hidden = TRUE (source code stays sealed).
func (s *PostgresStore) ForkSubmissionAsBlackBox(
	ctx context.Context,
	callerUserID string,
	submissionID string,
	customName string,
) (newStrategyID string, newVersionID string, err error) {
	if err := s.EnsureProductionLeaderboardSchema(ctx); err != nil {
		return "", "", err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var origOwnerID, origStratID, origVerID, origName, origDesc string
	var isShareable, isLP bool
	var snapRaw []byte

	err = tx.QueryRow(ctx, `
		SELECT
			user_id::text, COALESCE(source_strategy_id::text, ''), COALESCE(source_version_id::text, ''),
			strategy_name, description, is_shareable, is_liquidity_provider, snapshot_json
		FROM leaderboard_submissions
		WHERE id = $1::uuid
	`, submissionID).Scan(
		&origOwnerID, &origStratID, &origVerID,
		&origName, &origDesc, &isShareable, &isLP, &snapRaw,
	)
	if err != nil {
		return "", "", fmt.Errorf("leaderboard submission not found")
	}
	if origOwnerID == callerUserID {
		return "", "", fmt.Errorf("you already own this strategy")
	}
	if !isShareable {
		return "", "", fmt.Errorf("author has not enabled black-box sharing for this submission")
	}

	var snap FrozenSubmissionSnapshot
	if err := json.Unmarshal(snapRaw, &snap); err != nil || len(snap.DSLSource) == 0 {
		return "", "", fmt.Errorf("frozen snapshot payload is invalid")
	}
	schemaBytes, _ := json.Marshal(snap.ParamSchema)

	forkName := customName
	if forkName == "" {
		forkName = origName + " (Black-Box Fork)"
	}

	var srcStratParam any = nil
	if origStratID != "" {
		srcStratParam = origStratID
	}
	var srcVerParam any = nil
	if origVerID != "" {
		srcVerParam = origVerID
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO strategies (
			owner_id, name, description, is_shareable,
			forked_from_strategy_id, forked_from_version_id, is_code_hidden
		) VALUES ($1::uuid, $2, $3, FALSE, $4::uuid, $5::uuid, TRUE)
		RETURNING id::text
	`, callerUserID, forkName, origDesc, srcStratParam, srcVerParam).Scan(&newStrategyID)
	if err != nil {
		return "", "", err
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (
			strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider
		) VALUES ($1::uuid, 1, $2::jsonb, $3::jsonb, $4)
		RETURNING id::text
	`, newStrategyID, string(snap.DSLSource), string(schemaBytes), isLP).Scan(&newVersionID)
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
