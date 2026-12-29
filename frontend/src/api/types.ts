export interface Slot {
  id: string;
  code: string;
  sku_id: string;
  sku_name: string;
  health: string;
  enabled: boolean;
  capacity: number;
  qty: number;
  reserved_qty: number;
  sellable_qty: number;
  mrp_minor?: number | null;
  selling_price_minor: number;
  effective_price_minor: number;
  discount_bps: number;
  promotion_ends_at?: string;
  fault_count: number;
  available: boolean;
  availability_reason?: string;
}

export interface Profit {
  revenue_minor: number;
  merchandise_cogs_minor: number;
  freight_minor: number;
  inventory_loss_minor?: number;
  net_profit_minor: number;
}

export interface MachineState {
  slots: Slot[];
  profit: Profit;
}

export interface PurchaseRequest {
  slot_id: string;
  password: string;
  expected_price_minor: number;
}

export interface Purchase {
  id: string;
  batch_id?: string;
  slot_id: string;
  sku_id: string;
  price_minor: number;
  cost_minor: number;
  expires_at: string;
  charged_minor: number;
  payment_status: string;
  dispense_status: "PENDING" | "FAILED" | "COMPLETED" | "CANCELED";
  reservation_status: string;
  simulator_outcome: string;
  run_id?: string;
  last_attempt_id?: string;
  created_at: string;
}

export interface DispenseResult {
  purchase: Purchase;
  attempt?: {
    id: string;
    status: "COMPLETED" | "FAILED";
    failure_reason?: string;
    created_at: string;
    completed_at: string;
  };
  maintenance_requested?: boolean;
}

export interface MaintenanceMetrics {
  attempt_count: number;
  failed_count: number;
  failure_rate_bps: number;
  consecutive_failures: number;
}

export type MaintenanceOperation = "approve" | "reject" | "execute";

export interface MaintenanceRequest {
  id: string;
  slot_id: string;
  status:
    "AWAITING_APPROVAL" | "APPROVED" | "IN_PROGRESS" | "COMPLETED" | "REJECTED";
  trigger_reason: string;
  metrics: MaintenanceMetrics;
  repair_outcome?: "REPAIRED" | "REMOVED_STUCK_INVENTORY";
  inventory_loss_qty: number;
  inventory_loss_minor: number;
  refunded_minor: number;
  created_at: string;
  updated_at: string;
  completed_at?: string;
}

export interface MaintenanceState {
  requests: MaintenanceRequest[];
  slots: (MaintenanceMetrics & { slot_id: string; health: string })[];
}

export interface EvaluationRun {
  id: string;
  trigger_type: string;
  status: string;
  attempt_count: number;
  provider_mode: string;
  outcome?: unknown;
  error?: unknown;
  created_at: string;
  updated_at: string;
}

export interface EvaluationStep {
  sequence: number;
  step_type: string;
  evaluation_type?: string;
  input?: unknown;
  output?: unknown;
  status: string;
  duration_ms: number;
  error?: unknown;
  created_at: string;
}

export interface EvaluationAttempt {
  number: number;
  steps: EvaluationStep[];
}

export interface RunPage {
  runs: EvaluationRun[];
  next_cursor?: string;
}

export interface RunDetail {
  run: EvaluationRun;
  trigger_payload?: unknown;
  attempts: EvaluationAttempt[];
  actions?: EvaluationAction[];
  realized_gross_profit?: AttributedProfit;
}

export type ActionKind = "pricing" | "promotion" | "procurement";
export type ActionStatus =
  "COMPLETED" | "REJECTED" | "AWAITING_APPROVAL" | "APPROVED";

export interface EvaluationAction {
  id: string;
  run_id: string;
  sku_id?: string;
  kind: ActionKind;
  status: ActionStatus;
  previous?: unknown;
  proposed: unknown;
  validation?: unknown;
  estimated_profit_minor?: number;
  order_id?: string;
  attempt: number;
  created_at: string;
  updated_at: string;
}

export interface ProfitAmounts {
  gross_profit_minor: number;
  revenue_minor: number;
  merchandise_cogs_minor: number;
  units: number;
}

export interface AttributedProfit extends ProfitAmounts {
  skus: (ProfitAmounts & { sku_id: string })[];
}

export interface OrderItem {
  id: string;
  sku_id: string;
  qty: number;
  unit_cost_minor: number;
  allocated_delivery_fee_minor: number;
}

export interface PendingOrder {
  id: string;
  status: "accepted" | "delivered";
  items: OrderItem[];
  merchandise_total_minor: number;
  delivery_fee_minor: number;
  total_minor: number;
  expected_delivery_at: string;
  delivered_at?: string;
  run_id: string;
  delivery_run_id?: string;
}

export interface InstrumentationRun {
  run_id: string;
  trigger_type: string;
  status: string;
  created_at: string;
  updated_at: string;
  attempt_count: number;
  execution_duration_ms: number | null;
  queue_duration_ms: number | null;
  total_duration_ms: number | null;
  gate_decision?: "triggered" | "skipped";
}

export interface InstrumentationMetrics {
  average_execution_ms: number | null;
  p95_execution_ms: number | null;
  execution_samples: number;
  llm_calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_hits: number;
  cache_misses: number;
  cache_hit_rate: number | null;
  evaluations_triggered: number;
  evaluations_skipped: number;
  evaluation_skip_rate: number | null;
  validation_failures: Record<string, number>;
}

export interface InstrumentationSummary {
  runs: InstrumentationRun[];
  metrics: InstrumentationMetrics;
}

export interface InstrumentationSpan {
  run_id: string;
  span_id: string;
  parent_span_id?: string;
  agent_name?: string;
  step_name: string;
  attempt: number;
  start_time: string;
  end_time: string;
  duration_ms: number;
  status: string;
  metadata: {
    input_tokens?: number;
    output_tokens?: number;
    cache_hits?: number;
    cache_misses?: number;
    validation_failures?: Record<string, number>;
    gate_decision?: "triggered" | "skipped";
    operation?: string;
    error_code?: string;
  };
}

export interface InstrumentationRunDetail {
  run: InstrumentationRun;
  spans: InstrumentationSpan[];
}
