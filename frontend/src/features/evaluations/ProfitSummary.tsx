import type { Profit } from "../../api/types";
import { money } from "../../components/format";

export function ProfitSummary({ profit }: { profit?: Profit }) {
  return (
    <section className="panel profit-panel" aria-labelledby="profit-heading">
      <h2 id="profit-heading">Profit</h2>
      {profit ? (
        <>
          <div className="profit-total">
            <span>Net profit</span>
            <strong>{money(profit.net_profit_minor)}</strong>
          </div>
          <dl className="profit-breakdown">
            <div>
              <dt>Revenue</dt>
              <dd>{money(profit.revenue_minor)}</dd>
            </div>
            <div>
              <dt>Merchandise cost</dt>
              <dd>{money(profit.merchandise_cogs_minor)}</dd>
            </div>
            <div>
              <dt>Freight</dt>
              <dd>{money(profit.freight_minor)}</dd>
            </div>
            {!!profit.inventory_loss_minor && (
              <div>
                <dt>Inventory loss</dt>
                <dd>{money(profit.inventory_loss_minor)}</dd>
              </div>
            )}
          </dl>
        </>
      ) : (
        <p className="notice">Profit is available once machine data loads.</p>
      )}
    </section>
  );
}
