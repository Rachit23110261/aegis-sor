package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/benchmark"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

func main() {
	loadDotEnv(".env")
	loadDotEnv(filepath.Join("web", ".env.local"))

	defaultDB := os.Getenv("WORKER_DATABASE_URL")
	if defaultDB == "" {
		defaultDB = os.Getenv("DATABASE_URL")
	}
	if defaultDB == "" {
		defaultDB = "postgres://aegis_worker:aegis_worker_dev_password@127.0.0.1:15432/aegis_sor?sslmode=disable"
	}

	v1Addr := flag.String("v1", "127.0.0.1:9201", "Isolated worker Venue 1 matching engine address")
	v2Addr := flag.String("v2", "127.0.0.1:9202", "Isolated worker Venue 2 matching engine address")
	v3Addr := flag.String("v3", "127.0.0.1:9203", "Isolated worker Venue 3 matching engine address")
	spawnEngines := flag.Bool("spawn-engines", true, "Automatically spawn isolated C++ matching engines for the batch")
	engineBin := flag.String("engine-bin", "", "Path to matching_engine binary (auto-detected if empty)")

	defaultDate := time.Now().UTC().Format("2006-01-02")
	evalDate := flag.String("date", defaultDate, "Evaluation date in YYYY-MM-DD format")
	dbURL := flag.String("db", defaultDB, "PostgreSQL connection URL (overrides DATABASE_URL)")
	force := flag.Bool("force", false, "Re-evaluate even if evaluation_date is already PUBLISHED")
	flag.Parse()

	if _, err := time.Parse("2006-01-02", *evalDate); err != nil {
		log.Fatalf("invalid --date %q (expected YYYY-MM-DD): %v", *evalDate, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	pgStore, err := store.NewPostgresStore(ctx, *dbURL)
	if err != nil {
		log.Fatalf("postgres connect failed (pass --db or set DATABASE_URL): %v", err)
	}
	defer pgStore.Close()

	seedHash := benchmark.ComputeDailyMarketSeedHash(*evalDate)
	runID, alreadyPublished, err := pgStore.ClaimEvaluationRun(
		ctx,
		*evalDate,
		benchmark.EngineVersion,
		seedHash,
		*force,
	)
	if err != nil {
		log.Fatalf("claim evaluation run failed: %v", err)
	}
	if alreadyPublished {
		fmt.Printf("[Leaderboard Worker] Batch for %s is ALREADY PUBLISHED (run_id=%s). Exiting idempotently.\n", *evalDate, runID)
		return
	}

	fmt.Printf("[Leaderboard Worker] Starting shared-arena batch for %s (run_id=%s, engine=%s, seedHash=%s)\n",
		*evalDate, runID, benchmark.EngineVersion, seedHash)

	activeSubs, err := pgStore.ListActiveSubmissionsForDate(ctx, *evalDate)
	if err != nil {
		pgStore.FailEvaluationRun(ctx, runID, err.Error())
		log.Fatalf("list active submissions failed: %v", err)
	}

	subByID := make(map[string]store.ActiveSubmissionRecord, len(activeSubs))
	for _, sub := range activeSubs {
		subByID[sub.ID] = sub
	}

	venueAddrs := map[uint8]string{
		1: *v1Addr,
		2: *v2Addr,
		3: *v3Addr,
	}

	if *spawnEngines {
		cleanupEngines, spawnErr := startIsolatedMatchingEngines(*engineBin, venueAddrs)
		if spawnErr != nil {
			pgStore.FailEvaluationRun(ctx, runID, spawnErr.Error())
			log.Fatalf("spawn isolated matching engines failed: %v", spawnErr)
		}
		defer cleanupEngines()
	}

	fmt.Printf("[Leaderboard Worker] Spawning %d competing submissions into shared 3-venue order book across %d regimes...\n",
		len(activeSubs), len(benchmark.OutOfSampleDailyRegimes))

	outcomes, disqualified, err := benchmark.EvaluateArenaBatch(ctx, *evalDate, activeSubs, venueAddrs)
	if err != nil {
		pgStore.FailEvaluationRun(ctx, runID, err.Error())
		log.Fatalf("shared arena evaluation failed: %v", err)
	}

	for subID, disqErr := range disqualified {
		if sub, ok := subByID[subID]; ok {
			fmt.Printf("  [DISQUALIFIED] %q (sub=%s, hash=%s): %v\n",
				sub.StrategyName, subID, shortHash(sub.SnapshotHash), disqErr)
		} else {
			fmt.Printf("  [DISQUALIFIED] sub=%s: %v\n", subID, disqErr)
		}
	}

	for idx, dailyOutcome := range outcomes {
		dailyOutcome.RunID = runID
		sub := subByID[dailyOutcome.SubmissionID]

		rolled, daysEval, err := pgStore.StageDailyAndComputeRolling(ctx, dailyOutcome)
		if err != nil {
			pgStore.FailEvaluationRun(ctx, runID, err.Error())
			log.Fatalf("stage rolling leaderboard entry failed for %s: %v", dailyOutcome.SubmissionID, err)
		}

		fmt.Printf("  [%d/%d] %q (hash=%s) -> Rolling (%dd/5d): AegisScore=%.2f | Sharpe=%.2f | Sortino=%.2f | CumReturn=%.2f%% | MaxDD=-%.2f%% | CandidateFills=%d\n",
			idx+1, len(outcomes), sub.StrategyName, shortHash(sub.SnapshotHash),
			daysEval, rolled.AegisScore, rolled.SharpeRatio, rolled.SortinoRatio,
			rolled.TotalReturnPct, rolled.MaxDrawdownPct, rolled.TotalFills)
	}

	expiredCount, err := pgStore.PublishEvaluationRun(ctx, runID, *evalDate, len(outcomes))
	if err != nil {
		pgStore.FailEvaluationRun(ctx, runID, err.Error())
		log.Fatalf("atomic publish failed: %v", err)
	}

	fmt.Printf("[Leaderboard Worker] PUBLISHED run_id=%s (%d entries ranked, %d disqualified, %d expired past 5-day window).\n",
		runID, len(outcomes), len(disqualified), expiredCount)
}

func startIsolatedMatchingEngines(explicitBin string, venueAddrs map[uint8]string) (func(), error) {
	binPath, err := resolveMatchingEngineBin(explicitBin)
	if err != nil {
		return nil, err
	}

	var procs []*exec.Cmd
	cleanup := func() {
		for _, p := range procs {
			if p != nil && p.Process != nil {
				_ = p.Process.Kill()
				_, _ = p.Process.Wait()
			}
		}
	}

	for venueID := uint8(1); venueID <= 3; venueID++ {
		addr := venueAddrs[venueID]
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("invalid venue %d address %q: %w", venueID, addr, err)
		}

		cmd := exec.Command(binPath, fmt.Sprintf("%d", venueID), port)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			cleanup()
			return nil, fmt.Errorf("start venue %d engine (%s %d %s): %w", venueID, binPath, venueID, port, err)
		}
		procs = append(procs, cmd)
		fmt.Printf("[Leaderboard Worker] Spawned isolated Venue %d engine (pid=%d, udp=%s)\n", venueID, cmd.Process.Pid, addr)
	}

	// Allow OS UDP sockets to finish binding before tick 1 lock-step barrier
	time.Sleep(200 * time.Millisecond)
	return cleanup, nil
}

func resolveMatchingEngineBin(explicitBin string) (string, error) {
	if explicitBin != "" {
		if _, err := os.Stat(explicitBin); err == nil {
			return explicitBin, nil
		}
		return "", fmt.Errorf("configured --engine-bin %q not found", explicitBin)
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	candidates := []string{
		"/app/bin/matching_engine" + ext,
		filepath.Join("bin", "matching_engine"+ext),
		filepath.Join("cpp-engine", "matching_engine"+ext),
		"matching_engine" + ext,
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	if p, err := exec.LookPath("matching_engine" + ext); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("matching_engine binary not found in /app/bin, ./bin, ./cpp-engine, or PATH")
}

func shortHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}
