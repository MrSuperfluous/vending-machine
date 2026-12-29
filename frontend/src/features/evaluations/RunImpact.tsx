import type { AttributedProfit } from "../../api/types";
import { money } from "../../components/format";

export function RunImpact({
  estimate,
  profit,
  skuNames,
}: {
  estimate?: number;
  profit?: AttributedProfit;
  skuNames: ReadonlyMap<string, string>;
}) {
  return (
    <section className="run-impact" aria-label="Run profit impact">
      <dl className="manager-amounts run-amounts">
        <div>
          <dt>Estimated profit impact</dt>
          <dd>{estimate === undefined ? "—" : money(estimate)}</dd>
        </div>
        <div>
          <dt>Realized gross profit</dt>
          <dd>{profit ? money(profit.gross_profit_minor) : "—"}</dd>
        </div>
      </dl>
      {profit && (
        <div className="attributed-profit">
          <h4>Gross profit by SKU</h4>
          {profit.skus.length === 0 ? (
            <p>No attributed sales yet.</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th scope="col">SKU</th>
                  <th scope="col">Units</th>
                  <th scope="col">Revenue</th>
                  <th scope="col">Cost</th>
                  <th scope="col">Gross profit</th>
                </tr>
              </thead>
              <tbody>
                {profit.skus.map((sku) => (
                  <tr key={sku.sku_id}>
                    <th scope="row">
                      {skuNames.get(sku.sku_id) ?? sku.sku_id}
                    </th>
                    <td>{sku.units}</td>
                    <td>{money(sku.revenue_minor)}</td>
                    <td>{money(sku.merchandise_cogs_minor)}</td>
                    <td>{money(sku.gross_profit_minor)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}
    </section>
  );
}
