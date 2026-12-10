# AegisSOR: Anatomy of a Multi-Tenant Electronic Trading & Adversarial Market Microstructure Arena

AegisSOR began with a deceptively simple question: *what happens when heterogeneous algorithmic traders—ranging from ₹1,600 retail accounts to ₹20 lakh institutional desks and user-authored Starlark bots—compete for liquidity across fragmented exchanges in real time?*

Most trading simulators fail because they treat the market as a passive playback tape rather than a living, adversarial ecosystem. When orders execute against historical candles or frictionless pools, every strategy looks brilliant until it confronts real queue priority, cross-venue fragmentation, and predators on the other side of the spread. Answering that question required building a system faithful to true market microstructure—and diagnosing the subtle failure modes that surfaced when thousands of autonomous agents collided at high speed.

---

## 1. Why Three Languages, and Why This Boundary?

AegisSOR deliberately splits its execution pipeline across **C++20**, **Go**, and **TypeScript/React**, placing each language strictly where its runtime model excels:

* **Deterministic Matching Belongs in C++20:** Exchange matching engines (`NSE-SIM`, `BSE-SIM`, `MSE-SIM`) must process price-time priority queues with predictable cache locality and zero garbage-collection pauses. Making the three matching engines persistent, standalone daemons—rather than in-process libraries—forces the Smart Order Router (SOR) to treat liquidity as genuinely remote, asynchronous, and fragmented.
* **Concurrent Orchestration Belongs in Go:** Between the traders and the exchanges sits the execution gateway, pre-trade risk guard, Smart Order Router, Starlark strategy runtime, and telemetry hub. Go's goroutine-per-stream model handles concurrent UDP execution reports, multi-venue tick ingestion, and WebSocket fan-out cleanly while keeping wire serialization on packed binary structs rather than allocation-heavy JSON.
* **Zero-Compute Visualization Belongs in the Browser:** The React terminal performs no market simulation or order-book reconstruction of its own. It renders a live microstructure telemetry stream and dispatches control-plane intents, ensuring UI rendering never back-pressures the matching loop.

---

## 2. Stateless UDP Multiplexing & Lock-Step Barrier Determinism

Early prototypes that restarted matching engines between simulation runs suffered from startup latency and port-binding races. Instead, the three C++20 venues run continuously as multi-tenant servers.

Whenever a simulation or arena batch launches, the gateway mints a nanosecond-precision 8-byte `SessionID`, binds ephemeral OS UDP ports (`0.0.0.0:0`) for incoming execution reports and venue tick streams, and registers that `SessionID` across all three engines. Every order, cancellation, execution report, and market-data tick carries that `SessionID` in a fixed-width binary header.

This transport architecture solves two contrasting requirements:

1. **Multi-Tenant Isolation & Live Fault Injection:** Back-to-back sessions never fail on `TIME_WAIT` sockets, and late UDP packets from a destroyed session are discarded deterministically by `SessionID` mismatch rather than corrupting a fresh book. Because each venue maintains an independent tick stream and sequence counter, the gateway detects packet gaps and lets an operator isolate or restore individual venues mid-session—watching the SOR immediately reroute liquidity around a dark or stale exchange.
2. **Bit-for-Bit Determinism via Lock-Step Tick Barriers:** In competitive evaluation, wall-clock jitter is the enemy: a three-millisecond OS scheduling delay changes which order arrives first, cascading into completely different fills and price paths. During benchmark evaluation, the gateway enforces **lock-step tick barriers**. Every simulation tick advances only after all three C++20 venues confirm via sequence watermarks that every order dispatched in that tick has been matched and every execution report has been drained—turning an asynchronous UDP cluster into a bit-for-bit reproducible scientific instrument.

---

## 3. Surviving Extreme Price Regimes & One-Sided Liquidity Collapse

Stress-testing AegisSOR at high reference prices ($P_0 = ₹2,50,000$) with over 1,200 concurrent brokers uncovered three subtle feedback loops that only appear under heavy load:

* **Guarding Mid-Price Against One-Sided Books:** Initially, whenever one side of the consolidated order book temporarily emptied out, the gateway fell back to using the surviving `BestBid` or `BestAsk` as `MidPrice`. In a fast market, a single aggressive sweep could drain all resting asks, artificially snapping `MidPrice` down to `BestBid`—which tricked momentum agents into seeing a phantom breakout and cascading into a one-sided crash. Restricting `lastMid` updates strictly to ticks where both sides of the NBBO are quoted (`BestBid > 0 && BestAsk > 0`) eliminated artificial price cliffs while preserving genuine price discovery.
* **Institutional-Scale Risk Collars & Sub-Tick Kill-Switch:** Pre-trade risk checks exist to catch runaway strategies, not to choke legitimate institutional flow. At high $P_0$ values, tight notional caps caused the risk guard to reject valid parent and child slices from well-funded cohorts. Calibrating per-order notional limits (`₹50 Cr`), gross exposure ceilings (`₹5,000 Cr`), and a `500 bps` price collar—paired with an immediate Kill-Switch that halts strategy intent generation within the active tick—kept risk enforcement realistic across both penny stocks and six-figure instruments.
* **Deterministic Control-Plane Handshakes:** In streaming UIs, relying solely on periodic tick frames to signal session transitions creates race conditions: a fast simulation can finish before the first periodic snapshot arrives, leaving the UI stuck in an ambiguous state. Broadcasting an explicit tick-0 frame immediately upon session registration and a final `Running = false` frame inside the session teardown defer ensures the terminal transitions cleanly between `IDLE`, `RUNNING`, and `PAUSED` regardless of tick pace.

---

## 4. The Accounting Breakthrough: Zero-Sum Invariants, Friction & Carry

One of the most illuminating bugs in AegisSOR's development appeared in the cohort Mark-to-Market (MTM) ledger: **every single broker cohort was reporting negative PnL at the exact same time.**

In a closed economy with no external leaks, that looked impossible—until we examined the accounting identity governing initial share endowments. Because every trade transfers cash and shares one-for-one between counterparties, summing MTM PnL across all brokers in the market collapses to:

$$\sum_{i} \text{PnL}_i = \underbrace{\left(\sum_i \text{Cash}_i - \sum_i \text{InitialCash}_i\right)}_{= \, 0} + S_{\text{total}} \cdot (P_{\text{mid}} - P_0)$$

Bootstrapping brokers with positive initial shares ($S_{\text{total}} > 0$) meant the entire society started net long. Whenever $P_{\text{mid}}$ drifted even a few rupees below $P_0$, the unrealized markdown $S_{\text{total}} \cdot (P_{\text{mid}} - P_0) < 0$ dragged every cohort into the red simultaneously—masking which strategies actually captured spread or alpha. Worse, giving agents both initial shares and short limits created a $1.5\times$ sell-side asymmetry, and minimum-share clamps allowed underfunded retail brokers (whose cash was below $P_0$) to dump unbacked shares into the bid book without ever having the cash to buy back.

To eliminate both closed-economy drift and paper-trading illusions, AegisSOR enforces strict institutional clearing invariants:

* **Zero Initial Share Endowments:** Every broker enters the market with 100% cash capital and zero shares. Across the society, $S_{\text{total}} \equiv 0$ at every tick, guaranteeing that gross trading PnL sums to zero—winning strategies show green MTM PnL directly offset by losing counterparties.
* **Collateralized Short Escrow & Symmetric Reservations:** Short selling is governed dynamically by live free cash rather than static share quotas. Opening a short locks collateral from free cash into a dedicated `ShortEscrowPaise` ledger (`100%` cash-collateralized in live sandbox runs; `50%` initial margin / $2\times$ max leverage in competitive arena evaluation), and short-sale proceeds remain frozen in escrow until the broker buys to cover. Both open buy orders (`ReservedBuyCash`, `ReservedFeeCash`, `ReservedCoverCash`) and open sell orders (`ReservedSellLong`, `ShortEscrowPaise`) lock capacity at order submission and release deterministically on partial fills, full fills, cancellations, or transmission errors—preventing open-order stacking and ensuring zero reservation drift.
* **Asymmetric Maker/Taker Fees & Short Borrow Carry:** Without transaction friction, a strategy that buys and sells a one-tick spread thousands of times a day appears to generate effortless risk-free returns, while naked short sellers enjoy free leverage. AegisSOR charges a **0.5 bps maker fee** on passive resting limit fills, a **2.0 bps taker fee** on aggressive SOR/IOC liquidity-taking fills, and deducts a continuous **12% annualized short-borrow financing charge** tick-by-tick on open short notional so long and short strategies compete on equal economic terms.

---

## 5. Designing a Living Market Ecology (And Rejecting the "Random Liquidity" Trap)

A simulation with 500 agents running identical parameters behaves like one giant agent—every trader triggers on the exact same tick, creating unnatural herd synchronization and liquidity vacuums.

At the same time, during the design of the competitive arena, a tempting shortcut emerged: *why not populate the book with random traders placing passive limit orders to keep liquidity deep?* We explicitly rejected that approach. In market microstructure, **liquidity provision** and **uninformed noise flow** are opposite economic forces. Conflating them turns the order book into an "arbitrage ATM"—random passive quotes sit away from fair value, allowing any trivial sniper strategy to pick off mispriced limit orders for an artificial 15+ Sharpe ratio while proving zero real alpha.

Instead, AegisSOR constructs a multi-layered market ecology with clear economic roles:

* **Individualized Parameter Distributions & Capital Stratification:** Operators compose societies of heterogeneous trader groups—from retail accounts (`₹1.6K–₹16K`) and swing desks (`₹20K–₹30K`) to high-net-worth desks (`₹16L–₹20L`). Each broker's capital is sampled uniformly from its cohort's `[Min, Max]` band, its order quantity is bounded by its actual buying power at $P_0$, and every strategy parameter (lookback horizons, deviation thresholds in bps, fast/slow moving windows, breakout sensitivity, cooldown ticks) is sampled independently per broker. No two traders share identical reaction thresholds.
* **Two-Tier Deterministic Market Makers:** Liquidity in the arena is anchored by two specialized cohorts. **Tight-Spread HFT Market Makers** quote aggressively at `±2 to 4 bps` around fair value with inventory-skewed reservation pricing, while **Deep-Book Passive Market Makers** ladder heavy resting depth at `±10 to 26 bps` across all three venues so institutional sweeps encounter genuine multi-level depth and realistic price impact.
* **Exogenous Poisson Noise Flow:** To inject genuine order-book pressure without distorting fair value, a cohort of noise traders fires small Immediate-or-Cancel (IOC) orders on a Poisson arrival schedule (`~16%` probability per tick) through the Smart Order Router—creating organic spread churn without gifting free edge to passive snipers.
* **The 150-Tick Silent Warm-Up:** Dropping a user's strategy into an empty order book at tick one invites "tick-zero sniping" before spreads stabilize. Every arena regime begins with **150 unrecorded warm-up ticks** where only the background ecology trades—seeding multi-level bid/ask ladders and populating rolling statistical indicators before user capital ever touches the tape.

---

## 6. From Isolated Benchmarks to an All-vs-All Shared Arena

Evaluating user strategies one at a time against a scripted synthetic baseline measures how a bot handles a static environment, but it misses the essence of quantitative trading: **other intelligent predators**.

AegisSOR's leaderboard runs as an **All-vs-All Shared Arena**. During daily evaluation, every active user strategy spawns simultaneously into the **exact same 3-venue consolidated order book** alongside the background ecology. One user's momentum breakout sweeps another user's passive quotes; competing market makers battle for inside queue priority; everyone absorbs everyone else's market impact.

Running untrusted user strategies head-to-head in a shared book rests on three fairness and isolation pillars:

* **Standardized Capital Allocation:** Regardless of how a strategy was configured during sandbox testing, every entrant in the arena receives an identical standardized cohort allocation of **₹25,00,000**. Rankings measure risk-adjusted alpha per rupee deployed, never capital size.
* **Per-Tick Stochastic Interleaving:** On every single tick, the execution sequence across all background brokers and competing user cohorts is randomly shuffled. No strategy ever enjoys deterministic first-mover privilege.
* **Blast-Radius Fault Isolation & Zombie-Quote Purging:** User strategies execute inside a sandboxed Starlark runtime (`aegis-script`) with strict per-tick compute budgets. If an entrant triggers a runtime fault or exceeds its instruction limit mid-session, only that submission is disqualified—and its open resting quotes are immediately purged from all three matching engines so surviving competitors never trade against zombie orders.

---

## 7. Defeating Leaderboard Gaming & Overfitting

A public quantitative leaderboard is an adversarial game in itself; left unchecked, participants optimize for quirks in the scoring formula rather than genuine market edge. Five deliberate mechanisms defend the integrity of AegisSOR's standings:

* **The Three-Regime Stress Gauntlet:** A strategy tuned solely for calm markets fails when volatility spikes. Every daily batch tests all competitors across three distinct market regimes—**Mean-Reverting Range**, **Trend Breakout**, and **Volatility Liquidity Shock**—and enforces a hard minimum participation threshold (`15+ fills`) *inside each individual regime*. A bot cannot sit out the shock regime to protect its Sharpe ratio.
* **End-of-Regime Forced Liquidation:** Strategies cannot artificially inflate mark-to-market equity by aggressively buying into the final ticks to push the mid-price upward. Any residual long or short inventory remaining at the final tick of a regime is forcibly unwound at the prevailing inside bid or ask minus a **15 bps market-impact haircut** and full taker fees.
* **Sharpe Denominator Floor:** A strategy that executes one lucky trade early and sits in cash for the remaining 4,490 ticks exhibits near-zero return variance, producing an artificially astronomical Sharpe ratio. Applying a **4 bps per-step volatility floor** prevents variance-suppression gaming.
* **Cryptographic Daily Seeds & Rolling 5-Day Horizon:** Market seeds are derived deterministically from each evaluation date (`SHA-256`), guaranteeing out-of-sample price paths every day, while leaderboard standings aggregate across a **rolling 5-day window** so consistency beats single-day luck.
* **Single-Entry Arena Integrity:** Restricting each participant to a single active arena submission prevents cross-account wash trading—eliminating the ability to deploy a sacrificial bot designed to lose money directly to a primary account inside the shared order book.

---

## 8. Operational Separation of Live Telemetry and Batch Combat

Finally, AegisSOR separates interactive research from competitive grading at the infrastructure boundary. The live interactive terminal streams sub-second market microstructure telemetry—tracking Order Flow Imbalance (OFI), cross-venue price dispersion, effective spread capture, and SOR slippage savings—so quants can visually diagnose *why* a strategy won or lost a fill. Meanwhile, the daily leaderboard batch runs on isolated matching-engine ports under separated database ownership roles, guaranteeing that heavy multi-strategy arena battles never contend with live user exploration.