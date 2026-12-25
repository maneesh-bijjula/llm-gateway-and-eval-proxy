import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  Coins,
  Database,
  Flame,
  Gauge,
  Layers,
  Play,
  Plus,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  Trash2,
  XCircle,
  Zap,
} from 'lucide-react';
import type { EvalCase, EvalRun, Stats, TenantBudget, Trace } from './types';

type Tab = 'playground' | 'traces' | 'evals' | 'budgets';

interface Preset {
  label: string;
  tag: string;
  prompt: string;
  fault?: '' | 'primary_500' | 'primary_429';
}

const PRESETS: Preset[] = [
  {
    label: 'Raft Consensus',
    tag: 'Seed Cache',
    prompt: 'Explain Raft consensus algorithm',
  },
  {
    label: 'Paraphrased Raft',
    tag: 'Semantic Hit',
    prompt: 'Please explain the Raft consensus algorithm?',
  },
  {
    label: 'Failover Demo',
    tag: 'Primary 500',
    prompt: 'Explain transactional outbox pattern for microservices',
    fault: 'primary_500',
  },
  {
    label: 'JSON Contract',
    tag: 'Structured',
    prompt: 'Return a JSON health check payload with status ok',
  },
];

const MODELS = ['gpt-4o-mini', 'gpt-4o', 'claude-sonnet', 'gemini-flash', 'mock-fast', 'mock-accurate'];

function fmtUSD(v: number): string {
  if (!v) return '$0.0000';
  if (v < 0.01) return `$${v.toFixed(6)}`;
  return `$${v.toFixed(4)}`;
}

function fmtTime(iso: string): string {
  try {
    return new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  } catch {
    return iso;
  }
}

function CacheBadge({ status, sim }: { status: string; sim?: number }) {
  if (status === 'HIT_EXACT') {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
        EXACT HIT
      </span>
    );
  }
  if (status === 'HIT_SEMANTIC') {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-cyan-500/30 bg-cyan-500/15 px-2 py-0.5 text-[11px] font-medium text-cyan-300">
        SEMANTIC {sim ? `${Math.round(sim * 100)}%` : 'HIT'}
      </span>
    );
  }
  if (status === 'BYPASS') {
    return (
      <span className="inline-flex items-center rounded-full border border-slate-700 bg-slate-800/80 px-2 py-0.5 text-[11px] font-medium text-slate-300">
        BYPASS
      </span>
    );
  }
  return (
    <span className="inline-flex items-center rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-300">
      MISS
    </span>
  );
}

function spanColor(status: string): string {
  switch (status) {
    case 'hit':
      return 'bg-emerald-500';
    case 'error':
      return 'bg-rose-500';
    case 'fallback':
      return 'bg-amber-400';
    case 'miss':
      return 'bg-sky-500';
    default:
      return 'bg-indigo-400';
  }
}

export default function App() {
  const [tab, setTab] = useState<Tab>('playground');
  const [stats, setStats] = useState<Stats | null>(null);
  const [traces, setTraces] = useState<Trace[]>([]);
  const [budgets, setBudgets] = useState<TenantBudget[]>([]);
  const [evalCases, setEvalCases] = useState<EvalCase[]>([]);
  const [evalRuns, setEvalRuns] = useState<EvalRun[]>([]);
  const [loading, setLoading] = useState(false);
  const [banner, setBanner] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  // Playground state
  const [model, setModel] = useState('gpt-4o-mini');
  const [tenantKey, setTenantKey] = useState('demo-default');
  const [fault, setFault] = useState<'' | 'primary_500' | 'primary_429'>('');
  const [stream, setStream] = useState(true);
  const [cacheBypass, setCacheBypass] = useState(false);
  const [prompt, setPrompt] = useState('Explain Raft consensus algorithm');
  const [sending, setSending] = useState(false);
  const [output, setOutput] = useState('');
  const [lastMeta, setLastMeta] = useState<{
    traceId: string;
    cache: string;
    provider: string;
    status: number;
    elapsedMs: number;
  } | null>(null);

  // Traces state
  const [selectedTraceId, setSelectedTraceId] = useState<string | null>(null);
  const [promoteName, setPromoteName] = useState('');
  const [promoteMustContain, setPromoteMustContain] = useState('');
  const [promoteJson, setPromoteJson] = useState(false);

  // Evals state
  const [evalModel, setEvalModel] = useState('gpt-4o-mini');
  const [runningEvals, setRunningEvals] = useState(false);
  const [showAddEval, setShowAddEval] = useState(false);
  const [newEvalName, setNewEvalName] = useState('');
  const [newEvalPrompt, setNewEvalPrompt] = useState('');
  const [newEvalContain, setNewEvalContain] = useState('');
  const [newEvalJson, setNewEvalJson] = useState(false);

  // Budgets & Metrics state
  const [editTenant, setEditTenant] = useState('demo-default');
  const [editLabel, setEditLabel] = useState('Default Demo Tenant');
  const [editRpm, setEditRpm] = useState(30);
  const [editBudgetUsd, setEditBudgetUsd] = useState(5);
  const [metricsText, setMetricsText] = useState<string | null>(null);

  const flash = useCallback((kind: 'ok' | 'err', text: string) => {
    setBanner({ kind, text });
    window.setTimeout(() => setBanner((prev) => (prev?.text === text ? null : prev)), 4000);
  }, []);

  const refreshAll = useCallback(async () => {
    setLoading(true);
    try {
      const [sRes, tRes, bRes, eRes] = await Promise.all([
        fetch('/api/stats'),
        fetch('/api/traces'),
        fetch('/api/budgets'),
        fetch('/api/evals'),
      ]);
      if (sRes.ok) setStats(await sRes.json());
      if (tRes.ok) {
        const data = await tRes.json();
        const items: Trace[] = data.items ?? [];
        setTraces(items);
        setSelectedTraceId((prev) => (prev && items.some((x) => x.id === prev) ? prev : items[0]?.id ?? null));
      }
      if (bRes.ok) {
        const data = await bRes.json();
        setBudgets(data.items ?? []);
      }
      if (eRes.ok) {
        const data = await eRes.json();
        setEvalCases(data.cases ?? []);
        setEvalRuns(data.runs ?? []);
      }
    } catch {
      flash('err', 'Unable to reach gateway backend on :8088');
    } finally {
      setLoading(false);
    }
  }, [flash]);

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  const sendPrompt = async () => {
    if (!prompt.trim() || sending) return;
    setSending(true);
    setOutput('');
    setLastMeta(null);
    const t0 = performance.now();

    try {
      const res = await fetch('/v1/chat/completions', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-Tenant-Key': tenantKey.trim() || 'demo-default',
        },
        body: JSON.stringify({
          model,
          messages: [{ role: 'user', content: prompt }],
          stream,
          x_cache_bypass: cacheBypass,
          x_simulate_fault: fault || undefined,
        }),
      });

      const cacheHeader = res.headers.get('X-Gateway-Cache') ?? 'BYPASS';
      const provHeader = res.headers.get('X-Gateway-Provider') ?? (stream ? 'sse-stream' : 'gateway');
      const traceId = res.headers.get('X-Gateway-Trace-ID') ?? '';

      if (!res.ok) {
        const errBody = await res.json().catch(() => ({ error: { message: res.statusText } }));
        const msg = errBody?.error?.message ?? `HTTP ${res.status}`;
        setOutput(`Error (${res.status}): ${msg}`);
        setLastMeta({
          traceId,
          cache: cacheHeader,
          provider: provHeader,
          status: res.status,
          elapsedMs: Math.round(performance.now() - t0),
        });
        await refreshAll();
        return;
      }

      if (stream && res.body) {
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';
        let assembled = '';
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const lines = buffer.split('\n');
          buffer = lines.pop() ?? '';
          for (const line of lines) {
            const trimmed = line.trim();
            if (!trimmed.startsWith('data:')) continue;
            const payload = trimmed.slice(5).trim();
            if (payload === '[DONE]') continue;
            try {
              const parsed = JSON.parse(payload);
              const delta = parsed?.choices?.[0]?.delta?.content ?? '';
              if (delta) {
                assembled += delta;
                setOutput(assembled);
              }
            } catch {
              // ignore partial chunk
            }
          }
        }
        setLastMeta({
          traceId,
          cache: cacheHeader,
          provider: cacheHeader.startsWith('HIT') ? 'semantic-cache' : provHeader,
          status: res.status,
          elapsedMs: Math.round(performance.now() - t0),
        });
      } else {
        const data = await res.json();
        const text = data?.choices?.[0]?.message?.content ?? '';
        setOutput(text);
        setLastMeta({
          traceId,
          cache: cacheHeader,
          provider: provHeader,
          status: res.status,
          elapsedMs: Math.round(performance.now() - t0),
        });
      }
      await refreshAll();
    } catch (err) {
      setOutput(`Network error: ${String(err)}`);
    } finally {
      setSending(false);
    }
  };

  const selectedTrace = traces.find((t) => t.id === selectedTraceId) ?? null;

  const promoteSelectedTrace = async () => {
    if (!selectedTrace) return;
    const mustContain = promoteMustContain
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const res = await fetch(`/api/traces/${selectedTrace.id}/promote`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: promoteName.trim() || undefined,
        must_contain: mustContain,
        require_valid_json: promoteJson,
        max_latency_ms: 2000,
      }),
    });
    if (res.ok) {
      flash('ok', 'Saved trace as golden eval case');
      setPromoteName('');
      setPromoteMustContain('');
      setPromoteJson(false);
      await refreshAll();
    } else {
      flash('err', 'Failed to promote trace');
    }
  };

  const createEvalCase = async () => {
    if (!newEvalName.trim() || !newEvalPrompt.trim()) {
      flash('err', 'Provide a case name and prompt');
      return;
    }
    const res = await fetch('/api/evals', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: newEvalName.trim(),
        messages: [{ role: 'user', content: newEvalPrompt.trim() }],
        must_contain: newEvalContain
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        require_valid_json: newEvalJson,
        max_latency_ms: 2000,
      }),
    });
    if (res.ok) {
      flash('ok', 'Added golden eval case');
      setNewEvalName('');
      setNewEvalPrompt('');
      setNewEvalContain('');
      setNewEvalJson(false);
      setShowAddEval(false);
      await refreshAll();
    } else {
      flash('err', 'Could not create eval case');
    }
  };

  const runEvalSuite = async () => {
    setRunningEvals(true);
    try {
      const res = await fetch('/api/evals/run', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ model: evalModel }),
      });
      if (res.ok) {
        const run: EvalRun = await res.json();
        flash('ok', `Replay complete: ${run.passed_cases}/${run.total_cases} passed on ${run.model}`);
        await refreshAll();
      } else {
        flash('err', 'Eval replay failed');
      }
    } finally {
      setRunningEvals(false);
    }
  };

  const saveBudgetPolicy = async () => {
    const res = await fetch('/api/budgets', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        tenant_key: editTenant.trim(),
        label: editLabel.trim(),
        rpm_limit: Number(editRpm),
        daily_budget_usd: Number(editBudgetUsd),
      }),
    });
    if (res.ok) {
      flash('ok', `Updated budget policy for ${editTenant}`);
      await refreshAll();
    } else {
      flash('err', 'Failed to update budget policy');
    }
  };

  const clearCache = async () => {
    const res = await fetch('/api/cache/clear', { method: 'POST' });
    if (res.ok) {
      flash('ok', 'Semantic cache cleared');
      await refreshAll();
    }
  };

  const loadMetrics = async () => {
    const res = await fetch('/metrics');
    if (res.ok) {
      setMetricsText(await res.text());
    }
  };

  return (
    <div className="mx-auto max-w-7xl px-4 py-6 sm:px-6 lg:px-8">
      {/* Header */}
      <header className="mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-emerald-500/40 bg-emerald-500/10 text-emerald-400">
            <Activity className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-lg font-semibold tracking-tight text-white">
              LLM Gateway &amp; Eval Proxy
            </h1>
            <p className="text-xs text-slate-400">
              OpenAI-compatible Go proxy · semantic cache · failover · budget guard · trace-to-eval replay
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-900/70 px-3 py-1.5 text-xs text-slate-300">
            <span className="h-2 w-2 rounded-full bg-emerald-400 shadow-[0_0_8px_rgba(52,211,153,0.8)]" />
            <span>{stats?.active_providers?.join(' → ') || 'connecting...'}</span>
          </div>
          <a
            href="/metrics"
            target="_blank"
            rel="noreferrer"
            className="rounded-lg border border-slate-800 bg-slate-900/70 px-3 py-1.5 text-xs font-medium text-slate-300 transition hover:border-slate-600 hover:text-white"
          >
            /metrics
          </a>
          <button
            type="button"
            onClick={() => void refreshAll()}
            className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-900/70 px-3 py-1.5 text-xs font-medium text-slate-300 transition hover:border-slate-600 hover:text-white"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            Refresh
          </button>
        </div>
      </header>

      {banner && (
        <div
          role="status"
          className={`mb-4 flex items-center gap-2 rounded-lg border px-3 py-2 text-xs font-medium ${
            banner.kind === 'ok'
              ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-200'
              : 'border-rose-500/30 bg-rose-500/10 text-rose-200'
          }`}
        >
          {banner.kind === 'ok' ? <CheckCircle2 className="h-4 w-4" /> : <XCircle className="h-4 w-4" />}
          {banner.text}
        </div>
      )}

      {/* KPI Strip */}
      <section className="mb-6 grid grid-cols-2 gap-3 md:grid-cols-3 lg:grid-cols-6">
        <KpiCard icon={<Layers className="h-4 w-4 text-sky-400" />} label="Requests" value={String(stats?.total_requests ?? 0)} />
        <KpiCard
          icon={<Sparkles className="h-4 w-4 text-emerald-400" />}
          label="Cache Hit Rate"
          value={`${Math.round((stats?.cache_hit_rate ?? 0) * 100)}%`}
          sub={`${stats?.cache_entries ?? 0} entries`}
        />
        <KpiCard icon={<Flame className="h-4 w-4 text-amber-400" />} label="Failovers" value={String(stats?.failovers ?? 0)} />
        <KpiCard icon={<ShieldAlert className="h-4 w-4 text-rose-400" />} label="Rate Limited" value={String(stats?.rate_limited ?? 0)} />
        <KpiCard
          icon={<Coins className="h-4 w-4 text-emerald-300" />}
          label="Est. Saved"
          value={fmtUSD(stats?.total_saved_usd ?? 0)}
          sub={`spend ${fmtUSD(stats?.total_spend_usd ?? 0)}`}
        />
        <KpiCard
          icon={<Gauge className="h-4 w-4 text-indigo-400" />}
          label="Avg TTFT"
          value={`${stats?.avg_ttft_ms ?? 0} ms`}
          sub={`avg ${stats?.avg_latency_ms ?? 0} ms`}
        />
      </section>

      {/* Tabs */}
      <nav className="mb-6 flex gap-1 overflow-x-auto rounded-xl border border-slate-800/80 bg-slate-900/60 p-1">
        {(
          [
            ['playground', 'Live Playground', Zap],
            ['traces', `Traces (${traces.length})`, Activity],
            ['evals', `Eval Replay (${evalCases.length})`, CheckCircle2],
            ['budgets', 'Budgets & Cache', Database],
          ] as const
        ).map(([id, label, Icon]) => (
          <button
            key={id}
            type="button"
            onClick={() => setTab(id)}
            className={`inline-flex cursor-pointer items-center gap-2 whitespace-nowrap rounded-lg px-4 py-2 text-xs font-medium transition ${
              tab === id
                ? 'bg-emerald-500/15 text-emerald-300 ring-1 ring-emerald-500/30'
                : 'text-slate-400 hover:bg-slate-800/70 hover:text-slate-200'
            }`}
          >
            <Icon className="h-3.5 w-3.5" />
            {label}
          </button>
        ))}
      </nav>

      {/* Playground Tab */}
      {tab === 'playground' && (
        <div className="grid gap-5 lg:grid-cols-12">
          <div className="space-y-4 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-5">
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-semibold text-white">Send Proxy Request</h2>
              <code className="text-[11px] text-slate-400">POST /v1/chat/completions</code>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <label className="block space-y-1 text-xs">
                <span className="text-slate-400">Model</span>
                <select
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-2 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
                >
                  {MODELS.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
              </label>

              <label className="block space-y-1 text-xs">
                <span className="text-slate-400">Tenant Key</span>
                <input
                  value={tenantKey}
                  onChange={(e) => setTenantKey(e.target.value)}
                  placeholder="demo-default"
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-2 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
                />
              </label>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="block space-y-1 text-xs">
                <span className="text-slate-400">Inject Upstream Fault</span>
                <select
                  value={fault}
                  onChange={(e) => setFault(e.target.value as '' | 'primary_500' | 'primary_429')}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-2 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
                >
                  <option value="">None (healthy primary)</option>
                  <option value="primary_500">primary_500 (failover test)</option>
                  <option value="primary_429">primary_429 (rate-limit failover)</option>
                </select>
              </label>

              <div className="flex flex-col justify-end gap-2 pb-1 text-xs text-slate-300">
                <label className="inline-flex cursor-pointer items-center gap-2">
                  <input
                    type="checkbox"
                    checked={stream}
                    onChange={(e) => setStream(e.target.checked)}
                    className="rounded border-slate-600 bg-slate-950 accent-emerald-500"
                  />
                  Stream SSE tokens
                </label>
                <label className="inline-flex cursor-pointer items-center gap-2">
                  <input
                    type="checkbox"
                    checked={cacheBypass}
                    onChange={(e) => setCacheBypass(e.target.checked)}
                    className="rounded border-slate-600 bg-slate-950 accent-emerald-500"
                  />
                  Bypass semantic cache
                </label>
              </div>
            </div>

            <div className="space-y-1.5">
              <span className="text-xs text-slate-400">Quick Demos</span>
              <div className="grid grid-cols-2 gap-2">
                {PRESETS.map((p) => (
                  <button
                    key={p.label}
                    type="button"
                    onClick={() => {
                      setPrompt(p.prompt);
                      setFault(p.fault ?? '');
                    }}
                    className="cursor-pointer rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 py-2 text-left transition hover:border-emerald-500/40"
                  >
                    <div className="text-xs font-medium text-slate-200">{p.label}</div>
                    <div className="text-[10px] text-emerald-400/90">{p.tag}</div>
                  </button>
                ))}
              </div>
            </div>

            <label className="block space-y-1 text-xs">
              <span className="text-slate-400">User Prompt</span>
              <textarea
                rows={4}
                value={prompt}
                onChange={(e) => setPrompt(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-slate-950 p-3 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
              />
            </label>

            <button
              type="button"
              disabled={sending}
              onClick={() => void sendPrompt()}
              className="inline-flex w-full cursor-pointer items-center justify-center gap-2 rounded-lg bg-emerald-500 px-4 py-2.5 text-xs font-semibold text-slate-950 transition hover:bg-emerald-400 disabled:opacity-60"
            >
              <Play className="h-3.5 w-3.5 fill-current" />
              {sending ? 'Proxying request…' : stream ? 'Send Streaming Request' : 'Send Completion Request'}
            </button>
          </div>

          <div className="flex flex-col rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-7">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-white">Response &amp; Routing Outcome</h2>
              {lastMeta && (
                <div className="flex flex-wrap items-center gap-2 text-[11px]">
                  <span
                    className={`rounded-full px-2 py-0.5 font-medium ${
                      lastMeta.status < 400
                        ? 'bg-emerald-500/15 text-emerald-300'
                        : 'bg-rose-500/15 text-rose-300'
                    }`}
                  >
                    HTTP {lastMeta.status}
                  </span>
                  <CacheBadge status={lastMeta.cache} />
                  <span className="rounded-full border border-slate-700 bg-slate-800 px-2 py-0.5 text-slate-300">
                    {lastMeta.elapsedMs} ms
                  </span>
                </div>
              )}
            </div>

            <div className="flex-1 rounded-xl border border-slate-800 bg-slate-950 p-4 font-mono text-xs leading-relaxed text-slate-200 whitespace-pre-wrap min-h-[260px]">
              {output || (
                <span className="text-slate-500">
                  Run “Raft Consensus” then “Paraphrased Raft” to see a semantic cache hit, or pick “Failover Demo” to watch primary_500 recover automatically.
                </span>
              )}
            </div>

            {lastMeta?.traceId && (
              <div className="mt-3 flex items-center justify-between text-xs text-slate-400">
                <span>
                  Trace <code className="text-slate-300">{lastMeta.traceId}</code>
                </span>
                <button
                  type="button"
                  onClick={() => {
                    setSelectedTraceId(lastMeta.traceId);
                    setTab('traces');
                  }}
                  className="cursor-pointer font-medium text-emerald-400 hover:text-emerald-300"
                >
                  Inspect waterfall →
                </button>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Traces Tab */}
      {tab === 'traces' && (
        <div className="grid gap-5 lg:grid-cols-12">
          <div className="rounded-2xl border border-slate-800/80 bg-slate-900/60 p-4 lg:col-span-6">
            <h2 className="mb-3 text-sm font-semibold text-white">Recent Request Traces</h2>
            {traces.length === 0 ? (
              <p className="py-12 text-center text-xs text-slate-500">
                No traces yet. Send a request from the Playground tab.
              </p>
            ) : (
              <div className="max-h-[540px] space-y-2 overflow-y-auto pr-1">
                {traces.map((tr) => {
                  const active = tr.id === selectedTraceId;
                  return (
                    <button
                      key={tr.id}
                      type="button"
                      onClick={() => setSelectedTraceId(tr.id)}
                      className={`w-full cursor-pointer rounded-xl border p-3 text-left transition ${
                        active
                          ? 'border-emerald-500/50 bg-emerald-500/5'
                          : 'border-slate-800 bg-slate-950/60 hover:border-slate-700'
                      }`}
                    >
                      <div className="mb-1 flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span
                            className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                              tr.status_code < 400
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : 'bg-rose-500/20 text-rose-300'
                            }`}
                          >
                            {tr.status_code}
                          </span>
                          <CacheBadge status={tr.cache_status} sim={tr.cache_similarity} />
                          {tr.failover_count > 0 && (
                            <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[10px] text-amber-300">
                              <AlertTriangle className="h-3 w-3" />
                              {tr.failover_count} failover
                            </span>
                          )}
                        </div>
                        <span className="text-[11px] text-slate-500">{fmtTime(tr.created_at)}</span>
                      </div>
                      <p className="truncate text-xs font-medium text-slate-200">{tr.prompt_preview}</p>
                      <div className="mt-1.5 flex flex-wrap gap-3 text-[11px] text-slate-400">
                        <span>{tr.model}</span>
                        <span>{tr.provider || '—'}</span>
                        <span>{tr.total_latency_ms} ms</span>
                        <span>{tr.saved_cost_usd > 0 ? `saved ${fmtUSD(tr.saved_cost_usd)}` : fmtUSD(tr.cost_usd)}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          <div className="rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-6">
            {!selectedTrace ? (
              <p className="py-12 text-center text-xs text-slate-500">Select a trace to view its span waterfall.</p>
            ) : (
              <div className="space-y-5">
                <div>
                  <div className="mb-1 flex items-center justify-between gap-2">
                    <h3 className="text-sm font-semibold text-white">Trace Waterfall</h3>
                    <code className="text-[11px] text-slate-400">{selectedTrace.id}</code>
                  </div>
                  <p className="text-xs text-slate-400">
                    Tenant <span className="text-slate-200">{selectedTrace.tenant_key}</span> · TTFT{' '}
                    <span className="text-slate-200">{selectedTrace.ttft_ms} ms</span> · Total{' '}
                    <span className="text-slate-200">{selectedTrace.total_latency_ms} ms</span>
                  </p>
                </div>

                {/* Waterfall bars */}
                <div className="space-y-2.5 rounded-xl border border-slate-800 bg-slate-950/80 p-4">
                  {selectedTrace.spans.map((sp, i) => {
                    const total = Math.max(selectedTrace.total_latency_ms, 1);
                    const leftPct = Math.min(92, (sp.start_ms / total) * 100);
                    const widthPct = Math.max(4, Math.min(100 - leftPct, (Math.max(sp.duration_ms, 0.5) / total) * 100));
                    return (
                      <div key={`${sp.name}-${i}`} className="space-y-1">
                        <div className="flex items-center justify-between text-[11px]">
                          <span className="font-mono text-slate-200">
                            {sp.name}
                            {sp.provider ? <span className="text-slate-400"> ({sp.provider})</span> : null}
                          </span>
                          <span className="text-slate-400">
                            {sp.duration_ms} ms · <span className="uppercase">{sp.status}</span>
                          </span>
                        </div>
                        <div className="relative h-2.5 overflow-hidden rounded-full bg-slate-900">
                          <div
                            className={`absolute top-0 bottom-0 rounded-full ${spanColor(sp.status)}`}
                            style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                          />
                        </div>
                        {sp.detail && <div className="text-[10px] text-slate-500">{sp.detail}</div>}
                      </div>
                    );
                  })}
                </div>

                <div className="space-y-2">
                  <div className="text-xs font-medium text-slate-300">Response Snapshot</div>
                  <pre className="max-h-40 overflow-auto rounded-xl border border-slate-800 bg-slate-950 p-3 text-xs text-slate-200 whitespace-pre-wrap">
                    {selectedTrace.response_content || selectedTrace.error || '(empty)'}
                  </pre>
                </div>

                {/* Promote trace to eval case */}
                <div className="space-y-2.5 rounded-xl border border-emerald-500/20 bg-emerald-500/5 p-4">
                  <div className="text-xs font-semibold text-emerald-300">Save Trace as Golden Eval Case</div>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <input
                      value={promoteName}
                      onChange={(e) => setPromoteName(e.target.value)}
                      placeholder="Case name (optional)"
                      className="rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
                    />
                    <input
                      value={promoteMustContain}
                      onChange={(e) => setPromoteMustContain(e.target.value)}
                      placeholder="Must contain (comma-separated)"
                      className="rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-xs text-slate-100 focus:border-emerald-500 focus:outline-none"
                    />
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-300">
                      <input
                        type="checkbox"
                        checked={promoteJson}
                        onChange={(e) => setPromoteJson(e.target.checked)}
                        className="accent-emerald-500"
                      />
                      Require valid JSON
                    </label>
                    <button
                      type="button"
                      onClick={() => void promoteSelectedTrace()}
                      className="cursor-pointer rounded-lg bg-emerald-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400"
                    >
                      Save as Eval
                    </button>
                  </div>
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Evals Tab */}
      {tab === 'evals' && (
        <div className="space-y-5">
          <div className="flex flex-col gap-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h2 className="text-sm font-semibold text-white">Golden Eval Replay Suite</h2>
              <p className="text-xs text-slate-400">
                Replay saved production traces against any candidate model to catch regressions, latency spikes, and cost drift.
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <select
                value={evalModel}
                onChange={(e) => setEvalModel(e.target.value)}
                className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
              >
                {MODELS.map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </select>
              <button
                type="button"
                disabled={runningEvals}
                onClick={() => void runEvalSuite()}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-emerald-500 px-3.5 py-2 text-xs font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-60"
              >
                <Play className="h-3.5 w-3.5 fill-current" />
                {runningEvals ? 'Running…' : 'Run Replay Suite'}
              </button>
              <button
                type="button"
                onClick={() => setShowAddEval((v) => !v)}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-xs font-medium text-slate-200 hover:bg-slate-700"
              >
                <Plus className="h-3.5 w-3.5" />
                Add Case
              </button>
            </div>
          </div>

          {showAddEval && (
            <div className="grid gap-3 rounded-2xl border border-slate-700 bg-slate-900/90 p-5 sm:grid-cols-2">
              <input
                value={newEvalName}
                onChange={(e) => setNewEvalName(e.target.value)}
                placeholder="Case name (e.g. Redis Cache Summary)"
                className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
              />
              <input
                value={newEvalContain}
                onChange={(e) => setNewEvalContain(e.target.value)}
                placeholder="Required substrings (comma-separated)"
                className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
              />
              <textarea
                rows={2}
                value={newEvalPrompt}
                onChange={(e) => setNewEvalPrompt(e.target.value)}
                placeholder="User prompt"
                className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100 sm:col-span-2"
              />
              <div className="flex items-center justify-between sm:col-span-2">
                <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-300">
                  <input
                    type="checkbox"
                    checked={newEvalJson}
                    onChange={(e) => setNewEvalJson(e.target.checked)}
                    className="accent-emerald-500"
                  />
                  Require valid JSON
                </label>
                <button
                  type="button"
                  onClick={() => void createEvalCase()}
                  className="cursor-pointer rounded-lg bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400"
                >
                  Save Eval Case
                </button>
              </div>
            </div>
          )}

          <div className="grid gap-5 lg:grid-cols-12">
            <div className="space-y-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-5">
              <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">
                Saved Cases ({evalCases.length})
              </h3>
              {evalCases.map((ec) => (
                <div key={ec.id} className="rounded-xl border border-slate-800 bg-slate-950/70 p-3.5">
                  <div className="text-xs font-semibold text-white">{ec.name}</div>
                  <div className="mt-1 truncate text-[11px] text-slate-400">
                    {ec.messages?.[ec.messages.length - 1]?.content}
                  </div>
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {ec.must_contain?.map((tok) => (
                      <span
                        key={tok}
                        className="rounded border border-sky-500/25 bg-sky-500/10 px-1.5 py-0.5 text-[10px] text-sky-300"
                      >
                        contains: {tok}
                      </span>
                    ))}
                    {ec.require_valid_json && (
                      <span className="rounded border border-purple-500/25 bg-purple-500/10 px-1.5 py-0.5 text-[10px] text-purple-300">
                        valid JSON
                      </span>
                    )}
                    {ec.max_latency_ms ? (
                      <span className="rounded border border-slate-700 bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-300">
                        ≤ {ec.max_latency_ms} ms
                      </span>
                    ) : null}
                  </div>
                </div>
              ))}
            </div>

            <div className="space-y-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-7">
              <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">
                Replay Runs ({evalRuns.length})
              </h3>
              {evalRuns.length === 0 ? (
                <p className="py-10 text-center text-xs text-slate-500">
                  Click “Run Replay Suite” to benchmark your golden cases.
                </p>
              ) : (
                evalRuns.map((run) => (
                  <div key={run.id} className="space-y-3 rounded-xl border border-slate-800 bg-slate-950/70 p-4">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <span className="text-xs font-semibold text-white">{run.model}</span>
                        <span
                          className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                            run.passed_cases === run.total_cases
                              ? 'bg-emerald-500/15 text-emerald-300'
                              : 'bg-amber-500/15 text-amber-300'
                          }`}
                        >
                          {run.passed_cases}/{run.total_cases} passed
                        </span>
                      </div>
                      <div className="text-[11px] text-slate-400">
                        {fmtUSD(run.total_cost_usd)} · avg {run.avg_latency_ms} ms · {fmtTime(run.created_at)}
                      </div>
                    </div>
                    <div className="space-y-2">
                      {run.results.map((r) => (
                        <div key={r.case_id} className="rounded-lg border border-slate-800/80 bg-slate-900/60 p-2.5">
                          <div className="flex items-center justify-between text-xs">
                            <span className="flex items-center gap-1.5 font-medium text-slate-200">
                              {r.passed ? (
                                <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
                              ) : (
                                <XCircle className="h-3.5 w-3.5 text-rose-400" />
                              )}
                              {r.case_name}
                            </span>
                            <span className="text-[11px] text-slate-400">
                              {r.latency_ms} ms · {fmtUSD(r.cost_usd)}
                            </span>
                          </div>
                          {r.failures && r.failures.length > 0 && (
                            <div className="mt-1 text-[11px] text-rose-300">{r.failures.join(' · ')}</div>
                          )}
                        </div>
                      ))}
                    </div>
                  </div>
                ))
              )}
            </div>
          </div>
        </div>
      )}

      {/* Budgets & Cache Tab */}
      {tab === 'budgets' && (
        <div className="grid gap-5 lg:grid-cols-12">
          <div className="space-y-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5 lg:col-span-7">
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-semibold text-white">Tenant Rate Limits &amp; Daily Budgets</h2>
              <button
                type="button"
                onClick={() => void clearCache()}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-1.5 text-xs font-medium text-rose-300 hover:bg-rose-500/20"
              >
                <Trash2 className="h-3.5 w-3.5" />
                Clear Semantic Cache ({stats?.cache_entries ?? 0})
              </button>
            </div>

            {budgets.length === 0 ? (
              <p className="py-10 text-center text-xs text-slate-500">
                Send a request first to inspect tenant RPM and spend meters.
              </p>
            ) : (
              <div className="space-y-3">
                {budgets.map((b) => {
                  const rpmPct = b.rpm_limit > 0 ? Math.min(100, (b.rpm_used / b.rpm_limit) * 100) : 0;
                  const usdPct = b.daily_budget_usd > 0 ? Math.min(100, (b.daily_spend_usd / b.daily_budget_usd) * 100) : 0;
                  return (
                    <div key={b.tenant_key} className="rounded-xl border border-slate-800 bg-slate-950/70 p-4 space-y-3">
                      <div className="flex items-center justify-between">
                        <div>
                          <div className="text-xs font-semibold text-white">{b.label || b.tenant_key}</div>
                          <code className="text-[11px] text-slate-400">{b.tenant_key}</code>
                        </div>
                        {b.blocked_count > 0 && (
                          <span className="rounded-full border border-rose-500/30 bg-rose-500/10 px-2 py-0.5 text-[11px] text-rose-300">
                            {b.blocked_count} blocked
                          </span>
                        )}
                      </div>
                      <Meter label={`RPM: ${b.rpm_used} / ${b.rpm_limit}`} pct={rpmPct} color="bg-sky-400" />
                      <Meter
                        label={`Daily USD: ${fmtUSD(b.daily_spend_usd)} / ${fmtUSD(b.daily_budget_usd)}`}
                        pct={usdPct}
                        color="bg-emerald-400"
                      />
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          <div className="space-y-5 lg:col-span-5">
            <div className="space-y-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5">
              <h3 className="text-sm font-semibold text-white">Update Tenant Policy</h3>
              <label className="block space-y-1 text-xs">
                <span className="text-slate-400">Tenant Key</span>
                <input
                  value={editTenant}
                  onChange={(e) => setEditTenant(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
                />
              </label>
              <label className="block space-y-1 text-xs">
                <span className="text-slate-400">Label</span>
                <input
                  value={editLabel}
                  onChange={(e) => setEditLabel(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
                />
              </label>
              <div className="grid grid-cols-2 gap-3">
                <label className="block space-y-1 text-xs">
                  <span className="text-slate-400">RPM Limit</span>
                  <input
                    type="number"
                    min={1}
                    value={editRpm}
                    onChange={(e) => setEditRpm(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
                  />
                </label>
                <label className="block space-y-1 text-xs">
                  <span className="text-slate-400">Daily Budget (USD)</span>
                  <input
                    type="number"
                    step="0.5"
                    min={0}
                    value={editBudgetUsd}
                    onChange={(e) => setEditBudgetUsd(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
                  />
                </label>
              </div>
              <button
                type="button"
                onClick={() => void saveBudgetPolicy()}
                className="w-full cursor-pointer rounded-lg bg-emerald-500 px-4 py-2 text-xs font-semibold text-slate-950 hover:bg-emerald-400"
              >
                Save Policy
              </button>
            </div>

            <div className="space-y-3 rounded-2xl border border-slate-800/80 bg-slate-900/60 p-5">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-semibold text-white">Prometheus Metrics</h3>
                <button
                  type="button"
                  onClick={() => void loadMetrics()}
                  className="cursor-pointer rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs text-slate-200 hover:bg-slate-700"
                >
                  Load /metrics
                </button>
              </div>
              {metricsText && (
                <pre className="max-h-56 overflow-auto rounded-xl border border-slate-800 bg-slate-950 p-3 text-[11px] text-emerald-300">
                  {metricsText}
                </pre>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function KpiCard({
  icon,
  label,
  value,
  sub,
}: {
  icon: React.ReactNode;
  label: string;
  value: string;
  sub?: string;
}) {
  return (
    <div className="rounded-xl border border-slate-800/80 bg-slate-900/60 p-3.5">
      <div className="mb-1.5 flex items-center justify-between">
        <span className="text-[11px] font-medium text-slate-400">{label}</span>
        {icon}
      </div>
      <div className="text-lg font-semibold tracking-tight text-white">{value}</div>
      {sub && <div className="mt-0.5 text-[10px] text-slate-500">{sub}</div>}
    </div>
  );
}

function Meter({ label, pct, color }: { label: string; pct: number; color: string }) {
  return (
    <div className="space-y-1">
      <div className="flex justify-between text-[11px] text-slate-300">
        <span>{label}</span>
        <span>{Math.round(pct)}%</span>
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-slate-900">
        <div className={`h-full rounded-full transition-all ${pct > 85 ? 'bg-rose-500' : color}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}
