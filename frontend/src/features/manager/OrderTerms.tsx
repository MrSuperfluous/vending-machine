import { dateTime, money } from "../../components/format";

export interface OrderTermsData {
  merchandise_total_minor: number;
  delivery_fee_minor: number;
  total_minor: number;
  expected_delivery_at: string;
}

export function OrderTerms({ quote }: { quote: OrderTermsData }) {
  return (
    <>
      <dl className="manager-amounts">
        <div>
          <dt>Merchandise</dt>
          <dd>{money(quote.merchandise_total_minor)}</dd>
        </div>
        <div>
          <dt>Freight</dt>
          <dd>{money(quote.delivery_fee_minor)}</dd>
        </div>
        <div>
          <dt>Total</dt>
          <dd>{money(quote.total_minor)}</dd>
        </div>
      </dl>
      <p className="manager-date">
        Expected{" "}
        <time dateTime={quote.expected_delivery_at}>
          {dateTime(quote.expected_delivery_at)}
        </time>
      </p>
    </>
  );
}
