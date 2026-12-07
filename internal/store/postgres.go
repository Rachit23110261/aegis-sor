package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/001_init.sql
var initMigrationSQL string

var uuidRegex = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isValidUUID(s string) bool {
	return uuidRegex.MatchString(s)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

// ResolveExecutableVersion verifies that callerUserID is authorized to run versionID
// (either as the owner, or as a black-box opponent when is_shareable = true).
func (s *PostgresStore) ResolveExecutableVersion(
	ctx context.Context,
	callerUserID string,
	versionID string,
	visibility string,
) (*StrategyVersion, *Strategy, error) {
	if !isValidUUID(versionID) {
		return nil, nil, fmt.Errorf("%w: invalid version id", ErrInvalidInput)
	}

	var v StrategyVersion
	var st Strategy
	var paramSchemaBytes []byte

	err := s.pool.QueryRow(ctx, `
		SELECT
			sv.id, sv.strategy_id, sv.version_num, sv.dsl_source, sv.param_schema, sv.is_liquidity_provider, sv.created_at,
			st.id, st.owner_id, st.name, st.description, st.is_shareable,
			st.champion_version_id, st.created_at, st.updated_at
		FROM strategy_versions sv
		JOIN strategies st ON st.id = sv.strategy_id
		WHERE sv.id = $1
	`, versionID).Scan(
		&v.ID, &v.StrategyID, &v.VersionNum, &v.DSLSource, &paramSchemaBytes, &v.IsLiquidityProvider, &v.CreatedAt,
		&st.ID, &st.OwnerID, &st.Name, &st.Description, &st.IsShareable,
		&st.ChampionVersionID, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("store: strategy version %q not found: %w", versionID, err)
	}

	if err := json.Unmarshal(paramSchemaBytes, &v.ParamSchema); err != nil {
		return nil, nil, fmt.Errorf("store: invalid param_schema on version %q: %w", versionID, err)
	}

	isOwner := callerUserID != "" && st.OwnerID == callerUserID
	if visibility == "blackbox" {
		if !st.IsShareable && !isOwner {
			return nil, nil, fmt.Errorf("store: strategy %q is not shared for black-box execution", st.Name)
		}
	} else if !isOwner && !st.IsShareable {
		return nil, nil, fmt.Errorf("store: unauthorized access to strategy version %q", versionID)
	}

	return &v, &st, nil
}

func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("store: parse database url: %w", err)
	}
	cfg.MaxConns = 16
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping postgres: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

func (s *PostgresStore) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

func (s *PostgresStore) Migrate(ctx context.Context) error {
	migCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	if _, err := s.pool.Exec(migCtx, initMigrationSQL); err != nil {
		return fmt.Errorf("store: run migration 001_init.sql: %w", err)
	}
	return nil
}

// ============================================================================
// Users & Sessions
// ============================================================================

func (s *PostgresStore) EnsureDevUser(ctx context.Context) (*User, error) {
	return s.UpsertGoogleUser(ctx, "dev-local-sub", "dev@localhost", "local_quant", "")
}

func (s *PostgresStore) UpsertGoogleUser(ctx context.Context, googleSub, email, displayName, avatarURL string) (*User, error) {
	if strings.TrimSpace(googleSub) == "" || strings.TrimSpace(email) == "" {
		return nil, fmt.Errorf("%w: missing google_sub or email", ErrInvalidInput)
	}

	// Fast path: existing user
	var u User
	err := s.pool.QueryRow(ctx, `
		UPDATE users
		SET email = $2,
		    avatar_url = CASE WHEN $3 <> '' THEN $3 ELSE avatar_url END
		WHERE google_sub = $1
		RETURNING id, google_sub, email, username, avatar_url, created_at
	`, googleSub, email, avatarURL).Scan(&u.ID, &u.GoogleSub, &u.Email, &u.Username, &u.AvatarURL, &u.CreatedAt)
	if err == nil {
		return &u, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	baseHandle := sanitizeUsername(displayName)
	if baseHandle == "" {
		baseHandle = sanitizeUsername(strings.Split(email, "@")[0])
	}
	if baseHandle == "" {
		baseHandle = "trader"
	}

	for attempt := 0; attempt < 8; attempt++ {
		candidate := baseHandle
		if attempt > 0 {
			var suffix [2]byte
			_, _ = rand.Read(suffix[:])
			candidate = fmt.Sprintf("%s_%s", baseHandle, hex.EncodeToString(suffix[:]))
		}

		err = s.pool.QueryRow(ctx, `
			INSERT INTO users (google_sub, email, username, avatar_url)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (google_sub) DO UPDATE
				SET email = EXCLUDED.email
			RETURNING id, google_sub, email, username, avatar_url, created_at
		`, googleSub, email, candidate, avatarURL).Scan(&u.ID, &u.GoogleSub, &u.Email, &u.Username, &u.AvatarURL, &u.CreatedAt)
		if err == nil {
			return &u, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			continue // Username collision; retry with suffix
		}
		return nil, err
	}

	return nil, fmt.Errorf("store: unable to allocate unique username")
}

func sanitizeUsername(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '.' {
			b.WriteRune('_')
		}
		if b.Len() >= 20 {
			break
		}
	}
	return strings.Trim(b.String(), "_")
}

func hashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func (s *PostgresStore) CreateSession(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	if !isValidUUID(userID) {
		return "", fmt.Errorf("%w: invalid user id", ErrInvalidInput)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw[:])
	expiresAt := time.Now().Add(ttl)

	_, err := s.pool.Exec(ctx, `
		INSERT INTO user_sessions (token_hash, user_id, expires_at)
		VALUES ($1, $2, $3)
	`, hashToken(token), userID, expiresAt)
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *PostgresStore) GetUserBySessionToken(ctx context.Context, rawToken string) (*User, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, ErrNotFound
	}
	var u User
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.google_sub, u.email, u.username, u.avatar_url, u.created_at
		FROM user_sessions sess
		JOIN users u ON u.id = sess.user_id
		WHERE sess.token_hash = $1 AND sess.expires_at > NOW()
	`, hashToken(rawToken)).Scan(&u.ID, &u.GoogleSub, &u.Email, &u.Username, &u.AvatarURL, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *PostgresStore) DeleteSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM user_sessions WHERE token_hash = $1`, hashToken(rawToken))
	return err
}

// ============================================================================
// Strategy Validation & CRUD
// ============================================================================

func validateParamSchema(schema []ParamSpec) error {
	if len(schema) > 24 {
		return fmt.Errorf("%w: maximum 24 tunable parameters allowed", ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(schema))
	for _, p := range schema {
		key := strings.TrimSpace(p.Key)
		if key == "" {
			return fmt.Errorf("%w: parameter key cannot be empty", ErrInvalidInput)
		}
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: duplicate parameter key %q", ErrInvalidInput, key)
		}
		seen[key] = struct{}{}

		if p.Kind != "int" && p.Kind != "float" {
			return fmt.Errorf("%w: parameter %q kind must be 'int' or 'float'", ErrInvalidInput, key)
		}
		vals := []float64{p.Step, p.DefaultMin, p.DefaultMax, p.AbsMin, p.AbsMax}
		for _, v := range vals {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("%w: parameter %q contains non-finite bound", ErrInvalidInput, key)
			}
		}
		if p.AbsMax < p.AbsMin {
			return fmt.Errorf("%w: parameter %q absMax < absMin", ErrInvalidInput, key)
		}
		if p.DefaultMin < p.AbsMin || p.DefaultMax > p.AbsMax || p.DefaultMax < p.DefaultMin {
			return fmt.Errorf("%w: parameter %q default range [%v, %v] outside hard bounds [%v, %v]",
				ErrInvalidInput, key, p.DefaultMin, p.DefaultMax, p.AbsMin, p.AbsMax)
		}
	}
	return nil
}

func validateDSLPayload(raw json.RawMessage) error {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) < 2 || trimmed[0] != '{' || !json.Valid(raw) {
		return fmt.Errorf("%w: dslSource must be a valid JSON object", ErrInvalidInput)
	}
	if len(raw) > 64*1024 {
		return fmt.Errorf("%w: dslSource exceeds 64KB limit", ErrInvalidInput)
	}
	return nil
}

func (s *PostgresStore) CreateStrategy(
	ctx context.Context,
	ownerID, name, description string,
	isShareable bool,
	dslSource json.RawMessage,
	paramSchema []ParamSpec,
	isLP bool,
) (*StrategyWithVersions, error) {
	if !isValidUUID(ownerID) {
		return nil, fmt.Errorf("%w: invalid owner id", ErrInvalidInput)
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return nil, fmt.Errorf("%w: strategy name must be 1..80 characters", ErrInvalidInput)
	}
	if err := validateDSLPayload(dslSource); err != nil {
		return nil, err
	}
	if err := validateParamSchema(paramSchema); err != nil {
		return nil, err
	}
	schemaBytes, err := json.Marshal(paramSchema)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var st StrategyWithVersions
	err = tx.QueryRow(ctx, `
		INSERT INTO strategies (owner_id, name, description, is_shareable)
		VALUES ($1, $2, $3, $4)
		RETURNING id, owner_id, name, description, is_shareable, created_at, updated_at
	`, ownerID, name, strings.TrimSpace(description), isShareable).Scan(
		&st.ID, &st.OwnerID, &st.Name, &st.Description, &st.IsShareable, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	var v StrategyVersion
	var rawSchema []byte
	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider)
		VALUES ($1, 1, $2::jsonb, $3::jsonb, $4)
		RETURNING id, strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider, created_at
	`, st.ID, []byte(dslSource), schemaBytes, isLP).Scan(
		&v.ID, &v.StrategyID, &v.VersionNum, &v.DSLSource, &rawSchema, &v.IsLiquidityProvider, &v.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawSchema, &v.ParamSchema)

	// Set v1 as default champion version for leaderboard participation
	if _, err := tx.Exec(ctx, `
		UPDATE strategies SET champion_version_id = $1 WHERE id = $2
	`, v.ID, st.ID); err != nil {
		return nil, err
	}
	st.ChampionVersionID = &v.ID
	st.Versions = []StrategyVersion{v}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *PostgresStore) CreateStrategyVersion(
	ctx context.Context,
	ownerID, strategyID string,
	dslSource json.RawMessage,
	paramSchema []ParamSpec,
	isLP bool,
) (*StrategyVersion, error) {
	if !isValidUUID(ownerID) || !isValidUUID(strategyID) {
		return nil, fmt.Errorf("%w: invalid id", ErrInvalidInput)
	}
	if err := validateDSLPayload(dslSource); err != nil {
		return nil, err
	}
	if err := validateParamSchema(paramSchema); err != nil {
		return nil, err
	}
	schemaBytes, err := json.Marshal(paramSchema)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var actualOwner string
	err = tx.QueryRow(ctx, `
		SELECT owner_id FROM strategies WHERE id = $1 FOR UPDATE
	`, strategyID).Scan(&actualOwner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if actualOwner != ownerID {
		return nil, ErrForbidden
	}

	var nextVer int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(version_num), 0) + 1
		FROM strategy_versions
		WHERE strategy_id = $1
	`, strategyID).Scan(&nextVer)
	if err != nil {
		return nil, err
	}

	var v StrategyVersion
	var rawSchema []byte
	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider)
		VALUES ($1, $2, $3::jsonb, $4::jsonb, $5)
		RETURNING id, strategy_id, version_num, dsl_source, param_schema, is_liquidity_provider, created_at
	`, strategyID, nextVer, []byte(dslSource), schemaBytes, isLP).Scan(
		&v.ID, &v.StrategyID, &v.VersionNum, &v.DSLSource, &rawSchema, &v.IsLiquidityProvider, &v.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawSchema, &v.ParamSchema)

	if _, err := tx.Exec(ctx, `
		UPDATE strategies SET updated_at = NOW() WHERE id = $1
	`, strategyID); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *PostgresStore) UpdateStrategyMeta(
	ctx context.Context,
	ownerID, strategyID string,
	name, description *string,
	isShareable *bool,
) error {
	if !isValidUUID(ownerID) || !isValidUUID(strategyID) {
		return fmt.Errorf("%w: invalid id", ErrInvalidInput)
	}

	var actualOwner string
	err := s.pool.QueryRow(ctx, `SELECT owner_id FROM strategies WHERE id = $1`, strategyID).Scan(&actualOwner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if actualOwner != ownerID {
		return ErrForbidden
	}

	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" || len(trimmed) > 80 {
			return fmt.Errorf("%w: name must be 1..80 characters", ErrInvalidInput)
		}
		name = &trimmed
	}
	if description != nil {
		trimmed := strings.TrimSpace(*description)
		description = &trimmed
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE strategies
		SET name         = COALESCE($2, name),
		    description  = COALESCE($3, description),
		    is_shareable = COALESCE($4, is_shareable),
		    updated_at   = NOW()
		WHERE id = $1
	`, strategyID, name, description, isShareable)
	return err
}

func (s *PostgresStore) SetChampionVersion(ctx context.Context, ownerID, strategyID, versionID string) error {
	if !isValidUUID(ownerID) || !isValidUUID(strategyID) || !isValidUUID(versionID) {
		return fmt.Errorf("%w: invalid id", ErrInvalidInput)
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE strategies s
		SET champion_version_id = $3, updated_at = NOW()
		FROM strategy_versions sv
		WHERE s.id = $1
		  AND s.owner_id = $2
		  AND sv.id = $3
		  AND sv.strategy_id = s.id
	`, strategyID, ownerID, versionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteStrategy(ctx context.Context, ownerID, strategyID string) error {
	if !isValidUUID(ownerID) || !isValidUUID(strategyID) {
		return fmt.Errorf("%w: invalid id", ErrInvalidInput)
	}
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM strategies WHERE id = $1 AND owner_id = $2
	`, strategyID, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ============================================================================
// Catalog & Black-Box Boundary Enforcement
// ============================================================================

func (s *PostgresStore) GetStrategyCatalog(ctx context.Context, userID string) (*StrategyCatalog, error) {
	if !isValidUUID(userID) {
		return nil, fmt.Errorf("%w: invalid user id", ErrInvalidInput)
	}

	catalog := &StrategyCatalog{
		Builtin:           agents.ListRegisteredStrategies(),
		Mine:              make([]StrategyWithVersions, 0),
		BlackboxOpponents: make([]BlackboxOpponent, 0),
	}

	// 1. Load user's own strategies (with full DSL source)
	stratRows, err := s.pool.Query(ctx, `
		SELECT id, owner_id, name, description, is_shareable, champion_version_id, created_at, updated_at
		FROM strategies
		WHERE owner_id = $1
		ORDER BY updated_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer stratRows.Close()

	byID := make(map[string]int)
	for stratRows.Next() {
		var st StrategyWithVersions
		st.Versions = make([]StrategyVersion, 0)
		if err := stratRows.Scan(
			&st.ID, &st.OwnerID, &st.Name, &st.Description, &st.IsShareable,
			&st.ChampionVersionID, &st.CreatedAt, &st.UpdatedAt,
		); err != nil {
			return nil, err
		}
		byID[st.ID] = len(catalog.Mine)
		catalog.Mine = append(catalog.Mine, st)
	}
	if err := stratRows.Err(); err != nil {
		return nil, err
	}

	if len(catalog.Mine) > 0 {
		verRows, err := s.pool.Query(ctx, `
			SELECT sv.id, sv.strategy_id, sv.version_num, sv.dsl_source, sv.param_schema, sv.is_liquidity_provider, sv.created_at
			FROM strategy_versions sv
			JOIN strategies s ON s.id = sv.strategy_id
			WHERE s.owner_id = $1
			ORDER BY sv.version_num DESC
		`, userID)
		if err != nil {
			return nil, err
		}
		defer verRows.Close()

		for verRows.Next() {
			var v StrategyVersion
			var rawSchema []byte
			if err := verRows.Scan(
				&v.ID, &v.StrategyID, &v.VersionNum, &v.DSLSource, &rawSchema, &v.IsLiquidityProvider, &v.CreatedAt,
			); err != nil {
				return nil, err
			}
			_ = json.Unmarshal(rawSchema, &v.ParamSchema)
			if idx, ok := byID[v.StrategyID]; ok {
				catalog.Mine[idx].Versions = append(catalog.Mine[idx].Versions, v)
			}
		}
		if err := verRows.Err(); err != nil {
			return nil, err
		}
	}

	// 2. Load shareable opponent strategies (latest version only, DSL source NEVER selected)
	oppRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (s.id)
			s.id,
			sv.id,
			sv.version_num,
			s.name,
			s.description,
			u.username,
			sv.param_schema,
			sv.is_liquidity_provider,
			s.updated_at
		FROM strategies s
		JOIN users u ON u.id = s.owner_id
		JOIN strategy_versions sv ON sv.strategy_id = s.id
		WHERE s.is_shareable = TRUE
		  AND s.owner_id <> $1
		ORDER BY s.id, sv.version_num DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer oppRows.Close()

	for oppRows.Next() {
		var opp BlackboxOpponent
		var rawSchema []byte
		if err := oppRows.Scan(
			&opp.StrategyID,
			&opp.LatestVersionID,
			&opp.VersionNum,
			&opp.Name,
			&opp.Description,
			&opp.OwnerUsername,
			&rawSchema,
			&opp.IsLiquidityProvider,
			&opp.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawSchema, &opp.ParamSchema)
		catalog.BlackboxOpponents = append(catalog.BlackboxOpponents, opp)
	}
	if err := oppRows.Err(); err != nil {
		return nil, err
	}

	return catalog, nil
}
