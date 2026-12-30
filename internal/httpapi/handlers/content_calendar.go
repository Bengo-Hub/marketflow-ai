package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/team"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// contentCalendarRequest is a content_planner agent's weekly run (Sprint 20 #84), sent by the
// marketflow-api worker.
type contentCalendarRequest struct {
	RunID     string `json:"run_id"`
	TenantID  string `json:"tenant_id"`
	WeekStart string `json:"week_start"` // YYYY-MM-DD, the Monday the calendar starts
	// Offerings are the names the calendar should promote (the handoff autopilot's offerings);
	// empty uses the catalogue.
	Offerings []string `json:"offerings"`
	Platforms []string `json:"platforms"`
	// Notes are the owner's instructions on the planner agent.
	Notes string `json:"notes"`
	// Learnings are the results summary of the learning loop (Sprint 20 #78).
	Learnings []string `json:"learnings"`
	// Ideas are today's "Made for you today" ideas for the business (marketflow-api todayprompts),
	// "title: angle" lines: the calendar uses the fitting ones first.
	Ideas    []string `json:"ideas"`
	Billable bool     `json:"billable"`
}

// contentCalendarPlaybook is the team playbook whose contract is content_calendar.
const contentCalendarPlaybook = "content-strategy"

// plannerOfferings caps the offerings named in the request.
const plannerOfferings = 8

// plannerText is the request the strategist gets: the week, what to promote, where, and what has
// worked. Every value is the business's own data, quoted as plain lines.
func plannerText(in contentCalendarRequest, offerings []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan the posts for the week starting Monday %s, one item per post, for these offerings: %s.",
		in.WeekStart, strings.Join(offerings, "; "))
	if len(in.Platforms) > 0 {
		fmt.Fprintf(&b, " Platforms: %s.", strings.Join(in.Platforms, ", "))
	}
	b.WriteString(" For every promotional item set offering to the offering's name exactly as written above, and mark the ones worth turning into video ads as ad candidates.")
	if len(in.Learnings) > 0 {
		b.WriteString("\nWhat our own results show so far (lean on what works):")
		for _, l := range in.Learnings {
			b.WriteString("\n- " + trimRunes(l, 300))
		}
	}
	if len(in.Ideas) > 0 {
		b.WriteString("\nIdeas already suggested to the owner today (use the ones that fit this week first, in your own words):")
		for _, l := range in.Ideas {
			b.WriteString("\n- " + trimRunes(l, 300))
		}
	}
	if n := trimRunes(in.Notes, 1500); n != "" {
		b.WriteString("\nOwner's notes for the planner: " + n)
	}
	return b.String()
}

// InternalContentCalendar handles POST /api/v1/internal/os/content-calendar (service key): the
// strategist's content calendar for one week, the same playbook and review as the team's
// "What should I post this week?". It only plans: marketflow-api saves the calendar as a proposal
// and nothing is made until a person approves it. An automatic run costs one AI credit, refunded
// when nothing came of it.
func (h *OSHandler) InternalContentCalendar(w http.ResponseWriter, r *http.Request) {
	var in contentCalendarRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(in.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if _, err := time.Parse("2006-01-02", in.WeekStart); err != nil {
		writeError(w, http.StatusBadRequest, "week_start must be a date (YYYY-MM-DD)")
		return
	}
	offerings := cleanNames(in.Offerings, plannerOfferings)
	if len(offerings) == 0 && h.source != nil {
		if tc, err := h.source.Load(r.Context(), tenantID); err == nil {
			offerings = cleanNames(tc.Offerings, plannerOfferings)
		}
	}
	if len(offerings) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed",
			"error": "The catalogue has no products or services yet, so there is nothing to plan posts for."})
		return
	}
	in.Platforms = cleanNames(in.Platforms, 6)
	in.Learnings = cleanNames(in.Learnings, 6)
	in.Ideas = cleanNames(in.Ideas, 6)

	chargeKey := ""
	if in.Billable && h.credits != nil {
		key, err := h.chargeTeamWork(r.Context(), tenantID, "planner:"+in.RunID)
		switch {
		case errors.Is(err, team.ErrNoCredits):
			writeJSON(w, http.StatusOK, map[string]any{"status": "failed",
				"error": "Not enough AI credits for the weekly content plan. Top up credits; it runs again next week."})
			return
		case err != nil:
			h.logger.Warn("content planner credit check failed", zap.String("run_id", in.RunID), zap.Error(err))
			writeError(w, http.StatusServiceUnavailable, "credits could not be checked")
			return
		}
		chargeKey = key
	}
	started := time.Now()
	meter := &llm.Meter{}
	ctx, cancel := context.WithTimeout(llm.WithMeter(r.Context(), meter), 100*time.Second)
	defer cancel()
	res, err := h.runtime.Ask(ctx, team.Request{TenantID: tenantID, Text: plannerText(in, offerings),
		Playbook: contentCalendarPlaybook, CreditsAvailable: -1})
	if err != nil {
		h.logger.Warn("content planner failed", zap.String("run_id", in.RunID), zap.Error(err))
		h.refundUnlessPaid(r, tenantID, chargeKey, meter)
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "error": "the strategist could not finish the plan"})
		return
	}
	cal, ok := calendarOf(res)
	if !ok {
		h.refundUnlessPaid(r, tenantID, chargeKey, meter)
		writeJSON(w, http.StatusOK, map[string]any{"status": "failed", "error": "the strategist did not return a calendar"})
		return
	}
	turn, worked := team.TurnOf(tenantID, "planner:"+in.RunID, team.SourcePlanner, "Weekly content plan", res)
	h.keepTurn(ctx, turn, worked, started)
	findings := res.Findings
	if findings == nil {
		findings = []team.Finding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "completed", "calendar": cal, "findings": findings,
		"credits_charged": chargeKey != ""})
}

// calendarOf is the first content_calendar step's output.
func calendarOf(res *team.Result) (team.ContentCalendar, bool) {
	var cal team.ContentCalendar
	if res == nil || res.Route != team.RouteDone {
		return cal, false
	}
	for _, st := range res.Steps {
		if st.Contract != "content_calendar" || st.Error != "" || st.Output == nil {
			continue
		}
		if json.Unmarshal(st.Output, &cal) == nil && len(cal.Items) > 0 {
			return cal, true
		}
	}
	return cal, false
}

// cleanNames trims, drops empty and repeated names and keeps at most n.
func cleanNames(list []string, n int) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		s = trimRunes(s, 160)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
		if len(out) == n {
			break
		}
	}
	return out
}
