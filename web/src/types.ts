export interface ChatMessage {
  role: 'system' | 'user' | 'assistant' | string;
  content: string;
}

export interface Usage {
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
}

export interface TraceSpan {
  name: string;
  provider?: string;
  start_ms: number;
  duration_ms: number;
  status: 'ok' | 'miss' | 'hit' | 'error' | 'fallback' | string;
  detail?: string;
}

export interface Trace {
  id: string;
  created_at: string;
  tenant_key: string;
  model: string;
  provider: string;
  prompt_preview: string;
  messages: ChatMessage[];
  response_content: string;
  stream: boolean;
  cache_status: 'HIT_EXACT' | 'HIT_SEMANTIC' | 'MISS' | 'BYPASS' | string;
  cache_similarity?: number;
  failover_count: number;
  status_code: number;
  error?: string;
  usage: Usage;
  cost_usd: number;
  saved_cost_usd: number;
  ttft_ms: number;
  total_latency_ms: number;
  spans: TraceSpan[];
}

export interface TenantBudget {
  tenant_key: string;
  label: string;
  rpm_limit: number;
  rpm_used: number;
  daily_budget_usd: number;
  daily_spend_usd: number;
  blocked_count: number;
}

export interface EvalCase {
  id: string;
  name: string;
  source_trace_id?: string;
  messages: ChatMessage[];
  must_contain?: string[];
  require_valid_json?: boolean;
  max_latency_ms?: number;
  baseline_model?: string;
  baseline_cost_usd?: number;
  baseline_latency_ms?: number;
  created_at: string;
}

export interface EvalResult {
  case_id: string;
  case_name: string;
  model: string;
  provider: string;
  passed: boolean;
  checks: string[];
  failures?: string[];
  latency_ms: number;
  cost_usd: number;
  latency_delta_ms: number;
  cost_delta_usd: number;
  output_preview: string;
}

export interface EvalRun {
  id: string;
  model: string;
  created_at: string;
  total_cases: number;
  passed_cases: number;
  total_cost_usd: number;
  avg_latency_ms: number;
  results: EvalResult[];
}

export interface Stats {
  total_requests: number;
  cache_hits: number;
  cache_hit_rate: number;
  cache_entries: number;
  failovers: number;
  rate_limited: number;
  total_spend_usd: number;
  total_saved_usd: number;
  avg_ttft_ms: number;
  avg_latency_ms: number;
  total_tokens: number;
  active_providers: string[];
}
