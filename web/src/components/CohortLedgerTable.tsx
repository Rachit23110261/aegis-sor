import { fmtRupees } from "../utils/formatters";

export interface CohortLedgerRow {
  name: string;
  agentCount: number;
  netInventory: number;
  totalCashRupees: number;
  totalPnlRupees: number;
  totalFeesRupees?: number;
}

interface CohortLedgerTableProps {
  cohorts: CohortLedgerRow[];
  totalFeesCollectedRupees?: number;
  makerFeeBps?: number;
  takerFeeBps?: number;
}

export function CohortLedgerTable({
  cohorts,
  totalFeesCollectedRupees,
  makerFeeBps,
  takerFeeBps,
}: CohortLedgerTableProps) {
  const totalAgents = cohorts.reduce((acc, c) => acc + c.agentCount, 0);
  const netMarketInventory = cohorts.reduce((acc, c) => acc + c.netInventory, 0);
  const totalMarketCash = cohorts.reduce((acc, c) => acc + c.totalCashRupees, 0);
  const netMarketPnl = cohorts.reduce((acc, c) => acc + c.totalPnlRupees, 0);
  const sumCohortFees = cohorts.reduce(
    (acc, c) => acc + (c.totalFeesRupees ?? 0),
    0
  );
  const collectedFees = totalFeesCollectedRupees ?? sumCohortFees;
  const closedSystemResidual = netMarketPnl + collectedFees;

  const rateLabel =
    makerFeeBps !== undefined && takerFeeBps !== undefined
      ? ` (${makerFeeBps} / ${takerFeeBps} bps)`
      : "";

  return (
    <div className="panel">
      <div
        className="panel-header"
        style={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          gap: "12px",
          flexWrap: "wrap",
        }}
      >
        <span>AGENT COHORT LEDGERS</span>
        <span style={{ fontSize: "0.82rem", fontWeight: 600 }}>
          Fees &amp; Taxes Collected:{" "}
          <strong>{fmtRupees(collectedFees)}</strong>
          {rateLabel}
        </span>
      </div>
      <table className="data-table">
        <thead>
          <tr>
            <th>Cohort</th>
            <th>Agents</th>
            <th>Net Inventory</th>
            <th>Cash Balance</th>
            <th>Fees / Taxes</th>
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
              <td>{fmtRupees(c.totalFeesRupees ?? 0)}</td>
              <td className={c.totalPnlRupees >= 0 ? "bid" : "ask"}>
                <strong>{fmtRupees(c.totalPnlRupees)}</strong>
              </td>
            </tr>
          ))}
        </tbody>
        {cohorts.length > 0 && (
          <tfoot>
            <tr style={{ borderTop: "1px solid var(--border, #2a3242)" }}>
              <td>
                <strong>Market / Exchange Total</strong>
              </td>
              <td>
                <strong>{totalAgents}</strong>
              </td>
              <td>
                <strong>{netMarketInventory.toLocaleString()} sh</strong>
              </td>
              <td>
                <strong>{fmtRupees(totalMarketCash)}</strong>
              </td>
              <td>
                <strong>{fmtRupees(collectedFees)}</strong>
              </td>
              <td className={netMarketPnl >= 0 ? "bid" : "ask"}>
                <strong>{fmtRupees(netMarketPnl)}</strong>
              </td>
            </tr>
            <tr>
              <td
                colSpan={6}
                style={{ fontSize: "0.78rem", opacity: 0.78, paddingTop: "4px" }}
              >
                Closed-System Accounting Check (Net Cohort PnL + Fees &amp; Taxes
                Collected): <strong>{fmtRupees(closedSystemResidual)}</strong>
              </td>
            </tr>
          </tfoot>
        )}
      </table>
    </div>
  );
}