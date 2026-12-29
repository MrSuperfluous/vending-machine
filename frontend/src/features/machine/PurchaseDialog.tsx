import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";

import { ApiError, errorMessage } from "../../api/client";
import { money } from "../../components/format";

export interface PurchaseIntent {
  slotId: string;
  product: string;
  priceMinor: number;
  key: string;
}

interface PurchaseDialogProps {
  intent: PurchaseIntent;
  retry: boolean;
  onReviewPrice: () => Promise<void>;
  onClose: () => void;
  onPurchase: (intent: PurchaseIntent, password: string) => Promise<void>;
}

export function PurchaseDialog({
  intent,
  retry,
  onReviewPrice,
  onClose,
  onPurchase,
}: PurchaseDialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const pending = useRef(false);
  const [password, setPassword] = useState("");
  const [processing, setProcessing] = useState(false);
  const [error, setError] = useState<string>();
  const [stale, setStale] = useState(false);

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    element.showModal();
    return () => element.close();
  }, []);

  async function perform(action: () => Promise<void>) {
    if (pending.current) return;
    pending.current = true;
    setProcessing(true);
    setError(undefined);
    try {
      await action();
    } catch (cause) {
      setError(errorMessage(cause));
      if (cause instanceof ApiError && cause.code === "price_changed")
        setStale(true);
    } finally {
      pending.current = false;
      setProcessing(false);
    }
  }

  return (
    <dialog
      aria-labelledby="purchase-heading"
      ref={dialog}
      onCancel={(event) => {
        event.preventDefault();
        if (!pending.current) onClose();
      }}
    >
      <h2 id="purchase-heading">
        {retry ? "Retry purchase of" : "Buy"} {intent.product}
      </h2>
      <p className="quote">One unit · {money(intent.priceMinor)}</p>
      <p className="dialog-note">Reserve the item, then select Dispense.</p>
      <form
        onSubmit={(event: FormEvent<HTMLFormElement>) => {
          event.preventDefault();
          if (!stale) void perform(() => onPurchase(intent, password));
        }}
      >
        <label htmlFor="purchase-password">Purchase password</label>
        <input
          id="purchase-password"
          type="password"
          inputMode="numeric"
          autoComplete="off"
          value={password}
          onChange={(event) => setPassword(event.target.value)}
          required
          disabled={processing || stale}
          aria-describedby={error ? "purchase-error" : undefined}
        />
        {error && (
          <p id="purchase-error" className="notice error" role="alert">
            {error}
          </p>
        )}
        {processing && (
          <p className="dialog-note" role="status">
            {stale ? "Loading current price…" : "Confirming purchase…"}
          </p>
        )}
        <div className="dialog-actions">
          <button
            type="button"
            className="secondary"
            onClick={onClose}
            disabled={processing}
          >
            {stale ? "Close" : "Cancel"}
          </button>
          {stale ? (
            <button
              type="button"
              disabled={processing}
              onClick={() => void perform(onReviewPrice)}
            >
              Review current price
            </button>
          ) : (
            <button type="submit" disabled={processing || !password}>
              Confirm purchase
            </button>
          )}
        </div>
      </form>
    </dialog>
  );
}
