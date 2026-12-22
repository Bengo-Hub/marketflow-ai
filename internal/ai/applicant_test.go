package ai

import "testing"

// The 17 to 22 December 2026 chats, and the file attachments and buyers that must stay leads.
// marketflow-api's TestNonLeadKind holds the same cases.
func TestApplicantKind(t *testing.T) {
	for q, want := range map[string]string{
		"To apply for an attachment":                               ApplicantAttachment,
		"Can I get an attachment for 3 months starting on January": ApplicantAttachment,
		"Hii do you offer computer science attachment?":            ApplicantAttachment,
		"Do you take ICT attachment students?":                     ApplicantAttachment,
		"I am seeking an industrial attachment":                    ApplicantAttachment,
		"Habari, nataka attachment kwenu mwezi wa kwanza":          ApplicantAttachment,
		"Any internship openings?":                                 ApplicantAttachment,
		"I am applying for the developer position":                 ApplicantJob,
		"Can I send you my CV?":                                    ApplicantJob,
		"Do you have the attachment I sent yesterday?":             "",
		"Can I get the attachment of the quotation?":               "",
		"Hi...we can enroll but for part time kindly advice":       "",
		"I'm interested in joining your team":                      "",
		"How much is the CCNA course?":                             "",
	} {
		if got := ApplicantKind(q); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
}

// An applicant is never off topic or a course enquiry; the keyword rules no longer brush off a
// visitor who says "joke" or asks when the business opens; a Swahili greeting is a greeting.
func TestHeuristicApplicantAndOffTopicWords(t *testing.T) {
	if c, ok := HeuristicClassify("Do you take ICT attachment students for the training?"); !ok || c.Intent != IntentApplicant {
		t.Fatalf("applicant: %+v %v", c, ok)
	}
	for _, q := range []string{"is this a joke? 50k for a website", "what time do you open on Saturday?"} {
		if c, ok := HeuristicClassify(q); ok && c.Intent == IntentOffTopic {
			t.Errorf("%q is called off topic", q)
		}
	}
	if c, ok := HeuristicClassify("tell me a joke"); !ok || c.Intent != IntentOffTopic {
		t.Errorf("a joke request: %+v %v", c, ok)
	}
	if c, ok := HeuristicClassify("Mambo"); !ok || c.Intent != IntentSimpleFAQ {
		t.Errorf("Swahili greeting: %+v %v", c, ok)
	}
}
