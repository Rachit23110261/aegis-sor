import { useEffect, useRef, useState } from "react";
import type { ParamRange, StrategyParamSpec } from "../types/telemetry";

interface CohortParamPopoverProps {
  cohortName: string;
  strategyLabel: string;
  paramSpecs: StrategyParamSpec[];
  values: Record<string, ParamRange>;
  disabled: boolean;
  onChange: (paramKey: string, bound: "min" | "max", value: number) => void;
  onReset: () => void;
}

export function CohortParamPopover({
  cohortName,
  strategyLabel,
  paramSpecs,
  values,
  disabled,
  onChange,
  onReset,
}: CohortParamPopoverProps) {
  const [open, setOpen] = useState(false);
  const anchorRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;

    const onMouseDown = (e: MouseEvent) => {
      if (anchorRef.current && !anchorRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };

    document.addEventListener("mousedown", onMouseDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onMouseDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  if (paramSpecs.length === 0) return null;

  return (
    <div className="param-popover-anchor" ref={anchorRef}>
      <button
        type="button"
        className={`soc-btn param-trigger ${open ? "is-open" : ""}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        onClick={() => setOpen((prev) => !prev)}
      >
        <span>Params ({paramSpecs.length})</span>
        <span className="caret">{open ? "▴" : "▾"}</span>
      </button>

      {open && (
        <div
          className="param-popover"
          role="dialog"
          aria-label={`${cohortName} Ranges`}
        >
          <div className="param-popover-head">
            <span>{strategyLabel} Ranges</span>
            <div className="param-popover-actions">
              <button
                type="button"
                className="popover-reset-btn"
                disabled={disabled}
                onClick={onReset}
              >
                Reset
              </button>
              <button
                type="button"
                className="popover-done-btn"
                onClick={() => setOpen(false)}
              >
                Done
              </button>
            </div>
          </div>

          <div className="param-popover-grid">
            {paramSpecs.map((p) => {
              const range = values[p.key] ?? {
                min: p.defaultMin,
                max: p.defaultMax,
              };
              return (
                <div key={p.key} className="param-field">
                  <span className="param-field-label">
                    {p.label} <small>({p.unit})</small>
                  </span>
                  <div className="param-range-pair">
                    <input
                      type="number"
                      step={p.step}
                      value={range.min}
                      disabled={disabled}
                      aria-label={`${p.label} Min`}
                      onChange={(e) =>
                        onChange(p.key, "min", Number(e.target.value))
                      }
                    />
                    <span className="range-dash">–</span>
                    <input
                      type="number"
                      step={p.step}
                      value={range.max}
                      disabled={disabled}
                      aria-label={`${p.label} Max`}
                      onChange={(e) =>
                        onChange(p.key, "max", Number(e.target.value))
                      }
                    />
                  </div>
                </div>
              );
            })}
          </div>

          <p className="param-popover-hint">
            Each broker uniformly samples unique values in [Min, Max].
          </p>
        </div>
      )}
    </div>
  );
}