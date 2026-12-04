package handlers

import (
	"context"
	"fmt"
	"math"

	"github.com/bengobox/marketflow-ai/internal/costledger"
)

// ReportAICost sends one tenant's finished day of AI cost to subscriptions-api as a usage event
// (metric ai_cost_usd, service marketflow, the cost by kind in metadata). The idempotency key
// makes a resend after a lost reply a no-op (costledger.Reporter).
func (c *HTTPCreditSpender) ReportAICost(ctx context.Context, d costledger.Day, idempotencyKey string) error {
	byKind := make(map[string]any, len(d.ByKind))
	for k, v := range d.ByKind {
		byKind[k] = math.Round(v*1e6) / 1e6
	}
	end := d.Day.AddDate(0, 0, 1)
	resp, err := c.post(ctx, "/api/v1/s2s/usage/report", map[string]any{
		"tenant_id":       d.Tenant.String(),
		"metric_type":     costledger.MetricAICost,
		"service_name":    costledger.ServiceName,
		"value":           math.Round(d.Total*1e6) / 1e6,
		"period_start":    d.Day,
		"period_end":      end,
		"metadata":        map[string]any{"by_kind": byKind, "counts": d.Counts, "source": "marketflow-ai cost ledger", "estimate": "list prices"},
		"idempotency_key": idempotencyKey,
	})
	if err != nil {
		return fmt.Errorf("ai cost report: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return fmt.Errorf("ai cost report: status %d", resp.StatusCode)
	}
	return nil
}

// WithCostLedger records the media jobs' and pictures' provider costs per tenant (costledger).
func (h *OSHandler) WithCostLedger(l *costledger.Ledger) *OSHandler {
	h.costs = l
	return h
}
