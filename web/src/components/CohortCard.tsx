import {
  buildDefaultParams,
  DEFAULT_STRATEGIES,
} from "../constants/simulation";
import type { CohortSpec, StrategyDescriptor } from "../types/telemetry";
import { formatCompactINR } from "../utils/formatters";
import { CapitalPresetGroup } from "./CapitalPresetGroup";
import { CohortParamPopover } from "./CohortParamPopover";
import "./StrategySociety.css";

interface CohortCardProps {
  cohort: CohortSpec;
  strategies: StrategyDescriptor[];
  isRunning: boolean;
  canRemove: boolean;
  onUpdate: (id: string, patch: Partial<CohortSpec>) => void;
  onUpdateParam: (
    cohortId: string,
    paramKey: string,
    bound: "min" | "max",
    value: number
  ) => void;
  onRemove: (id: string) => void;
}

export function CohortCard({
  cohort,
  strategies,
  isRunning,
  canRemove,
  onUpdate,
  onUpdateParam,
  onRemove,
}: CohortCardProps) {
  const stratDesc =
    strategies.find((s) => s.type === cohort.strategyType) ??
    DEFAULT_STRATEGIES.find((s) => s.type === cohort.strategyType);

  const handleStrategyChange = (strategyType: string) => {
    const found =
      strategies.find((s) => s.type === strategyType) ??
      DEFAULT_STRATEGIES.find((s) => s.type === strategyType);

    onUpdate(cohort.id, {
      strategyType,
      name: found
        ? `${found.label} (${formatCompactINR(cohort.minCapitalRupees)}–${formatCompactINR(cohort.maxCapitalRupees)})`
        : cohort.name,
      params: buildDefaultParams(found),
    });
  };

  return (
    <div className="society-card">
      <div className="society-row">
        <label className="soc-field">
          <span className="soc-label">Strategy</span>
          <select
            className="soc-control"
            value={cohort.strategyType}
            disabled={isRunning}
            onChange={(e) => handleStrategyChange(e.target.value)}
          >
            {strategies.map((s) => (
              <option key={s.type} value={s.type}>
                {s.label}
              </option>
            ))}
          </select>
        </label>

        <label className="soc-field">
          <span className="soc-label">Cohort Label</span>
          <input
            type="text"
            className="soc-control"
            value={cohort.name}
            disabled={isRunning}
            onChange={(e) => onUpdate(cohort.id, { name: e.target.value })}
          />
        </label>

        <label className="soc-field">
          <span className="soc-label">Agents</span>
          <input
            type="number"
            min="1"
            max="5000"
            className="soc-control num"
            value={cohort.agentCount}
            disabled={isRunning}
            onChange={(e) =>
              onUpdate(cohort.id, { agentCount: Number(e.target.value) })
            }
          />
        </label>

        <label className="soc-field">
          <span className="soc-label">
            Min ({formatCompactINR(cohort.minCapitalRupees)})
          </span>
          <input
            type="number"
            min="100"
            step="100"
            className="soc-control num"
            value={cohort.minCapitalRupees}
            disabled={isRunning}
            onChange={(e) =>
              onUpdate(cohort.id, { minCapitalRupees: Number(e.target.value) })
            }
          />
        </label>

        <label className="soc-field">
          <span className="soc-label">
            Max ({formatCompactINR(cohort.maxCapitalRupees)})
          </span>
          <input
            type="number"
            min="100"
            step="100"
            className="soc-control num"
            value={cohort.maxCapitalRupees}
            disabled={isRunning}
            onChange={(e) =>
              onUpdate(cohort.id, { maxCapitalRupees: Number(e.target.value) })
            }
          />
        </label>

        <CapitalPresetGroup
          minCapital={cohort.minCapitalRupees}
          maxCapital={cohort.maxCapitalRupees}
          disabled={isRunning}
          onSelect={(min, max, label) =>
            onUpdate(cohort.id, {
              minCapitalRupees: min,
              maxCapitalRupees: max,
              name: `${stratDesc?.label ?? "Cohort"} (${label})`,
            })
          }
        />

        <CohortParamPopover
          cohortName={cohort.name}
          strategyLabel={stratDesc?.label ?? "Strategy"}
          paramSpecs={stratDesc?.params ?? []}
          values={cohort.params}
          disabled={isRunning}
          onChange={(paramKey, bound, value) =>
            onUpdateParam(cohort.id, paramKey, bound, value)
          }
          onReset={() =>
            onUpdate(cohort.id, { params: buildDefaultParams(stratDesc) })
          }
        />

        <button
          type="button"
          className="soc-btn remove-btn"
          disabled={isRunning || !canRemove}
          onClick={() => onRemove(cohort.id)}
          title="Remove Cohort"
          aria-label={`Remove ${cohort.name}`}
        >
          ×
        </button>
      </div>
    </div>
  );
}