package rag

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/careers"
)

// Someone asking for an attachment, an internship or a job is answered as an applicant: whether an
// intake is open (erp-api's careers postings), and where to apply. They are never offered a course,
// a lead form or a handoff (owner, 22 December 2026: applications only while a position is open,
// and the widget blocks them as well). marketflow-api drops such a form if one is sent anyway.

// applicantFollowUpWords bounds a follow-up to an applicant's question ("for 3 months from
// January", "I'm doing ICT at Maseno").
const applicantFollowUpWords = 15

// applicantFollowUp reports a short turn that carries on an applicant's request: the visitor's
// last turn was one, and the classifier saw only a generic intent in this turn alone.
func applicantFollowUp(input ChatInput, intent ai.Intent) bool {
	switch intent {
	case ai.IntentOffTopic, ai.IntentSimpleFAQ, ai.IntentProductQA:
	default:
		return false
	}
	if len(strings.Fields(input.Question)) > applicantFollowUpWords {
		return false
	}
	return lastVisitorKind(input.History) != ""
}

// lastVisitorKind is the applicant kind of the visitor's latest earlier turn, "" for none.
func lastVisitorKind(history []ai.Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" {
			return ai.ApplicantKind(history[i].Content)
		}
	}
	return ""
}

// applicantKindOf is what the applicant asks for: this turn's words, else the earlier turn's,
// else (the classifier's call alone) an attachment when it reads like a student, a job otherwise.
func applicantKindOf(input ChatInput) string {
	if k := ai.ApplicantKind(input.Question); k != "" {
		return k
	}
	if k := lastVisitorKind(input.History); k != "" {
		return k
	}
	q := strings.ToLower(input.Question)
	for _, w := range []string{"attach", "intern", "placement", "student", "campus", "university", "college"} {
		if strings.Contains(q, w) {
			return ai.ApplicantAttachment
		}
	}
	return ai.ApplicantJob
}

// settleApplicant finishes the classification for an applicant: a follow-up turn keeps the
// applicant intent, and on a Forever Living site a job seeker is a recruit (the business
// opportunity is the answer there). It returns the intent and sets input.applicant.
func settleApplicant(input *ChatInput, intent ai.Intent, heuristic bool) ai.Intent {
	if !heuristic && applicantFollowUp(*input, intent) {
		intent = ai.IntentApplicant
	}
	if intent != ai.IntentApplicant {
		input.applicant = ""
		return intent
	}
	kind := applicantKindOf(*input)
	if promptPersona(input.BusinessType) == "flp" && kind == ai.ApplicantJob {
		input.applicant = ""
		return ai.IntentRecruitment
	}
	input.applicant = kind
	return intent
}

// heuristicHit reports a turn the keyword rules classified (they are not second-guessed).
func heuristicHit(question string) bool {
	_, ok := ai.HeuristicClassify(question)
	return ok
}

// applicantFallback answers an applicant when no model could: never a handoff, since nobody
// takes an application in the chat.
func applicantFallback(input ChatInput) string {
	if page := careersPage(input.BusinessType, input.applicant); page != "" {
		return "Thanks for asking! Applications are only taken while a position is open, and every open one is listed at " + page + "."
	}
	return "Thanks for asking! I can't see open positions from here, so please check with the business directly."
}

// careersPage is where the business takes applications, when Vera knows it.
func careersPage(businessType, kind string) string {
	if promptPersona(businessType) != "codevertex" {
		return ""
	}
	if kind == ai.ApplicantAttachment {
		return "https://codevertexafrica.com/careers/attachment"
	}
	return "https://codevertexafrica.com/careers"
}

// intakeFor reads the open intake for the applicant; without a reader it is unknown.
func (p *Pipeline) intakeFor(ctx context.Context, input ChatInput) careers.Intake {
	if p.intake == nil || input.applicant == "" {
		return careers.Intake{State: careers.Unknown}
	}
	return p.intake(ctx, input.TenantSlug, input.applicant)
}

// applicantRule is the prompt block for an applicant's answer, with today's intake.
func (p *Pipeline) applicantRule(ctx context.Context, input ChatInput) string {
	if input.applicant == "" {
		return ""
	}
	return applicantBrief(input.BusinessType, input.applicant, p.intakeFor(ctx, input))
}

func applicantBrief(businessType, kind string, in careers.Intake) string {
	what := "a job"
	if kind == ai.ApplicantAttachment {
		what = "an industrial attachment or internship"
	}
	page := careersPage(businessType, kind)
	where := "the business's own website or contact details, if you know them"
	if page != "" {
		where = page
	}
	var b strings.Builder
	b.WriteString("\n\nTHIS VISITOR IS AN APPLICANT, NOT A CUSTOMER: they are asking for " + what +
		". In Kenya an attachment is a student's work placement, never a file. Answer that, warmly and briefly." +
		" Do not offer courses, products or services unless they ask, do not mention a form, and never take a CV," +
		" an application or contact details in this chat, and never say a team will contact them: applications" +
		" go through the careers page only.\n")
	switch in.State {
	case careers.Open:
		b.WriteString("Applications are open now for:\n")
		for _, posting := range in.Postings {
			line := "- " + strings.TrimSpace(posting.Title)
			if posting.Deadline != "" {
				line += " (closes " + posting.Deadline + ")"
			}
			if page != "" && kind == ai.ApplicantJob && posting.Slug != "" {
				line += ": " + page + "/" + posting.Slug
			}
			b.WriteString(line + "\n")
		}
		fmt.Fprintf(&b, "Tell them what is open and that they apply on %s.\n", where)
	case careers.Closed:
		fmt.Fprintf(&b, "The business is not taking applications for %s right now. Say so kindly, without guessing when it opens,"+
			" and suggest they check %s again later.\n", what, where)
	default:
		fmt.Fprintf(&b, "You cannot see whether applications for %s are open. Say so honestly, promise nothing,"+
			" and point them to %s.\n", what, where)
	}
	return b.String()
}
