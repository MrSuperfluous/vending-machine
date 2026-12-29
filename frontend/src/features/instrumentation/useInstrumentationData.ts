import { useEffect, useState } from "react";

import { errorMessage } from "../../api/client";

export function useInstrumentationData<T>(
  load: (signal: AbortSignal) => Promise<T>,
) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<string>();
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    let next: number | undefined;

    async function refresh() {
      try {
        const result = await load(controller.signal);
        if (!controller.signal.aborted) {
          setData(result);
          setError(undefined);
        }
      } catch (cause) {
        if (!controller.signal.aborted) setError(errorMessage(cause));
      } finally {
        if (!controller.signal.aborted) next = window.setTimeout(refresh, 4000);
      }
    }

    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(next);
    };
  }, [load, revision]);

  return {
    data,
    error,
    refresh: () => setRevision((previous) => previous + 1),
  };
}
