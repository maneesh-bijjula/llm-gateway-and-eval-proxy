package limiter

import (
	"fmt"
	"sync"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

type tenantState struct {
	label          string
	rpmLimit       int
	windowStart    time.Time
	windowCount    int
	dailyBudgetUSD float64
	spendDay       string
	dailySpendUSD  float64
	blockedCount   int64
}

// Manager enforces per-API-key fixed-window RPM rate limits and daily USD budgets.
type Manager struct {
	mu                 sync.Mutex
	defaultRPM         int
	defaultDailyBudget float64
	tenants            map[string]*tenantState
}

// Decision reports whether a request is allowed to proceed.
type Decision struct {
	Allowed         bool
	StatusCode      int
	RetryAfterSec   int
	Reason          string
}

// New constructs a Manager with default tenant guardrails.
func New(defaultRPM int, defaultDailyBudget float64) *Manager {
	if defaultRPM <= 0 {
		defaultRPM = 60
	}
	if defaultDailyBudget <= 0 {
		defaultDailyBudget = 2.50
	}
	return &Manager{
		defaultRPM:         defaultRPM,
		defaultDailyBudget: defaultDailyBudget,
		tenants:            make(map[string]*tenantState),
	}
}

func (m *Manager) getOrCreateLocked(key string, now time.Time) *tenantState {
	t, ok := m.tenants[key]
	if !ok {
		t = &tenantState{
			label:          key,
			rpmLimit:       m.defaultRPM,
			windowStart:    now.Truncate(time.Minute),
			dailyBudgetUSD: m.defaultDailyBudget,
			spendDay:       now.UTC().Format("2006-01-02"),
		}
		m.tenants[key] = t
	}
	curWindow := now.Truncate(time.Minute)
	if !t.windowStart.Equal(curWindow) {
		t.windowStart = curWindow
		t.windowCount = 0
	}
	curDay := now.UTC().Format("2006-01-02")
	if t.spendDay != curDay {
		t.spendDay = curDay
		t.dailySpendUSD = 0
	}
	return t
}

// CheckAndReserve verifies RPM and budget guardrails atomically.
func (m *Manager) CheckAndReserve(key string) Decision {
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()

	t := m.getOrCreateLocked(key, now)
	if t.windowCount >= t.rpmLimit {
		t.blockedCount++
		retry := int(t.windowStart.Add(time.Minute).Sub(now).Seconds()) + 1
		if retry < 1 {
			retry = 1
		}
		return Decision{
			Allowed:       false,
			StatusCode:    429,
			RetryAfterSec: retry,
			Reason:        fmt.Sprintf("RPM limit exceeded (%d/%d requests/min)", t.windowCount, t.rpmLimit),
		}
	}
	if t.dailySpendUSD >= t.dailyBudgetUSD {
		t.blockedCount++
		return Decision{
			Allowed:       false,
			StatusCode:    429,
			RetryAfterSec: 60,
			Reason:        fmt.Sprintf("Daily USD budget exhausted ($%.4f / $%.2f)", t.dailySpendUSD, t.dailyBudgetUSD),
		}
	}
	t.windowCount++
	return Decision{Allowed: true}
}

// RecordSpend adds committed USD spend for a tenant key.
func (m *Manager) RecordSpend(key string, usd float64) {
	if usd <= 0 {
		return
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.getOrCreateLocked(key, now)
	t.dailySpendUSD += usd
}

// UpdatePolicy updates RPM and daily USD budget for a tenant key.
func (m *Manager) UpdatePolicy(key, label string, rpmLimit int, dailyBudgetUSD float64) models.TenantBudget {
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.getOrCreateLocked(key, now)
	if label != "" {
		t.label = label
	}
	if rpmLimit > 0 {
		t.rpmLimit = rpmLimit
	}
	if dailyBudgetUSD > 0 {
		t.dailyBudgetUSD = dailyBudgetUSD
	}
	return snapshotTenant(key, t)
}

// List returns current snapshots of all tracked tenants.
func (m *Manager) List() []models.TenantBudget {
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]models.TenantBudget, 0, len(m.tenants))
	for key, t := range m.tenants {
		_ = m.getOrCreateLocked(key, now)
		out = append(out, snapshotTenant(key, t))
	}
	return out
}

func snapshotTenant(key string, t *tenantState) models.TenantBudget {
	return models.TenantBudget{
		TenantKey:      key,
		Label:          t.label,
		RPMLimit:       t.rpmLimit,
		RPMUsed:        t.windowCount,
		DailyBudgetUSD: t.dailyBudgetUSD,
		DailySpendUSD:  t.dailySpendUSD,
		BlockedCount:   t.blockedCount,
	}
}
