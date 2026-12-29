const batchDateFields = new Set(["expiresat", "batchexpiry", "receivedexpiry"]);

function omitBatchDates(key: string, value: unknown) {
  return batchDateFields.has(key.replaceAll("_", "").toLowerCase())
    ? undefined
    : value;
}

export function Evidence({ label, data }: { label: string; data: unknown }) {
  if (data == null) return null;
  return (
    <details className="evidence">
      <summary>{label}</summary>
      <pre>{JSON.stringify(data, omitBatchDates, 2)}</pre>
    </details>
  );
}

export function evidenceObject(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}
