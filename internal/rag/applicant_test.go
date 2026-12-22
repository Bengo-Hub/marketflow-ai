package rag

import (
	"context"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/careers"
)

// The 22 December 2026 chat: "To apply for an attachment", then "Can I get an attachment for 3
// months starting on January". Both turns are an applicant's, and so is a short follow-up the
// classifier alone would call off topic.
func TestSettleApplicant(t *testing.T) {
	in := ChatInput{Question: "To apply for an attachment", BusinessType: "codevertex"}
	if got := settleApplicant(&in, ai.IntentApplicant, true); got != ai.IntentApplicant || in.applicant != ai.ApplicantAttachment {
		t.Fatalf("first turn: %s %q", got, in.applicant)
	}
	follow := ChatInput{Question: "Starting January, for 3 months", BusinessType: "codevertex",
		History: []ai.Message{{Role: "user", Content: "Can I get an attachment?"}, {Role: "assistant", Content: "..."}}}
	if got := settleApplicant(&follow, ai.IntentOffTopic, false); got != ai.IntentApplicant || follow.applicant != ai.ApplicantAttachment {
		t.Fatalf("follow-up: %s %q", got, follow.applicant)
	}
	// A real question after it keeps its own intent.
	course := follow
	course.Question = "What courses do you offer?"
	if got := settleApplicant(&course, ai.IntentCourseInquiry, true); got != ai.IntentCourseInquiry || course.applicant != "" {
		t.Fatalf("course question: %s %q", got, course.applicant)
	}
	// On a Forever Living site a job seeker is a recruit.
	flp := ChatInput{Question: "I am applying for the distributor position", BusinessType: "flp"}
	if got := settleApplicant(&flp, ai.IntentApplicant, true); got != ai.IntentRecruitment || flp.applicant != "" {
		t.Fatalf("flp job seeker: %s %q", got, flp.applicant)
	}
}

// The applicant's answer says what is open, or that nothing is, and never takes details.
func TestApplicantBrief(t *testing.T) {
	open := applicantBrief("codevertex", ai.ApplicantAttachment, careers.Intake{State: careers.Open,
		Postings: []careers.Posting{{Title: "ICT attachment, January 2027", Deadline: "2027-01-10"}}})
	for _, want := range []string{"ICT attachment, January 2027 (closes 2027-01-10)", "https://codevertexafrica.com/careers/attachment", "never take a CV"} {
		if !strings.Contains(open, want) {
			t.Errorf("open brief lacks %q: %s", want, open)
		}
	}
	closed := applicantBrief("codevertex", ai.ApplicantAttachment, careers.Intake{State: careers.Closed})
	if !strings.Contains(closed, "not taking applications") || !strings.Contains(closed, "never say a team will contact them") {
		t.Errorf("closed brief: %s", closed)
	}
	unknown := applicantBrief("salon", ai.ApplicantJob, careers.Intake{State: careers.Unknown})
	if !strings.Contains(unknown, "cannot see whether") || strings.Contains(unknown, "codevertexafrica.com") {
		t.Errorf("unknown brief for another business: %s", unknown)
	}
}

// The pipeline asks the reader with the tenant's slug and the applicant's kind, and an applicant
// never gets the handoff, from the prompt or from the fallback.
func TestApplicantRuleReadsTheIntake(t *testing.T) {
	var asked string
	p := &Pipeline{intake: func(_ context.Context, slug, kind string) careers.Intake {
		asked = slug + "/" + kind
		return careers.Intake{State: careers.Closed}
	}}
	in := ChatInput{TenantSlug: "codevertex", BusinessType: "codevertex", PublicMode: true, applicant: ai.ApplicantAttachment}
	if r := p.applicantRule(context.Background(), in); !strings.Contains(r, "not taking applications") || asked != "codevertex/attachment" {
		t.Fatalf("rule %q, asked %q", r, asked)
	}
	if handoffRule(in) != "" {
		t.Fatal("an applicant gets the handoff rule")
	}
	if fb := kbFallback(in, nil); IsHandoff(fb) || !strings.Contains(fb, "/careers/attachment") {
		t.Fatalf("fallback: %q", fb)
	}
	if (&Pipeline{}).applicantRule(context.Background(), ChatInput{}) != "" {
		t.Fatal("no applicant, no rule")
	}
}
