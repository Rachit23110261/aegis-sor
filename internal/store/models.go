package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
)

var (
	ErrNotFound     = errors.New("store: record not found")
	ErrForbidden    = errors.New("store: access denied")
	ErrInvalidInput = errors.New("store: invalid input")
)

type User struct {
	ID        string    `json:"id"`
	GoogleSub string    `json:"-"`
	Email     string    `json:"email"`
	Username  string    `json:"username"`
	AvatarURL string    `json:"avatarUrl"`
	CreatedAt time.Time `json:"createdAt"`
}

// ParamSpec extends StrategyParamSpec with hard [AbsMin, AbsMax] safety clamps
// enforced whenever any user configures a cohort using this strategy.
type ParamSpec struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	Unit       string  `json:"unit"`
	Kind       string  `json:"kind"` // "int" or "float"
	Step       float64 `json:"step"`
	DefaultMin float64 `json:"defaultMin"`
	DefaultMax float64 `json:"defaultMax"`
	AbsMin     float64 `json:"absMin"`
	AbsMax     float64 `json:"absMax"`
}

type Strategy struct {
	ID                  string    `json:"id"`
	OwnerID             string    `json:"ownerId"`
	Name                string    `json:"name"`
	Description         string    `json:"description"`
	IsShareable         bool      `json:"isShareable"`
	ChampionVersionID   *string   `json:"championVersionId"`
	ActiveVersionID     *string   `json:"activeVersionId"`
	IsLiquidityProvider bool      `json:"isLiquidityProvider"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// StrategyVersion is an immutable snapshot returned only to the strategy owner.
type StrategyVersion struct {
	ID                  string          `json:"id"`
	StrategyID          string          `json:"strategyId"`
	VersionNum          int             `json:"versionNum"`
	DSLSource           json.RawMessage `json:"dslSource"`
	ParamSchema         []ParamSpec     `json:"paramSchema"`
	IsLiquidityProvider bool            `json:"isLiquidityProvider"`
	CreatedAt           time.Time       `json:"createdAt"`
}

type StrategyWithVersions struct {
	ID                string            `json:"id"`
	OwnerID           string            `json:"ownerId"`
	Name              string            `json:"name"`
	Description       string            `json:"description"`
	IsShareable       bool              `json:"isShareable"`
	ChampionVersionID *string           `json:"championVersionId"`
	CreatedAt         time.Time         `json:"createdAt"`
	UpdatedAt         time.Time         `json:"updatedAt"`
	Versions          []StrategyVersion `json:"versions"`
}

// BlackboxOpponent is exposed to other users for testing against hidden alphas.
// It intentionally omits DSLSource.
type BlackboxOpponent struct {
	StrategyID          string      `json:"strategyId"`
	LatestVersionID     string      `json:"latestVersionId"`
	VersionNum          int         `json:"versionNum"`
	Name                string      `json:"name"`
	Description         string      `json:"description"`
	OwnerUsername       string      `json:"ownerUsername"`
	ParamSchema         []ParamSpec `json:"paramSchema"`
	IsLiquidityProvider bool        `json:"isLiquidityProvider"`
	UpdatedAt           time.Time   `json:"updatedAt"`
}

// StrategyCatalog powers the frontend Cohort Builder and Alpha Studio.
type StrategyCatalog struct {
	Builtin           []agents.StrategyDescriptor `json:"builtin"`
	Mine              []StrategyWithVersions      `json:"mine"`
	BlackboxOpponents []BlackboxOpponent          `json:"blackboxOpponents"`
}

// ExecutableVersionSpec is loaded exclusively on the backend by SpawnSociety
// to compile and instantiate either an owned or black-box strategy version.
type ExecutableVersionSpec struct {
	VersionID           string
	StrategyID          string
	StrategyName        string
	OwnerID             string
	VersionNum          int
	DSLSource           json.RawMessage
	ParamSchema         []ParamSpec
	IsLiquidityProvider bool
}
