import type { useManagerQueues } from "../../hooks/useManagerQueues";
import { ActionDetails, actionTitle } from "./ActionDetails";
import { OrderTerms } from "./OrderTerms";

interface ManagerQueuesProps {
  queues: ReturnType<typeof useManagerQueues>;
  skuNames: ReadonlyMap<string, string>;
  onShowRun: (id: string) => void;
}

function Feedback({ message, error }: { message?: string; error?: boolean }) {
  if (!message) return null;
  return (
    <p
      className={`notice${error ? " error" : ""}`}
      role={error ? "alert" : "status"}
    >
      {message}
    </p>
  );
}

export function ManagerQueues({
  queues,
  skuNames,
  onShowRun,
}: ManagerQueuesProps) {
  return (
    <>
      <section className="panel" aria-labelledby="approvals-heading">
        <h2 id="approvals-heading">Pending approvals</h2>
        <Feedback message={queues.actionsError} error />
        <Feedback {...queues.feedback.actions} />
        {!queues.actions && !queues.actionsError && (
          <Feedback message="Loading approvals…" />
        )}
        {queues.actions?.length === 0 && (
          <p className="notice">No approvals pending.</p>
        )}
        {queues.actions?.map((action) => {
          const busy = queues.busy.has(`actions:${action.id}`);
          return (
            <article className="manager-card" key={action.id}>
              <h3>{actionTitle(action, skuNames)}</h3>
              <ActionDetails action={action} skuNames={skuNames} />
              <div className="manager-buttons">
                <button
                  className="secondary small"
                  type="button"
                  onClick={() => onShowRun(action.run_id)}
                >
                  View evaluation
                </button>
                <button
                  className="secondary small"
                  type="button"
                  disabled={busy}
                  onClick={() => void queues.act(action.id, "reject")}
                >
                  Reject
                </button>
                <button
                  className="small"
                  type="button"
                  disabled={busy}
                  onClick={() => void queues.act(action.id, "approve")}
                >
                  {busy ? "Saving…" : "Approve"}
                </button>
              </div>
            </article>
          );
        })}
      </section>
      <section className="panel" aria-labelledby="orders-heading">
        <h2 id="orders-heading">Pending deliveries</h2>
        <Feedback message={queues.ordersError} error />
        <Feedback {...queues.feedback.orders} />
        {!queues.orders && !queues.ordersError && (
          <Feedback message="Loading orders…" />
        )}
        {queues.orders?.length === 0 && (
          <p className="notice">No orders awaiting delivery.</p>
        )}
        {queues.orders?.map((order) => {
          const busy = queues.busy.has(`orders:${order.id}`);
          return (
            <article className="manager-card" key={order.id}>
              <h3>Order {order.id}</h3>
              <ul className="order-items">
                {order.items.map((item) => (
                  <li key={item.id}>
                    {item.qty} × {skuNames.get(item.sku_id) ?? item.sku_id}
                  </li>
                ))}
              </ul>
              <OrderTerms quote={order} />
              <div className="manager-buttons">
                <button
                  className="secondary small"
                  type="button"
                  onClick={() => onShowRun(order.run_id)}
                >
                  View evaluation
                </button>
                <button
                  className="small"
                  type="button"
                  disabled={busy}
                  onClick={() => void queues.act(order.id, "deliver")}
                >
                  {busy ? "Receiving…" : "Mock deliver"}
                </button>
              </div>
            </article>
          );
        })}
      </section>
    </>
  );
}
