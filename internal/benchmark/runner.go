package benchmark

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

type JobStatus string

const (
	StatusQueued    JobStatus = "QUEUED"
	StatusRunning   JobStatus = "RUNNING"
	StatusCompleted JobStatus = "COMPLETED"
	StatusFailed    JobStatus = "FAILED"
)

type BenchmarkJob struct {
	ID           string     `json:"jobId"`
	StrategyID   string     `json:"strategyId"`
	VersionID    string     `json:"versionId"`
	OwnerID      string     `json:"ownerId"`
	StrategyName string     `json:"strategyName"`
	Status       JobStatus  `json:"status"`
	ProgressPct  int        `json:"progressPct"`
	CurrentStage string     `json:"currentStage"`
	Error        string     `json:"error,omitempty"`
	AegisScore   float64    `json:"aegisScore,omitempty"`
	SharpeRatio  float64    `json:"sharpeRatio,omitempty"`
	ReturnPct    float64    `json:"returnPct,omitempty"`
	MaxDrawdown  float64    `json:"maxDrawdownPct,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	CompletedAt  *time.Time `json:"completedAt,omitempty"`
}

type RegimeSpec struct {
	Name     string
	Seed     uint64
	Ticks    uint64
	P0Rupees float64
	VolScale float64
}

type RegimeSimOutcome struct {
	EquityCurve []float64 // MTM equity sampled every 10 ticks
	InitialCap  float64
	TotalFills  uint64
}

// RegimeExecutor executes a single deterministic benchmark regime for the candidate strategy
// against the standardized institutional/retail/MM market society.
type RegimeExecutor func(
	ctx context.Context,
	regime RegimeSpec,
	candidate *agents.CompiledCustomStrategy,
) (RegimeSimOutcome, error)

var CanonicalRegimes = []RegimeSpec{
	{Name: "Mean-Reverting Range", Seed: 101, Ticks: 1500, P0Rupees: 250.0, VolScale: 1.0},
	{Name: "Trending Breakout", Seed: 202, Ticks: 1500, P0Rupees: 250.0, VolScale: 1.35},
	{Name: "Volatility Liquidity Shock", Seed: 303, Ticks: 1500, P0Rupees: 250.0, VolScale: 1.9},
}

type Runner struct {
	store    *store.PostgresStore
	executor RegimeExecutor
	queue    chan string

	mu   sync.RWMutex
	jobs map[string]*BenchmarkJob
}

func NewRunner(pgStore *store.PostgresStore, executor RegimeExecutor) *Runner {
	r := &Runner{
		store:    pgStore,
		executor: executor,
		queue:    make(chan string, 64),
		jobs:     make(map[string]*BenchmarkJob),
	}
	go r.workerLoop()
	return r
}

func (r *Runner) Submit(ownerID, strategyID, versionID, strategyName string) (*BenchmarkJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, existing := range r.jobs {
		if existing.VersionID == versionID &&
			(existing.Status == StatusQueued || existing.Status == StatusRunning) {
			return existing, nil
		}
	}

	jobID := fmt.Sprintf("bm-%d", time.Now().UnixNano())
	job := &BenchmarkJob{
		ID:           jobID,
		StrategyID:   strategyID,
		VersionID:    versionID,
		OwnerID:      ownerID,
		StrategyName: strategyName,
		Status:       StatusQueued,
		ProgressPct:  0,
		CurrentStage: "Queued for Total Market Suite",
		CreatedAt:    time.Now(),
	}
	r.jobs[jobID] = job

	select {
	case r.queue <- jobID:
		return job, nil
	default:
		delete(r.jobs, jobID)
		return nil, fmt.Errorf("benchmark queue is full; try again shortly")
	}
}

func (r *Runner) ActiveJobsForUser(ownerID string) []*BenchmarkJob {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []*BenchmarkJob
	cutoff := time.Now().Add(-5 * time.Minute)
	for _, j := range r.jobs {
		if j.OwnerID == ownerID && (j.CompletedAt == nil || j.CompletedAt.After(cutoff)) {
			copyJob := *j
			out = append(out, &copyJob)
		}
	}
	return out
}

func (r *Runner) workerLoop() {
	for jobID := range r.queue {
		r.runJob(jobID)
	}
}

func (r *Runner) runJob(jobID string) {
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	if !ok {
		r.mu.Unlock()
		return
	}
	job.Status = StatusRunning
	job.ProgressPct = 10
	job.CurrentStage = "Compiling AegisScript bytecode..."
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	ver, strat, err := r.store.ResolveExecutableVersion(ctx, job.OwnerID, job.VersionID, "own")
	if err != nil {
		r.failJob(jobID, fmt.Sprintf("resolve strategy: %v", err))
		return
	}

	bounds := make([]agents.DSLParamBound, len(ver.ParamSchema))
	for i, p := range ver.ParamSchema {
		bounds[i] = agents.DSLParamBound{
			Key:        p.Key,
			Label:      p.Label,
			Unit:       p.Unit,
			Kind:       p.Kind,
			Step:       p.Step,
			DefaultMin: p.DefaultMin,
			DefaultMax: p.DefaultMax,
			AbsMin:     p.AbsMin,
			AbsMax:     p.AbsMax,
		}
	}

	compiled, err := agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
		VersionID:           ver.ID,
		StrategyID:          strat.ID,
		StrategyName:        strat.Name,
		VersionNum:          ver.VersionNum,
		DSLSource:           ver.DSLSource,
		ParamSchema:         bounds,
		IsLiquidityProvider: ver.IsLiquidityProvider,
	})
	if err != nil {
		r.failJob(jobID, fmt.Sprintf("compile error: %v", err))
		return
	}

	var regimeResults []store.RegimeResult
	var totalSharpe, totalReturn, worstDrawdown float64
	var totalFills uint64
	var totalTicks int
	var positiveSteps, totalSteps int

	for idx, reg := range CanonicalRegimes {
		r.updateProgress(jobID, 20+idx*25, fmt.Sprintf("Simulating Regime %d/3: %s", idx+1, reg.Name))

		outcome, err := r.executor(ctx, reg, compiled)
		if err != nil {
			r.failJob(jobID, fmt.Sprintf("regime %q failed: %v", reg.Name, err))
			return
		}

		retPct, sharpe, maxDD, pos, steps := evaluateEquityCurve(outcome.EquityCurve, outcome.InitialCap, outcome.TotalFills)
		regimeResults = append(regimeResults, store.RegimeResult{
			RegimeName:  reg.Name,
			ReturnPct:   retPct,
			SharpeRatio: sharpe,
			MaxDrawdown: maxDD,
			Fills:       outcome.TotalFills,
		})

		totalSharpe += sharpe
		totalReturn += retPct
		if maxDD > worstDrawdown {
			worstDrawdown = maxDD
		}
		totalFills += outcome.TotalFills
		totalTicks += int(reg.Ticks)
		positiveSteps += pos
		totalSteps += steps
	}

	n := float64(len(CanonicalRegimes))
	avgSharpe := totalSharpe / n
	avgReturn := totalReturn / n
	winRate := 0.0
	if totalSteps > 0 {
		winRate = (float64(positiveSteps) / float64(totalSteps)) * 100.0
	}

	// Composite Aegis Score rewards risk-adjusted alpha, penalizes tail drawdown, and requires fills
	aegisScore := 0.0
	if totalFills > 0 {
		aegisScore = (avgSharpe * 35.0) + (avgReturn * 4.0) - (worstDrawdown * 2.5)
	}

	if err := r.store.UpsertLeaderboardScore(ctx, store.UpsertBenchmarkScoreInput{
		StrategyID:      job.StrategyID,
		VersionID:       job.VersionID,
		OwnerID:         job.OwnerID,
		AegisScore:      round2(aegisScore),
		SharpeRatio:     round2(avgSharpe),
		TotalReturnPct:  round2(avgReturn),
		MaxDrawdownPct:  round2(worstDrawdown),
		TotalFills:      int64(totalFills),
		WinRatePct:      round2(winRate),
		BenchmarkTicks:  totalTicks,
		RegimeBreakdown: regimeResults,
	}); err != nil {
		r.failJob(jobID, fmt.Sprintf("save leaderboard entry: %v", err))
		return
	}

	now := time.Now()
	r.mu.Lock()
	job.Status = StatusCompleted
	job.ProgressPct = 100
	job.CurrentStage = "Ranked on Global Leaderboard"
	job.AegisScore = round2(aegisScore)
	job.SharpeRatio = round2(avgSharpe)
	job.ReturnPct = round2(avgReturn)
	job.MaxDrawdown = round2(worstDrawdown)
	job.CompletedAt = &now
	r.mu.Unlock()
}

func (r *Runner) updateProgress(jobID string, pct int, stage string) {
	r.mu.Lock()
	if j, ok := r.jobs[jobID]; ok {
		j.ProgressPct = pct
		j.CurrentStage = stage
	}
	r.mu.Unlock()
}

func (r *Runner) failJob(jobID, msg string) {
	now := time.Now()
	r.mu.Lock()
	if j, ok := r.jobs[jobID]; ok {
		j.Status = StatusFailed
		j.Error = msg
		j.CompletedAt = &now
	}
	r.mu.Unlock()
}

func evaluateEquityCurve(curve []float64, initialCap float64, fills uint64) (retPct, sharpe, maxDDPct float64, posSteps, totalSteps int) {
	if len(curve) < 2 || initialCap <= 0 {
		return 0, 0, 0, 0, 0
	}

	finalEq := curve[len(curve)-1]
	retPct = ((finalEq - initialCap) / initialCap) * 100.0

	peak := initialCap
	var returns []float64
	for i := 1; i < len(curve); i++ {
		if curve[i] > peak {
			peak = curve[i]
		}
		dd := ((peak - curve[i]) / peak) * 100.0
		if dd > maxDDPct {
			maxDDPct = dd
		}
		if curve[i-1] > 0 {
			r := (curve[i] - curve[i-1]) / curve[i-1]
			returns = append(returns, r)
			totalSteps++
			if r > 0 {
				posSteps++
			}
		}
	}

	if fills == 0 || len(returns) < 2 {
		return retPct, 0, maxDDPct, posSteps, totalSteps
	}

	var sum float64
	for _, r := range returns {
		sum += r
	}
	mean := sum / float64(len(returns))

	var sqDiff float64
	for _, r := range returns {
		d := r - mean
		sqDiff += d * d
	}
	std := math.Sqrt(sqDiff / float64(len(returns)-1))
	if std > 1e-9 {
		sharpe = (mean / std) * math.Sqrt(252.0)
	}
	return retPct, sharpe, maxDDPct, posSteps, totalSteps
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}
