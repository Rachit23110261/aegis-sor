import { fmtRupees } from "../utils/formatters";

export interface CohortLedgerRow {
  name: string;
  agentCount: number;
  netInventory: number;
  totalCashRupees: number;
  totalPnlRupees: number;
}

interface CohortLedgerTableProps {
  cohorts: CohortLedgerRow[];
}

export function CohortLedgerTable({ cohorts }: CohortLedgerTableProps) {
  return (
    <div className="panel">
      <div className="panel-header">
        <span>AGENT COHORT LEDGERS</span>
      </div>
      <table className="data-table">
        <thead>
          <tr>
            <th>Cohort</th>
            <th>Agents</th>
            <th>Net Inventory</th>
            <th>Cash Balance</th>
            <th>Total MTM PnL</th>
          </tr>
        </thead>
        <tbody>
          {cohorts.map((c) => (
            <tr key={c.name}>
              <td>
                <strong>{c.name}</strong>
              </td>
              <td>{c.agentCount}</td>
              <td>{c.netInventory.toLocaleString()} sh</td>
              <td>{fmtRupees(c.totalCashRupees)}</td>
              <td className={c.totalPnlRupees >= 0 ? "bid" : "ask"}>
                <strong>{fmtRupees(c.totalPnlRupees)}</strong>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}