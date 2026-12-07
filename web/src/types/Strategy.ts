export interface ParamRange {
  min: number;
  max: number;
}

export interface StrategyParamSpec {
  key: string;
  label: string;
  unit: string;
  kind: "int" | "float";
  step: number;
  defaultMin: number;
  defaultMax: number;
  absMin?: number;
  absMax?: number;
}

export interface BuiltinStrategyDescriptor {
  type: string;
  label: string;
  params: StrategyParamSpec[];
}

export interface AegisScriptSource {
  language: "aegis-script";
  code: string;
}

export interface StrategyVersionItem {
  id: string;
  strategyId: string;
  versionNum: number;
  dslSource: AegisScriptSource;
  paramSchema: StrategyParamSpec[];
  isLiquidityProvider: boolean;
  createdAt: string;
}

export interface CustomStrategyCatalogItem {
  id: string;
  ownerId: string;
  name: string;
  description: string;
  isShareable: boolean;
  championVersionId?: string | null;
  createdAt: string;
  updatedAt: string;
  versions: StrategyVersionItem[];
}

export interface BlackboxOpponentItem {
  strategyId: string;
  latestVersionId: string;
  versionNum: number;
  name: string;
  description: string;
  ownerUsername: string;
  paramSchema: StrategyParamSpec[];
  isLiquidityProvider: boolean;
  updatedAt: string;
}

export interface StrategyCatalog {
  builtin: BuiltinStrategyDescriptor[];
  mine: CustomStrategyCatalogItem[];
  blackboxOpponents: BlackboxOpponentItem[];
}

export interface CohortSpec {
  id: string;
  name: string;
  strategyType: string;
  customVersionId?: string;
  visibility?: "own" | "blackbox";
  agentCount: number;
  minCapitalRupees: number;
  maxCapitalRupees: number;
  params: Record<string, ParamRange>;
}

export interface SimConfig {
  p0Rupees: number;
  cohorts: CohortSpec[];
  totalTicks: number;
  tickIntervalMs: number;
  seed: number;
}