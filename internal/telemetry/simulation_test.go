package telemetry

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TickSample captures the microstructure observables needed per simulation tick.
type TickSample struct {
	Tick       uint64
	MidPrice   float64
	BestBid    float64
	BestAsk    float64
	Spread     float64
	Volume     uint64
	TotalDepth float64
}

// StylizedFactsReport holds quantitative benchmarks for Cont's empirical stylized facts.
type StylizedFactsReport struct {
	SampleCount int

	// 1. Fat-tailed returns at short horizons (Gaussian = 0.0; empirical > 1.0)
	ExcessKurtosis float64

	// 2. Near-zero linear autocorrelation of mid-price log returns (|rho_1| < 0.12)
	ReturnAutoCorrLag1 float64
	ReturnAutoCorrLag5 float64

	// 3. Volatility clustering: positive autocorrelation in |r_t| with slow decay
	AbsReturnAutoCorrLag1  float64
	AbsReturnAutoCorrLag10 float64
	AbsReturnAutoCorrLag20 float64

	// 4. Long memory in aggressor order signs (positive persistence from SOR slicing)
	OrderSignAutoCorrLag1     float64
	OrderSignAutoCorrMean1To5 float64

	// 5a. Endogenous spread & depth coupling with volatility
	SpreadVolatilityCorr float64
	DepthVolatilityCorr  float64

	// 5b. Intraday U-shape ratio: avg volume at open/close (first/last 15%) vs midday (middle 40%)
	SessionUShapeRatio float64
}

// EvaluateStylizedFacts computes all five empirical microstructure diagnostics from a tick stream.
func EvaluateStylizedFacts(samples []TickSample) (StylizedFactsReport, error) {
	if len(samples) < 100 {
		return StylizedFactsReport{}, fmt.Errorf("need at least 100 ticks for statistical power, got %d", len(samples))
	}

	var (
		logReturns  []float64
		absReturns  []float64
		spreads     []float64
		depths      []float64
		tradeSigns  []float64
		tickVolumes []float64
		lastSign    float64 = 1.0
	)

	for i := 1; i < len(samples); i++ {
		prev := samples[i-1]
		curr := samples[i]

		dVol := float64(0)
		if curr.Volume >= prev.Volume {
			dVol = float64(curr.Volume - prev.Volume)
		}
		tickVolumes = append(tickVolumes, dVol)

		if prev.MidPrice <= 0 || curr.MidPrice <= 0 {
			continue
		}

		r := math.Log(curr.MidPrice / prev.MidPrice)
		logReturns = append(logReturns, r)
		absReturns = append(absReturns, math.Abs(r))
		spreads = append(spreads, curr.Spread)
		depths = append(depths, curr.TotalDepth)

		// Lee-Ready / tick-rule aggressor sign inference on ticks where volume executed
		if dVol > 0 {
			if curr.MidPrice > prev.MidPrice {
				lastSign = 1.0
			} else if curr.MidPrice < prev.MidPrice {
				lastSign = -1.0
			}
			tradeSigns = append(tradeSigns, lastSign)
		}
	}

	if len(logReturns) < 50 {
		return StylizedFactsReport{}, fmt.Errorf("insufficient valid mid-price transitions: %d", len(logReturns))
	}

	var signMean1To5 float64
	for lag := 1; lag <= 5; lag++ {
		signMean1To5 += sampleAutoCorr(tradeSigns, lag)
	}
	signMean1To5 /= 5.0

	rep := StylizedFactsReport{
		SampleCount:               len(logReturns),
		ExcessKurtosis:            sampleExcessKurtosis(logReturns),
		ReturnAutoCorrLag1:        sampleAutoCorr(logReturns, 1),
		ReturnAutoCorrLag5:        sampleAutoCorr(logReturns, 5),
		AbsReturnAutoCorrLag1:     sampleAutoCorr(absReturns, 1),
		AbsReturnAutoCorrLag10:    sampleAutoCorr(absReturns, 10),
		AbsReturnAutoCorrLag20:    sampleAutoCorr(absReturns, 20),
		OrderSignAutoCorrLag1:     sampleAutoCorr(tradeSigns, 1),
		OrderSignAutoCorrMean1To5: signMean1To5,
		SpreadVolatilityCorr:      pearsonCorr(spreads, absReturns),
		DepthVolatilityCorr:       pearsonCorr(depths, absReturns),
		SessionUShapeRatio:        computeUShapeRatio(tickVolumes),
	}
	return rep, nil
}

func sampleExcessKurtosis(xs []float64) float64 {
	n := float64(len(xs))
	if n < 4 {
		return 0
	}
	mean := 0.0
	for _, x := range xs {
		mean += x
	}
	mean /= n

	var m2, m4 float64
	for _, x := range xs {
		d := x - mean
		d2 := d * d
		m2 += d2
		m4 += d2 * d2
	}
	m2 /= n
	m4 /= n
	if m2 <= 1e-18 {
		return 0
	}
	return (m4 / (m2 * m2)) - 3.0
}

func sampleAutoCorr(xs []float64, lag int) float64 {
	n := len(xs)
	if lag <= 0 || n <= lag+2 {
		return 0
	}
	mean := 0.0
	for _, x := range xs {
		mean += x
	}
	mean /= float64(n)

	var num, den float64
	for i := 0; i < n; i++ {
		d := xs[i] - mean
		den += d * d
		if i >= lag {
			num += d * (xs[i-lag] - mean)
		}
	}
	if den <= 1e-18 {
		return 0
	}
	return num / den
}

func pearsonCorr(xs, ys []float64) float64 {
	n := len(xs)
	if len(ys) < n {
		n = len(ys)
	}
	if n < 3 {
		return 0
	}
	var mx, my float64
	for i := 0; i < n; i++ {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(n)
	my /= float64(n)

	var num, dx2, dy2 float64
	for i := 0; i < n; i++ {
		dx := xs[i] - mx
		dy := ys[i] - my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	den := math.Sqrt(dx2 * dy2)
	if den <= 1e-18 {
		return 0
	}
	return num / den
}

func computeUShapeRatio(vols []float64) float64 {
	n := len(vols)
	if n < 20 {
		return 0
	}
	openEnd := int(0.15 * float64(n))
	midStart := int(0.30 * float64(n))
	midEnd := int(0.70 * float64(n))
	closeStart := int(0.85 * float64(n))

	avg := func(s []float64) float64 {
		if len(s) == 0 {
			return 0
		}
		sum := 0.0
		for _, v := range s {
			sum += v
		}
		return sum / float64(len(s))
	}

	openAvg := avg(vols[:openEnd])
	midAvg := avg(vols[midStart:midEnd])
	closeAvg := avg(vols[closeStart:])
	if midAvg <= 1e-12 {
		return 0
	}
	return (0.5 * (openAvg + closeAvg)) / midAvg
}

// TestStylizedFactsMath_Sanity verifies the statistical estimators offline without needing running engines.
// TestStylizedFactsMath_Sanity verifies the statistical estimators offline without needing running engines.
func TestStylizedFactsMath_Sanity(t *testing.T) {
	rng := mrand.New(mrand.NewSource(42))
	const N = 3000
	samples := make([]TickSample, N)

	price := 2500.0
	omega := 1e-8
	alpha := 0.18
	beta := 0.78
	variance := omega / (1.0 - alpha - beta)
	ret := 0.0
	cumVol := uint64(0)

	for i := 0; i < N; i++ {
		// GARCH(1,1) volatility clustering: large |ret| feeds directly into next-tick variance
		variance = omega + alpha*(ret*ret) + beta*variance
		sigma := math.Sqrt(variance)
		shock := rng.NormFloat64()
		ret = sigma * shock
		price *= math.Exp(ret)

		// U-shaped session intensity multiplier
		frac := float64(i) / float64(N)
		uWeight := 1.0 + 2.2*math.Pow(2.0*frac-1.0, 2)
		tradeQty := uint64(math.Max(1, math.Round(10*uWeight*(1+math.Abs(shock)))))
		cumVol += tradeQty

		spread := 0.05 + 40.0*math.Abs(ret)
		depth := math.Max(100, 5000.0/(1.0+500.0*math.Abs(ret)))

		samples[i] = TickSample{
			Tick:       uint64(i),
			MidPrice:   price,
			BestBid:    price - spread/2,
			BestAsk:    price + spread/2,
			Spread:     spread,
			Volume:     cumVol,
			TotalDepth: depth,
		}
	}

	rep, err := EvaluateStylizedFacts(samples)
	if err != nil {
		t.Fatalf("EvaluateStylizedFacts failed: %v", err)
	}

	t.Logf("Sanity Stylized Facts Report: %+v", rep)
	if rep.ExcessKurtosis <= 1.0 {
		t.Errorf("expected fat tails (excess kurtosis > 1.0), got %.3f", rep.ExcessKurtosis)
	}
	if math.Abs(rep.ReturnAutoCorrLag1) >= 0.12 {
		t.Errorf("expected near-zero return autocorrelation, got %.3f", rep.ReturnAutoCorrLag1)
	}
	if rep.AbsReturnAutoCorrLag1 <= 0.10 {
		t.Errorf("expected volatility clustering (lag-1 |r| autocorr > 0.10), got %.3f", rep.AbsReturnAutoCorrLag1)
	}
	if rep.SpreadVolatilityCorr <= 0.10 {
		t.Errorf("expected positive spread-volatility coupling, got %.3f", rep.SpreadVolatilityCorr)
	}
	if rep.SessionUShapeRatio <= 1.25 {
		t.Errorf("expected U-shaped volume ratio > 1.25, got %.3f", rep.SessionUShapeRatio)
	}
}

// TestClashBookStylizedFacts runs a live 3,000-tick ClashBook simulation over HTTP + WebSocket
// and validates emergent microstructure behavior against Cont's stylized facts.
//
// Run with:
//
//	$env:CLASHBOOK_API_URL="http://localhost:8080"
//	go test -v ./internal/telemetry -run TestClashBookStylizedFacts
func TestClashBookStylizedFacts(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("CLASHBOOK_API_URL"), "/")
	if baseURL == "" {
		t.Skip("set CLASHBOOK_API_URL (e.g. http://localhost:8080) to run live ClashBook microstructure calibration test")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(baseURL + "/api/health")
	if err != nil {
		t.Fatalf("ClashBook API unreachable at %s: %v", baseURL, err)
	}
	_ = resp.Body.Close()

	conn, reader, err := dialRawWS(baseURL + "/ws")
	if err != nil {
		t.Fatalf("failed to connect WebSocket: %v", err)
	}
	defer func() { _ = conn.Close() }()

	const targetTicks = 3000
	startBody := []byte(fmt.Sprintf(`{
		"p0Rupees": 2500.0,
		"totalTicks": %d,
		"tickIntervalMs": 1,
		"seed": 20261211
	}`, targetTicks))

	startResp, err := client.Post(baseURL+"/api/control/start", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatalf("POST /api/control/start failed: %v", err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode >= 300 {
		t.Fatalf("POST /api/control/start returned status %d", startResp.StatusCode)
	}

	var samples []TickSample
	deadline := time.Now().Add(45 * time.Second)

	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		opcode, payload, err := readRawWSFrame(reader)
		if err != nil {
			t.Fatalf("WebSocket read error after %d samples: %v", len(samples), err)
		}
		if opcode != 0x1 {
			continue
		}

		var frame struct {
			Tick       uint64           `json:"tick"`
			TotalTicks uint64           `json:"totalTicks"`
			Running    bool             `json:"running"`
			MidPrice   float64          `json:"midPrice"`
			BestBid    float64          `json:"bestBid"`
			BestAsk    float64          `json:"bestAsk"`
			Spread     float64          `json:"spread"`
			Volume     uint64           `json:"volume"`
			Venues     []map[string]any `json:"venues"`
		}
		if err := json.Unmarshal(payload, &frame); err != nil {
			continue
		}
		if frame.Tick == 0 || frame.MidPrice <= 0 {
			continue
		}

		// Sum top-of-book bid + ask liquidity across active venues regardless of field naming
		var totalDepth float64
		for _, v := range frame.Venues {
			for _, key := range []string{"bidSize", "bestBidSize", "bidQty", "askSize", "bestAskSize", "askQty"} {
				if num, ok := v[key].(float64); ok {
					totalDepth += num
				}
			}
		}

		if len(samples) == 0 || samples[len(samples)-1].Tick != frame.Tick {
			samples = append(samples, TickSample{
				Tick:       frame.Tick,
				MidPrice:   frame.MidPrice,
				BestBid:    frame.BestBid,
				BestAsk:    frame.BestAsk,
				Spread:     frame.Spread,
				Volume:     frame.Volume,
				TotalDepth: totalDepth,
			})
		}

		if !frame.Running && frame.Tick >= targetTicks-1 {
			break
		}
	}

	rep, err := EvaluateStylizedFacts(samples)
	if err != nil {
		t.Fatalf("EvaluateStylizedFacts failed: %v", err)
	}

	t.Logf("\n=== CLASHBOOK MICROSTRUCTURE STYLIZED FACTS (%d return ticks) ==="+
		"\n1. Excess Kurtosis (Fat Tails, >1.0):       %.4f"+
		"\n2. Return Autocorr Lag-1 (|rho_1| < 0.12):  %.4f (Lag-5: %.4f)"+
		"\n3. Volatility Clustering |r| Lag-1 (>0.10): %.4f (Lag-10: %.4f, Lag-20: %.4f)"+
		"\n4. Order-Sign Memory Lag-1 (>0.05):         %.4f (Mean Lags 1..5: %.4f)"+
		"\n5a. Spread-Volatility Corr (>0.05):         %.4f | Depth-Vol Corr: %.4f"+
		"\n5b. Session U-Shape Volume Ratio:           %.4f (1.0 = uniform arrival)",
		rep.SampleCount,
		rep.ExcessKurtosis,
		rep.ReturnAutoCorrLag1, rep.ReturnAutoCorrLag5,
		rep.AbsReturnAutoCorrLag1, rep.AbsReturnAutoCorrLag10, rep.AbsReturnAutoCorrLag20,
		rep.OrderSignAutoCorrLag1, rep.OrderSignAutoCorrMean1To5,
		rep.SpreadVolatilityCorr, rep.DepthVolatilityCorr,
		rep.SessionUShapeRatio,
	)

	if rep.ExcessKurtosis <= 1.0 {
		t.Errorf("Fact 1 FAILED: excess kurtosis %.4f <= 1.0 (returns look too Gaussian)", rep.ExcessKurtosis)
	}
	if math.Abs(rep.ReturnAutoCorrLag1) >= 0.12 {
		t.Errorf("Fact 2 FAILED: |return lag-1 autocorr| %.4f >= 0.12 (trivial linear predictability)", math.Abs(rep.ReturnAutoCorrLag1))
	}
	if rep.AbsReturnAutoCorrLag1 <= 0.10 {
		t.Errorf("Fact 3 FAILED: volatility clustering lag-1 %.4f <= 0.10", rep.AbsReturnAutoCorrLag1)
	}
	if rep.OrderSignAutoCorrLag1 <= 0.05 {
		t.Errorf("Fact 4 FAILED: order-sign persistence lag-1 %.4f <= 0.05", rep.OrderSignAutoCorrLag1)
	}
	if rep.SpreadVolatilityCorr <= 0.05 {
		t.Errorf("Fact 5a FAILED: spread-volatility correlation %.4f <= 0.05", rep.SpreadVolatilityCorr)
	}
}

func dialRawWS(rawURL string) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}

	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return nil, nil, err
	}

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), u.Host, secKey)
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}

	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("unexpected WS status: %s", resp.Status)
	}

	sum := sha1.Sum([]byte(secKey + wsGUID))
	expectedAccept := base64.StdEncoding.EncodeToString(sum[:])
	if resp.Header.Get("Sec-WebSocket-Accept") != expectedAccept {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("invalid Sec-WebSocket-Accept")
	}

	return conn, reader, nil
}

func readRawWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0F
	payloadLen := uint64(hdr[1] & 0x7F)
	if payloadLen == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		payloadLen = uint64(binary.BigEndian.Uint16(ext[:]))
	} else if payloadLen == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		payloadLen = binary.BigEndian.Uint64(ext[:])
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return opcode, payload, nil
}
