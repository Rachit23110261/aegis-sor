import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import type {
  CustomStrategyCatalogItem,
  StrategyParamSpec,
} from "../types/Strategy";

interface CodeTemplate {
  id: string;
  label: string;
  description: string;
  isLiquidityProvider: boolean;
  code: string;
}

const CODE_TEMPLATES: CodeTemplate[] = [
  {
    id: "zscore-mr",
    label: "Z-Score Mean Reversion",
    description: "Fades 20-tick Z-score extremes using SOR limit orders.",
    isLiquidityProvider: false,
    code: `# AegisScript: Statistical Mean Reversion
# Declare tunable cohort parameters: param(key, default_min, default_max, abs_min, abs_max, step, unit)
entry_z    = param("entry_z",    1.5, 2.2, 0.5, 5.0,  0.1, "sigma")
offset_bps = param("offset_bps", 2.0, 5.0, 0.0, 50.0, 0.5, "bps")
base_qty   = param("base_qty",   5,   25,  1,   500,  1,   "sh")
max_inv    = param("max_inv",    150, 400, 10,  2000, 25,  "sh")

set_window(64)

def on_tick(ctx):
    if ctx.tick < 20:
        return

    z = ctx.zscore(20)
    scale = clamp(abs(z) / entry_z, 0.5, 2.5)
    qty = int(round(base_qty * scale))

    if z < -entry_z and ctx.inventory < max_inv:
        ctx.buy_limit(offset_bps=-offset_bps, qty=qty, routing="SOR")
    elif z > entry_z and ctx.inventory > -max_inv:
        ctx.sell_limit(offset_bps=offset_bps, qty=qty, routing="SOR")
`,
  },
  {
    id: "ema-momentum",
    label: "EMA Crossover Momentum",
    description: "Sweeps available liquidity with IOC orders on fast/slow EMA breakouts.",
    isLiquidityProvider: false,
    code: `# AegisScript: Dual-EMA Breakout Momentum
fast_win   = param("fast_win",   5,  10, 2,  40,   1, "ticks")
slow_win   = param("slow_win",   24, 48, 10, 200,  2, "ticks")
thresh_bps = param("thresh_bps", 6.0, 18.0, 1.0, 100.0, 1.0, "bps")
sweep_qty  = param("sweep_qty",  5,  20, 1,  300,  1, "sh")

set_window(128)

def on_tick(ctx):
    if ctx.tick <= slow_win:
        return

    fast = ctx.ema(int(fast_win))
    slow = ctx.ema(int(slow_win))
    edge_bps = ((fast - slow) / ctx.mid) * 10000.0

    if edge_bps > thresh_bps and ctx.inventory < 300:
        ctx.buy_market(qty=sweep_qty, max_slippage_bps=30.0)
    elif edge_bps < -thresh_bps and ctx.inventory > -300:
        ctx.sell_market(qty=sweep_qty, max_slippage_bps=30.0)
`,
  },
  {
    id: "inventory-mm",
    label: "Inventory-Skewed Market Maker",
    description: "Posts two-sided passive quotes across all 3 venues with inventory skew.",
    isLiquidityProvider: true,
    code: `# AegisScript: Inventory-Skewed Multi-Venue Market Maker
half_spread = param("half_spread", 4.0, 10.0, 1.0, 100.0, 0.5, "bps")
skew_factor = param("skew_factor", 0.02, 0.06, 0.0, 0.5, 0.01, "bps/sh")
quote_qty   = param("quote_qty",   15, 50, 1, 500, 5, "sh")
max_inv     = param("max_inv",     400, 800, 50, 2000, 50, "sh")

set_window(32)

def on_tick(ctx):
    # Skew quotes downward when long, upward when short
    skew_bps = clamp(ctx.inventory * skew_factor, -25.0, 25.0)

    if ctx.inventory < max_inv:
        ctx.buy_limit(offset_bps=-(half_spread + skew_bps), qty=quote_qty, routing="PASSIVE_ALL_VENUES")
    if ctx.inventory > -max_inv:
        ctx.sell_limit(offset_bps=(half_spread - skew_bps), qty=quote_qty, routing="PASSIVE_ALL_VENUES")
`,
  },
];

interface AlphaStudioProps {
  open?: boolean;
  inline?: boolean;
  existingStrategies: CustomStrategyCatalogItem[];
  editingStrategyId?: string;
  onClose: () => void;
  onSaved: (
    saved: { versionId: string; name: string; schema: StrategyParamSpec[] },
    addToSociety: boolean
  ) => void;
}

export function AlphaStudio({
  open = true,
  inline = false,
  existingStrategies,
  editingStrategyId,
  onClose,
  onSaved,
}: AlphaStudioProps) {
  const [selectedStrategyId, setSelectedStrategyId] = useState<string>("");
  const [editingVersionNum, setEditingVersionNum] = useState<number | null>(null);
  const [name, setName] = useState(CODE_TEMPLATES[0].label);
  const [description, setDescription] = useState(CODE_TEMPLATES[0].description);
  const [isShareable, setIsShareable] = useState(true);
  const [isLiquidityProvider, setIsLiquidityProvider] = useState(false);
  const [code, setCode] = useState(CODE_TEMPLATES[0].code);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const gutterRef = useRef<HTMLDivElement | null>(null);

  const loadExistingStrategy = (stratId: string) => {
    const target = existingStrategies.find((s) => s.id === stratId);
    if (!target) return;
    const latest = target.versions?.[0];
    setSelectedStrategyId(target.id);
    setEditingVersionNum(latest?.versionNum ?? null);
    setName(target.name);
    setDescription(target.description);
    setIsShareable(target.isShareable);
    setIsLiquidityProvider(Boolean(latest?.isLiquidityProvider));
    if (latest?.dslSource?.code) {
      setCode(latest.dslSource.code);
    }
    setError(null);
    setStatusMsg(null);
  };

  useEffect(() => {
    if (!open) return;
    setError(null);
    setStatusMsg(null);

    if (editingStrategyId) {
      loadExistingStrategy(editingStrategyId);
      return;
    }

    setSelectedStrategyId("");
    setEditingVersionNum(null);
  }, [open, editingStrategyId, existingStrategies]);

  if (!open) return null;

  const lineCount = Math.max(1, code.split("\n").length);

  const handleEditorKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
      e.preventDefault();
      void handleSave(false);
      return;
    }

    if (e.key === "Tab") {
      e.preventDefault();
      const el = e.currentTarget;
      const start = el.selectionStart;
      const end = el.selectionEnd;
      const next = code.substring(0, start) + "    " + code.substring(end);
      setCode(next);
      requestAnimationFrame(() => {
        el.selectionStart = el.selectionEnd = start + 4;
      });
    }
  };

  const applyTemplate = (tpl: CodeTemplate) => {
    setSelectedStrategyId("");
    setEditingVersionNum(null);
    setName(tpl.label);
    setDescription(tpl.description);
    setIsLiquidityProvider(tpl.isLiquidityProvider);
    setCode(tpl.code);
    setError(null);
    setStatusMsg(`Loaded "${tpl.label}" starter script.`);
  };

  const handleSave = async (addToSociety: boolean) => {
    setSaving(true);
    setError(null);
    setStatusMsg(null);

    const dslSource = {
      language: "aegis-script" as const,
      code,
    };

    try {
      if (selectedStrategyId) {
        const verRes = await fetch(
          `/api/strategies/${selectedStrategyId}/versions`,
          {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "include",
            body: JSON.stringify({ dslSource, isLiquidityProvider }),
          }
        );
        if (!verRes.ok) {
          const body = await verRes.json().catch(() => ({ error: verRes.statusText }));
          throw new Error(body.error || "Compilation failed");
        }
        const verData = await verRes.json();

        await fetch(`/api/strategies/${selectedStrategyId}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          credentials: "include",
          body: JSON.stringify({ name, description, isShareable }),
        });

        const versionId: string | undefined = verData.version?.id ?? verData.id;
        if (!versionId) {
          throw new Error("Server did not return a compiled version ID.");
        }
        const schema: StrategyParamSpec[] =
          verData.version?.paramSchema ?? verData.paramSchema ?? [];
        const newVerNum: number | undefined = verData.version?.versionNum;

        if (newVerNum) setEditingVersionNum(newVerNum);
        setStatusMsg(
          `Compiled & published ${newVerNum ? `v${newVerNum}` : "new version"} of "${name}".`
        );
        onSaved({ versionId, name, schema }, addToSociety);
      } else {
        const res = await fetch("/api/strategies", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          credentials: "include",
          body: JSON.stringify({
            name,
            description,
            isShareable,
            isLiquidityProvider,
            dslSource,
          }),
        });
        if (!res.ok) {
          const body = await res.json().catch(() => ({ error: res.statusText }));
          throw new Error(body.error || "Compilation failed");
        }
        const created: CustomStrategyCatalogItem = await res.json();
        const latestVer = created.versions?.[0];
        const versionId = latestVer?.id ?? created.championVersionId ?? undefined;
        if (!versionId) {
          throw new Error("Server did not return a compiled version ID.");
        }
        const schema: StrategyParamSpec[] = latestVer?.paramSchema ?? [];

        setSelectedStrategyId(created.id);
        setEditingVersionNum(latestVer?.versionNum ?? 1);
        setStatusMsg(`Compiled & saved "${name}" (v${latestVer?.versionNum ?? 1}).`);
        onSaved({ versionId, name, schema }, addToSociety);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const editorShell = (
    <div className={inline ? "ide-workspace-panel" : "studio-modal studio-modal--ide"} onClick={(e) => e.stopPropagation()}>
      <div className="studio-header">
        <div>
          <h2>
            AEGISSCRIPT ALPHA IDE{" "}
            {editingVersionNum ? `(EDITING v${editingVersionNum})` : "(NEW ALPHA)"}
          </h2>
          <p className="studio-subtitle">
            Write deterministic Pythonic strategies compiled to sandboxed bytecode (Ctrl+S to compile &amp; save).
          </p>
        </div>

        <div className="ide-header-controls">
          {existingStrategies.length > 0 && (
            <select
              className="ide-script-switcher"
              value={selectedStrategyId}
              onChange={(e) => {
                const val = e.target.value;
                if (!val) {
                  applyTemplate(CODE_TEMPLATES[0]);
                } else {
                  loadExistingStrategy(val);
                }
              }}
            >
              <option value="">+ New AegisScript Alpha...</option>
              {existingStrategies.map((s) => (
                <option key={s.id} value={s.id}>
                  Edit: {s.name} (v{s.versions?.[0]?.versionNum ?? 1})
                </option>
              ))}
            </select>
          )}
          {!inline && (
            <button type="button" className="studio-close-btn" onClick={onClose}>
              ×
            </button>
          )}
        </div>
      </div>

      <div className="studio-templates-bar">
        <span>Starter Scripts:</span>
        {CODE_TEMPLATES.map((tpl) => (
          <button
            key={tpl.id}
            type="button"
            className="studio-tpl-btn"
            onClick={() => applyTemplate(tpl)}
          >
            {tpl.label}
          </button>
        ))}
      </div>

      <div className="studio-meta-bar">
        <input
          type="text"
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="Strategy Name"
        />
        <input
          type="text"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="Thesis / description"
        />
        <label className="studio-checkbox">
          <input
            type="checkbox"
            checked={isShareable}
            onChange={(e) => setIsShareable(e.target.checked)}
          />
          <span>Black-Box Shareable</span>
        </label>
        <label className="studio-checkbox">
          <input
            type="checkbox"
            checked={isLiquidityProvider}
            onChange={(e) => setIsLiquidityProvider(e.target.checked)}
          />
          <span>Liquidity Provider</span>
        </label>
      </div>

      <div className="ide-split">
        <div className="ide-editor-pane">
          <div className="ide-tab-bar">
            <span className="ide-filename">strategy.star</span>
            <span className="ide-lang-pill">AegisScript VM • 25k step guard</span>
          </div>

          <div className="ide-code-surface">
            <div ref={gutterRef} className="ide-gutter" aria-hidden="true">
              {Array.from({ length: lineCount }, (_, idx) => (
                <div key={idx}>{idx + 1}</div>
              ))}
            </div>

            <textarea
              ref={textareaRef}
              className="ide-textarea"
              spellCheck={false}
              autoCapitalize="off"
              autoComplete="off"
              autoCorrect="off"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              onKeyDown={handleEditorKeyDown}
              onScroll={(e) => {
                if (gutterRef.current) {
                  gutterRef.current.scrollTop = e.currentTarget.scrollTop;
                }
              }}
            />
          </div>
        </div>

        <aside className="ide-docs-pane">
          <h4>AEGISSCRIPT API</h4>

          <div className="ide-doc-group">
            <div className="ide-doc-title">Tunable Parameters</div>
            <code>param(key, def_min, def_max, abs_min, abs_max, step, unit)</code>
            <p>Auto-generates [Min, Max] cohort controls in the Strategy Society Builder.</p>
          </div>

          <div className="ide-doc-group">
            <div className="ide-doc-title">Market &amp; Portfolio State</div>
            <code>ctx.tick, ctx.mid, ctx.best_bid, ctx.best_ask, ctx.spread_bps, ctx.imbalance, ctx.inventory, ctx.cash, ctx.pnl, ctx.rand</code>
          </div>

          <div className="ide-doc-group">
            <div className="ide-doc-title">Ring-Buffer Indicators</div>
            <code>ctx.sma(n)</code>
            <code>ctx.ema(n)</code>
            <code>ctx.stddev(n)</code>
            <code>ctx.zscore(n)</code>
            <code>ctx.book_imbalance(n)</code>
            <code>ctx.ret_bps(n)</code>
          </div>

          <div className="ide-doc-group">
            <div className="ide-doc-title">Execution &amp; Routing</div>
            <code>ctx.buy_limit(offset_bps, qty, routing)</code>
            <code>ctx.sell_limit(offset_bps, qty, routing)</code>
            <code>ctx.buy_market(qty, max_slippage_bps)</code>
            <code>ctx.sell_market(qty, max_slippage_bps)</code>
            <code>ctx.quote_both(half_spread_bps, qty)</code>
            <p>Routing: <code>"SOR"</code>, <code>"PASSIVE_ALL_VENUES"</code>, <code>"PASSIVE_ROTATE"</code></p>
          </div>

          <div className="ide-doc-group">
            <div className="ide-doc-title">Math Builtins</div>
            <code>abs, round, floor, ceil, sqrt, sign, clamp, min, max</code>
          </div>
        </aside>
      </div>

      {error && <div className="studio-alert studio-alert--error">{error}</div>}
      {statusMsg && <div className="studio-alert studio-alert--ok">{statusMsg}</div>}

      <div className="studio-footer">
        <button type="button" className="studio-cancel-btn" onClick={onClose}>
          {inline ? "← Back to Society Setup" : "Close"}
        </button>
        <button
          type="button"
          className="studio-save-btn"
          disabled={saving}
          onClick={() => void handleSave(false)}
        >
          {saving ? "Compiling..." : selectedStrategyId ? "Compile & Publish v+1" : "Compile & Save"}
        </button>
        <button
          type="button"
          className="studio-launch-btn"
          disabled={saving}
          onClick={() => void handleSave(true)}
        >
          Compile &amp; Add to Society
        </button>
      </div>
    </div>
  );

  if (inline) {
    return editorShell;
  }

  return (
    <div className="studio-backdrop" onClick={onClose}>
      {editorShell}
    </div>
  );
}