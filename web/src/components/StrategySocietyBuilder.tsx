import type { CohortSpec, StrategyDescriptor } from "../types/telemetry";
import { CohortCard } from "./CohortCard";

interface StrategySocietyBuilderProps {
  cohorts: CohortSpec[];
  strategies: StrategyDescriptor[];
  isRunning: boolean;
  onAddCohort: () => void;
  onUpdateCohort: (id: string, patch: Partial<CohortSpec>) => void;
  onUpdateCohortParam: (
    cohortId: string,
    paramKey: string,
    bound: "min" | "max",
    value: number
  ) => void;
  onRemoveCohort: (id: string) => void;
}

export function StrategySocietyBuilder({
  cohorts,
  strategies,
  isRunning,
  onAddCohort,
  onUpdateCohort,
  onUpdateCohortParam,
  onRemoveCohort,
}: StrategySocietyBuilderProps) {
  const totalAgents = cohorts.reduce((acc, c) => acc + c.agentCount, 0);

  return (
    <section className="panel society-panel">
      <div className="panel-header">
        <span>
          BROKER STRATEGY SOCIETY ({totalAgents} TOTAL BROKERS — INDIVIDUALIZED
          RANDOMIZED PARAMS)
        </span>
        <button
          type="button"
          className="btn primary"
          disabled={isRunning}
          onClick={onAddCohort}
        >
          + Add Strategy Cohort
        </button>
      </div>

      <div className="society-list">
        {cohorts.map((cohort) => (
          <CohortCard
            key={cohort.id}
            cohort={cohort}
            strategies={strategies}
            isRunning={isRunning}
            canRemove={cohorts.length > 1}
            onUpdate={onUpdateCohort}
            onUpdateParam={onUpdateCohortParam}
            onRemove={onRemoveCohort}
          />
        ))}
      </div>
    </section>
  );
}