import { useCallback, useEffect, useState } from "react";
import { useAuth } from "../context/AuthContext";
import type {
  BuiltinStrategyDescriptor,
  CohortSpec,
  CustomStrategyCatalogItem,
  ParamRange,
  StrategyCatalog,
  StrategyParamSpec,
  StrategyVersionItem,
} from "../types/Strategy";
import type { SimConfig } from "../types/telemetry";
import { apiUrl } from "../config/endpoints";

const DEFAULT_COHORTS: CohortSpec[] = [
  {
    id: "grp-1",
    name: "Retail Mean Reversion (25K–1.5L)",
    strategyType: "mean_reversion",
    agentCount: 1,
    minCapitalRupees: 25_000,
    maxCapitalRupees: 150_000,
    params: {
      lookback: { min: 10, max: 45 },
      deviationBps: { min: 2, max: 14 },
      orderQty: { min: 1, max: 5 },
    },
  },
  {
    id: "grp-2",
    name: "Momentum Takers (2L–5L)",
    strategyType: "momentum",
    agentCount: 1,
    minCapitalRupees: 200_000,
    maxCapitalRupees: 500_000,
    params: {
      fastWindow: { min: 4, max: 10 },
      slowWindow: { min: 15, max: 40 },
      breakoutBps: { min: 2, max: 12 },
      orderQty: { min: 2, max: 8 },
      cooldownTicks: { min: 2, max: 8 },
    },
  },
  {
    id: "grp-3",
    name: "Institutional MR (15L–30L)",
    strategyType: "mean_reversion",
    agentCount: 1,
    minCapitalRupees: 1_500_000,
    maxCapitalRupees: 3_000_000,
    params: {
      lookback: { min: 15, max: 60 },
      deviationBps: { min: 3, max: 18 },
      orderQty: { min: 5, max: 25 },
    },
  },
];

export function getLatestVersion(item: CustomStrategyCatalogItem): StrategyVersionItem | undefined {
  if (!item.versions || item.versions.length === 0) return undefined;
  return item.versions[0]; // Sorted by version_num DESC from Postgres
}

export function extractCustomSchema(item: CustomStrategyCatalogItem): StrategyParamSpec[] {
  return getLatestVersion(item)?.paramSchema ?? [];
}

function buildDefaultParams(specs: StrategyParamSpec[]): Record<string, ParamRange> {
  const out: Record<string, ParamRange> = {};
  for (const p of specs) {
    out[p.key] = { min: p.defaultMin, max: p.defaultMax };
  }
  return out;
}

export function useSimConfig() {
  const { user } = useAuth();

  const [catalog, setCatalog] = useState<StrategyCatalog>({
    builtin: [],
    mine: [],
    blackboxOpponents: [],
  });

  const [cfg, setCfg] = useState<SimConfig>({
    p0Rupees: 2500,
    makerFeeBps: 0.5,
    takerFeeBps: 2.0,
    cohorts: DEFAULT_COHORTS,
    totalTicks: 1000,
    tickIntervalMs: 2,
    seed: 42,
  });

  const refreshCatalog = useCallback(async () => {
    try {
      const catRes = await fetch(apiUrl("/api/strategies/catalog"), {
      credentials: "include",
      });
      if (catRes.ok) {
        const data = (await catRes.json()) as Partial<StrategyCatalog>;
        setCatalog({
          builtin: data.builtin ?? [],
          mine: data.mine ?? [],
          blackboxOpponents: data.blackboxOpponents ?? [],
        });
        return;
      }
    } catch {
      // Fallback below
    }

    try {
      const res = await fetch(apiUrl("/api/strategies"), {
      credentials: "include",
      });
      if (res.ok) {
        const builtin = (await res.json()) as BuiltinStrategyDescriptor[];
        setCatalog({ builtin: builtin ?? [], mine: [], blackboxOpponents: [] });
      }
    } catch {
      // Keep current catalog on transient failure
    }
  }, []);

  useEffect(() => {
    void refreshCatalog();
  }, [refreshCatalog, user?.id]);

  const updateConfig = useCallback((patch: Partial<SimConfig>) => {
    setCfg((prev) => ({ ...prev, ...patch }));
  }, []);

  const addCohortGroup = useCallback(
    (preset?: Partial<CohortSpec>) => {
      const firstBuiltin = catalog.builtin[0];
      const defaultType = preset?.strategyType ?? firstBuiltin?.type ?? "mean_reversion";
      const defaultParams =
        preset?.params ?? (firstBuiltin ? buildDefaultParams(firstBuiltin.params) : {});

      const newCohort: CohortSpec = {
        id: `grp-${Date.now()}-${Math.floor(Math.random() * 1000)}`,
        name: preset?.name ?? `${firstBuiltin?.label ?? "New Cohort"}`,
        strategyType: defaultType,
        customVersionId: preset?.customVersionId,
        visibility: preset?.visibility,
        agentCount: preset?.agentCount ?? 25,
        minCapitalRupees: preset?.minCapitalRupees ?? 50_000,
        maxCapitalRupees: preset?.maxCapitalRupees ?? 200_000,
        params: defaultParams,
      };

      setCfg((prev) => ({
        ...prev,
        cohorts: [...prev.cohorts, newCohort],
      }));
    },
    [catalog.builtin]
  );

  const selectCohortStrategy = useCallback(
    (cohortId: string, selectionValue: string) => {
      setCfg((prev) => ({
        ...prev,
        cohorts: prev.cohorts.map((c) => {
          if (c.id !== cohortId) return c;

          if (selectionValue.startsWith("own:")) {
            const verId = selectionValue.slice("own:".length);
            const found = catalog.mine.find((m) =>
              m.versions?.some((v) => v.id === verId)
            );
            const matchedVer = found?.versions?.find((v) => v.id === verId);
            const schema = matchedVer?.paramSchema ?? [];
            return {
              ...c,
              strategyType: "custom_dsl",
              customVersionId: verId,
              visibility: "own",
              name: found ? `${found.name} (Custom)` : c.name,
              params: buildDefaultParams(schema),
            };
          }

          if (selectionValue.startsWith("blackbox:")) {
            const verId = selectionValue.slice("blackbox:".length);
            const found = catalog.blackboxOpponents.find(
              (b) => b.latestVersionId === verId
            );
            const author = found?.ownerUsername || "Community";
            return {
              ...c,
              strategyType: "blackbox",
              customVersionId: verId,
              visibility: "blackbox",
              name: found ? `${found.name} (@${author})` : "Black-Box Opponent",
              params: {},
            };
          }

          const builtin = catalog.builtin.find((b) => b.type === selectionValue);
          return {
            ...c,
            strategyType: selectionValue,
            customVersionId: undefined,
            visibility: undefined,
            name: builtin ? builtin.label : c.name,
            params: builtin ? buildDefaultParams(builtin.params) : {},
          };
        }),
      }));
    },
    [catalog]
  );

  const updateCohort = useCallback((id: string, patch: Partial<CohortSpec>) => {
    setCfg((prev) => ({
      ...prev,
      cohorts: prev.cohorts.map((c) => (c.id === id ? { ...c, ...patch } : c)),
    }));
  }, []);

  const updateCohortParam = useCallback(
    (id: string, paramKey: string, bound: "min" | "max", value: number) => {
      setCfg((prev) => ({
        ...prev,
        cohorts: prev.cohorts.map((c) => {
          if (c.id !== id) return c;
          const existing = c.params[paramKey] ?? { min: value, max: value };
          return {
            ...c,
            params: {
              ...c.params,
              [paramKey]: { ...existing, [bound]: value },
            },
          };
        }),
      }));
    },
    []
  );

  const removeCohort = useCallback((id: string) => {
    setCfg((prev) => ({
      ...prev,
      cohorts: prev.cohorts.filter((c) => c.id !== id),
    }));
  }, []);

  return {
    cfg,
    catalog,
    strategies: catalog.builtin,
    refreshCatalog,
    updateConfig,
    addCohortGroup,
    selectCohortStrategy,
    updateCohort,
    updateCohortParam,
    removeCohort,
  };
}