package handlers

import "testing"

// The draft keeps only offered tools and events, and a bad schedule becomes Run now.
func TestParseAgentDraft(t *testing.T) {
	tools := []string{"kb_search", "draft_email"}
	events := []string{"lead.created"}
	d, ok := parseAgentDraft("Here:\n```json\n"+`{"name":"Follow up","description":"d","system_prompt":"Goal: x","allowed_tools":["kb_search","delete_everything","kb_search"],"trigger":"event","event":"lead.created"}`+"\n```", tools, events)
	if !ok || d.Name != "Follow up" || len(d.AllowedTools) != 1 || d.AllowedTools[0] != "kb_search" || d.Trigger != "event" || d.Event != "lead.created" {
		t.Fatalf("draft = %+v", d)
	}
	d, _ = parseAgentDraft(`{"system_prompt":"x","trigger":"event","event":"payment.made"}`, tools, events)
	if d.Trigger != "manual" || d.Event != "" {
		t.Fatalf("unknown event must fall back to manual: %+v", d)
	}
	d, _ = parseAgentDraft(`{"system_prompt":"x","trigger":"schedule","frequency":"weekly","time":"25:00","weekday":1}`, tools, events)
	if d.Trigger != "manual" || d.Time != "" {
		t.Fatalf("bad time must fall back to manual: %+v", d)
	}
	d, _ = parseAgentDraft(`{"system_prompt":"x","trigger":"schedule","frequency":"daily","time":"08:30"}`, tools, events)
	if d.Trigger != "schedule" || d.Time != "08:30" || d.Frequency != "daily" {
		t.Fatalf("good schedule kept: %+v", d)
	}
	if _, ok := parseAgentDraft("not json", tools, events); ok {
		t.Fatal("unreadable draft accepted")
	}
}
