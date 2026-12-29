import { api } from "../api/client";
import type { MaintenanceOperation, MaintenanceRequest } from "../api/types";
import {
  useIdempotentOperations,
  useOperationalQueue,
} from "./useOperationalQueue";

interface MaintenanceIntent {
  id: string;
  operation: MaintenanceOperation;
}

export function useMaintenance(onChange: () => void) {
  const queue = useOperationalQueue(api.getMaintenance);
  const operations = useIdempotentOperations(
    ({ id, operation }: MaintenanceIntent, key, signal) =>
      api.maintain(id, operation, key, signal),
    (result) => {
      queue.setData(
        (current) =>
          current && {
            ...current,
            requests: current.requests.map((request) =>
              request.id === result.id ? result : request,
            ),
          },
      );
    },
    () => {
      void queue.refresh(true);
      onChange();
    },
  );

  return {
    state: queue.data,
    error: queue.error,
    refresh: queue.refresh,
    busy: operations.busy,
    failures: operations.failures,
    act: (request: MaintenanceRequest, operation: MaintenanceOperation) =>
      operations.run(request.slot_id, `${operation}:${request.id}`, {
        id: request.id,
        operation,
      }),
  };
}
