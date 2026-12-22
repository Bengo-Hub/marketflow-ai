package ai

import (
	"regexp"
	"strings"
)

// Applicant kinds: someone asking the business for an attachment or internship, or for a job.
// They are not buying, so Vera never treats them as a lead (22 December 2026: "To apply for an
// attachment" got the canned introduction, then "I'm not sure what you mean by attachment", and
// the widget opened the course form).
const (
	ApplicantAttachment = "attachment"
	ApplicantJob        = "job"
)

// The phrases and patterns mirror marketflow-api internal/modules/leads/nonlead.go and the
// website's src/lib/enquiry-classification.ts: change all three together. The job phrases a
// network-marketing recruit also says ("interested in joining", "join your team") are left out,
// as marketflow-api's ChatKind leaves them out of chat text.
var (
	attachmentPhrases = []string{"attachment application", "industrial attachment", "attachment opportunity", "attachment place",
		"attachment position", "for attachment", "for an attachment", "internship", " intern ", "student attachment"}
	jobPhrases = []string{"job opportunity", "vacancy", "vacancies", "my cv", "my resume", "curriculum vitae",
		"looking for a job", "apply for a position"}
)

// applicantFiller is the words a student puts before "attachment" ("an ICT attachment", "any
// computer science attachment", "a 3 months attachment").
const applicantFiller = `( (a|an|any|some|my|our|his|her|industrial|student|school|college|university|ict|it|computer|science|engineering|\w+ months?|\w+ weeks?))*`

// applicantPatterns read how applicants write, on lower-case words with the punctuation removed.
// A file attachment ("see my attachment", "do you have the attachment I sent") is not one.
var applicantPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{ApplicantAttachment, regexp.MustCompile(`\b(apply|applying|applied|application|request|requesting|looking|seeking|searching|interested|opportunity|chance|place|position|placement|slot|space|vacancy|enquire|inquire|enquiring|inquiring)( \w+){0,2} (for|in|about|on)( (a|an|my|our|his|her|industrial|student|school|college|university|\w+ months?|\w+ weeks?|ict|it))* attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\battachments? (opportunit(y|ies)|places?|placements?|positions?|vacanc(y|ies)|slots?|program(me)?s?|applications?|students?|intake)\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(industrial|student|school|college) attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(intern|internships?|attachee)\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(do|does|did) (you|u|ya|your \w+|codevertex|you guys)( \w+){0,2} (offer|take|accept|give|have)` + applicantFiller + ` attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(can|could|may|will) (i|we|my \w+) (get|have|secure|do|be given)` + applicantFiller + ` attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\battachments? (for|of) (\w+ )?(\d+|one|two|three|four|five|six|a few) (months?|weeks?)\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(\d+|one|two|three|four|five|six) (months?|weeks?) attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(computer science|information technology|ict|it|software|engineering|networking|accounting|business|marketing|electrical|data science|cyber ?security|science|technology|tvet|diploma|degree) attachments?\b`)},
	{ApplicantAttachment, regexp.MustCompile(`\b(nafasi ya|nataka|natafuta|naomba|tunaomba|tafuta)( \w+){0,2} attachments?\b|\battachments? (kwenu|kwa kampuni|hapo kwenu)\b`)},
	{ApplicantJob, regexp.MustCompile(`\b(am|i m|im|to|i) (apply|applying) for (a|an|the|any|your)( \w+){0,3} (jobs?|role|position|vacancy)\b`)},
}

var notWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// ApplicantKind reports whether a message asks for an attachment or internship
// (ApplicantAttachment) or a job (ApplicantJob); "" for anything else.
func ApplicantKind(text string) string {
	t := " " + strings.Join(strings.Fields(strings.ToLower(text)), " ") + " "
	for _, p := range attachmentPhrases {
		if strings.Contains(t, p) {
			return ApplicantAttachment
		}
	}
	for _, p := range jobPhrases {
		if strings.Contains(t, p) {
			return ApplicantJob
		}
	}
	words := notWord.ReplaceAllString(t, " ")
	for _, p := range applicantPatterns {
		if p.re.MatchString(words) {
			return p.kind
		}
	}
	return ""
}
