package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/api"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
	"github.com/Rachit23110261/aegis-sor.git/internal/telemetry"
)

func main() {
	loadDotEnv(".env")
	loadDotEnv(filepath.Join("web", ".env.local"))
	if os.Getenv("GOOGLE_CLIENT_ID") == "" {
		if viteID := os.Getenv("VITE_GOOGLE_CLIENT_ID"); viteID != "" {
			_ = os.Setenv("GOOGLE_CLIENT_ID", viteID)
		}
	}

	httpAddr := flag.String("http", ":8080", "HTTP/WebSocket telemetry listen address")
	v1Addr := flag.String("v1", "127.0.0.1:9101", "Venue 1 (NSE-SIM) matching engine address")
	v2Addr := flag.String("v2", "127.0.0.1:9102", "Venue 2 (BSE-SIM) matching engine address")
	v3Addr := flag.String("v3", "127.0.0.1:9103", "Venue 3 (MSE-SIM) matching engine address")
	flag.Parse()

	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://aegis:aegis_dev_password@127.0.0.1:15432/aegis_sor?sslmode=disable"
	}

	pgStore, err := store.NewPostgresStore(initCtx, dbURL)
	if err != nil {
		log.Fatalf("postgres init failed: %v", err)
	}
	defer pgStore.Close()

	// Skip DDL migrations when launched under the least-privilege aegis_web role
	// (run.ps1 applies migrations as the table-owner 'aegis' role before startup).
	if !strings.Contains(dbURL, "aegis_web:") {
		if err := pgStore.Migrate(initCtx); err != nil {
			log.Fatalf("postgres migration failed: %v", err)
		}
	}

	devBypass := os.Getenv("DEV_AUTH_BYPASS") == "true"
	apiSrv := api.NewServer(pgStore, os.Getenv("GOOGLE_CLIENT_ID"), devBypass)
	lbHandler := api.NewLeaderboardHandler(pgStore, devBypass)

	venueAddrs := map[uint8]string{
		1: *v1Addr,
		2: *v2Addr,
		3: *v3Addr,
	}

	stopCh := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	book := orderbook.NewConsolidatedBook(0, 1, 2, 3)
	riskEngine := router.NewRiskEngine(router.RiskConfig{
		MaxOrderQty:           10_000,
		MaxOrderNotionalPaise: 50_00_00_000_00,     // ₹50 Cr per-order cap
		MaxGrossExposurePaise: 50_00_00_000_000_00, // ₹5,000 Cr gross exposure cap
		MaxNetPosition:        1_000_000,
		PriceCollarBps:        500,
	})

	hub := telemetry.NewHub(book, riskEngine)
	hub.SetStore(pgStore, devBypass)
	hub.SetStartHandler(func(ctx context.Context, cfg telemetry.SimConfig) {
		runSimulationSession(ctx, cfg, venueAddrs, book, riskEngine, hub)
	})

	hub.StartServer(*httpAddr, stopCh, func(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
		apiSrv.RegisterRoutes(mux)
		lbHandler.RegisterRoutes(mux, wrap)
	})

	fmt.Printf("=== AegisSOR Multi-Tenant Execution Gateway Ready ===\n")
	fmt.Printf("Connected Venues: V1=%s | V2=%s | V3=%s\n", *v1Addr, *v2Addr, *v3Addr)
	fmt.Printf("Telemetry & Control UI Server: http://localhost%s\n", *httpAddr)

	<-sigCh
	fmt.Println("\nShutting down gateway...")
	close(stopCh)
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
