import { useEffect, useState } from "react";
import {
  buildDefaultParams,
  DEFAULT_STRATEGIES,
  INITIAL_SIM_CONFIG,
} from "../constants/simulation";
import type {
  CohortSpec,
  SimConfig,
  StrategyDescriptor,
} from "../types/telemetry";

export function useSimConfig() {
  const [strategies, setStrategies] =
    useState<StrategyDescriptor[]>(DEFAULT_STRATEGIES);
  const [cfg, setCfg] = useState<SimConfig>(INITIAL_SIM_CONFIG);

  useEffect(() => {
    fetch("http://localhost:8080/api/strategies")
      .then((res) => (res.ok ? res.json() : null))
      .then((list: StrategyDescriptor[] | null) => {
        if (Array.isArray(list) && list.length > 0) {
          setStrategies(list);
        }
      })
      .catch(() => {
        // Keep DEFAULT_STRATEGIES fallback
      });
  }, []);

  const updateConfig = (patch: Partial<SimConfig>) => {
    setCfg((prev) => ({ ...prev, ...patch }));
  };

  const addCohortGroup = () => {
    const defaultStrat = strategies[0] ?? DEFAULT_STRATEGIES[0];
    const idx = cfg.cohorts.length + 1;
    setCfg((prev) => ({
      ...prev,
      cohorts: [
        ...prev.cohorts,
        {
          id: `grp-${Date.now()}`,
          name: `${defaultStrat.label} #${idx}`,
          strategyType: defaultStrat.type,
          agentCount: 50,
          minCapitalRupees: 10000,
          maxCapitalRupees: 50000,
          params: buildDefaultParams(defaultStrat),
        },
      ],
    }));
  };

  const updateCohort = (id: string, patch: Partial<CohortSpec>) => {
    setCfg((prev) => ({
      ...prev,
      cohorts: prev.cohorts.map((c) => (c.id === id ? { ...c, ...patch } : c)),
    }));
  };

  const updateCohortParam = (
    cohortId: string,
    paramKey: string,
    bound: "min" | "max",
    value: number
  ) => {
    setCfg((prev) => ({
      ...prev,
      cohorts: prev.cohorts.map((c) => {
        if (c.id !== cohortId) return c;
        const current = c.params[paramKey] ?? { min: value, max: value };
        return {
          ...c,
          params: {
            ...c.params,
            [paramKey]: { ...current, [bound]: value },
          },
        };
      }),
    }));
  };

  const removeCohort = (id: string) => {
    setCfg((prev) => {
      if (prev.cohorts.length <= 1) return prev;
      return {
        ...prev,
        cohorts: prev.cohorts.filter((c) => c.id !== id),
      };
    });
  };

  return {
    cfg,
    strategies,
    updateConfig,
    addCohortGroup,
    updateCohort,
    updateCohortParam,
    removeCohort,
  };
}