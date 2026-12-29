import type { EvaluationAction } from "../../api/types";
import { Evidence, evidenceObject } from "../../components/Evidence";
import { dateTime, money, words } from "../../components/format";
import { OrderTerms } from "./OrderTerms";
import type { OrderTermsData } from "./OrderTerms";

export function actionTitle(
  action: EvaluationAction,
  skuNames: ReadonlyMap<string, string>,
) {
  return action.sku_id
    ? `${words(action.kind)} · ${skuNames.get(action.sku_id) ?? action.sku_id}`
    : words(action.kind);
}

function quoteTerms(raw: unknown): OrderTermsData | undefined {
  const quote = evidenceObject(raw);
  if (
    typeof quote.merchandise_total_minor !== "number" ||
    typeof quote.delivery_fee_minor !== "number" ||
    typeof quote.total_minor !== "number" ||
    typeof quote.expected_delivery_at !== "string"
  )
    return undefined;

  return {
    merchandise_total_minor: quote.merchandise_total_minor,
    delivery_fee_minor: quote.delivery_fee_minor,
    total_minor: quote.total_minor,
    expected_delivery_at: quote.expected_delivery_at,
  };
}

function ProcurementSummary({
  proposed,
  skuNames,
}: {
  proposed: Record<string, unknown>;
  skuNames: ReadonlyMap<string, string>;
}) {
  const quote = quoteTerms(proposed.quote);
  const items = Array.isArray(proposed.items) ? proposed.items : [];

  return (
    <>
      <ul className="order-items">
        {items.map((raw: unknown) => {
          const item = evidenceObject(raw);
          if (typeof item.sku_id !== "string" || typeof item.qty !== "number")
            return null;
          return (
            <li key={item.sku_id}>
              {item.qty} × {skuNames.get(item.sku_id) ?? item.sku_id}
            </li>
          );
        })}
      </ul>
      {quote && <OrderTerms quote={quote} />}
    </>
  );
}

const percent = new Intl.NumberFormat("en-IN", {
  style: "percent",
  maximumFractionDigits: 2,
});

function SlotProposal({
  action,
  proposed,
}: {
  action: EvaluationAction;
  proposed: Record<string, unknown>;
}) {
  const previous = evidenceObject(action.previous);
  const combined = evidenceObject(proposed.combined ?? proposed);
  const recommendation = evidenceObject(proposed.recommendation ?? proposed);
  if (
    action.kind === "pricing" &&
    typeof combined.selling_price_minor === "number"
  ) {
    return (
      <p className="manager-date">
        Selling price{" "}
        <strong>
          {typeof previous.selling_price_minor === "number" &&
            `${money(previous.selling_price_minor)} → `}
          {money(combined.selling_price_minor)}
        </strong>
      </p>
    );
  }
  if (
    action.kind === "promotion" &&
    typeof combined.discount_bps === "number"
  ) {
    return (
      <p className="manager-date">
        Discount{" "}
        <strong>{percent.format(combined.discount_bps / 10_000)}</strong>
        {typeof recommendation.promotion_minutes === "number" &&
          ` · ${recommendation.promotion_minutes} min`}
      </p>
    );
  }
  return null;
}

export function ActionDetails({
  action,
  skuNames,
}: {
  action: EvaluationAction;
  skuNames: ReadonlyMap<string, string>;
}) {
  const proposed = evidenceObject(action.proposed);
  const { rationale } = evidenceObject(proposed.recommendation ?? proposed);

  return (
    <>
      {action.kind === "procurement" ? (
        <ProcurementSummary proposed={proposed} skuNames={skuNames} />
      ) : (
        <SlotProposal action={action} proposed={proposed} />
      )}
      {typeof rationale === "string" && (
        <p className="manager-date">{rationale}</p>
      )}
      {typeof action.estimated_profit_minor === "number" && (
        <p className="manager-date">
          Estimated impact{" "}
          <strong>{money(action.estimated_profit_minor)}</strong>
        </p>
      )}
      <p className="manager-date">
        Attempt {action.attempt} · Updated{" "}
        <time dateTime={action.updated_at}>{dateTime(action.updated_at)}</time>
        {action.order_id && <span> · Order {action.order_id}</span>}
      </p>
      <Evidence label="Previous values" data={action.previous} />
      <Evidence label="Proposed values" data={action.proposed} />
      <Evidence label="Action validation" data={action.validation} />
    </>
  );
}
