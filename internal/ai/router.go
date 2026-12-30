package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.uber.org/zap"
)

// Intent represents the classified intent of a user question.
type Intent string

const (
	IntentSimpleFAQ           Intent = "simple_faq"
	IntentProductQA           Intent = "product_qa"
	IntentBusinessOpp         Intent = "business_opportunity"
	IntentRecruitment         Intent = "recruitment"
	IntentTaskExecute         Intent = "task_execute"
	IntentOffTopic            Intent = "off_topic"
	IntentEscalate            Intent = "escalate"
	IntentServiceInquiry      Intent = "service_inquiry"      // questions about Codevertex platform services
	IntentCourseInquiry       Intent = "course_inquiry"       // questions about Digitika courses
	IntentSupportRequest      Intent = "support_request"      // explicit support/help ticket request
	IntentDataQuery           Intent = "data_query"           // query live service data
	IntentIntegrationInterest Intent = "integration_interest" // wants to connect/integrate a platform integration (eTIMS, TruLoad, cameras, PLCs, Arduino/IoT)
	IntentApplicant           Intent = "applicant"            // asks for an attachment, internship or job: never a lead (applicant.go)
)

// Router classifies user questions and routes them to the appropriate model.
// Uses a fast 8B model for classification, then routes to 70B for complex responses.
type Router struct {
	routerClient ChatClient // the light (nano) class: Groq's small model first
	routerModel  string
	logger       *zap.Logger
}

// NewRouter creates a new intent router.
func NewRouter(routerClient ChatClient, routerModel string, logger *zap.Logger) *Router {
	return &Router{
		routerClient: routerClient,
		routerModel:  routerModel,
		logger:       logger.Named("ai.router"),
	}
}

const classifierSystemPrompt = `You are an intent classifier for Vera, a business assistant deployed on customer-facing websites and dashboards. Classify the user's question.

Respond with ONLY a JSON object, nothing else:
{"intent": "<category>", "confidence": <0.0-1.0>, "needs_live_info": <true|false>}

"needs_live_info" is true when answering correctly requires fresh/real-world data (news, availability, current pricing, recent events, competitor facts, location-specific info); false when a general or internal-KB answer suffices.

IMPORTANT: Vera is a BUSINESS assistant, not a general-purpose AI. Questions about general programming (showing code samples, coding tutorials, homework, how to write functions in Python/JavaScript/etc.) are OFF-TOPIC unless the user is asking about a specific Codevertex service or course. General coding help requests ARE off_topic.

Categories:
- "simple_faq": Simple factual questions about the company, hours, location, contact info
- "product_qa": Questions about specific products, features, pricing, or recommendations (FLP or other tenant products)
- "business_opportunity": Questions about the FBO business model, compensation plan, income, ranks, or how to earn (FLP context)
- "recruitment": Interest in joining, signing up, getting started, startup costs (FLP context)
- "task_execute": User wants to CREATE business content: write ad copy, social media post, email campaign, funnel content, product description — NOT general code samples
- "service_inquiry": Questions about Codevertex platform services (MarketFlow, ordering, POS, logistics, ISP billing, ERP, auth, subscriptions)
- "course_inquiry": Questions about Digitika courses, Code-Starter bootcamp, enrollment, pricing, curriculum, schedule, certificates
- "support_request": User needs technical help, reports a bug, asks for support, wants to open a ticket, or is an existing customer who cannot access or find their account, registry, order or booking
- "data_query": User asks for live data: "what are my orders", "show my invoices", "check inventory", "what is my subscription status"
- "integration_interest": User wants to CONNECT or INTEGRATE something with the Codevertex platform: KRA eTIMS/tax fiscalization, M-Pesa/Airtel Money/card payments (PayHero, Paystack), sending SMS/WhatsApp/email from their system, sign-in with Codevertex accounts (SSO), their own app or website using our POS/stock/order APIs or webhooks, moving data from another system, barcode/label/receipt printers, TruLoad weighing hardware/software, camera systems, PLCs, sensors, Arduino, or other hardware automation. A question about how a feature works that names none of these as something to connect is not integration_interest. This is a Codevertex integration topic, NOT general programming — e.g. "how do I integrate eTIMS", "can you connect to our weighbridge", "we want to hook up our PLC/Arduino/cameras to your system" are integration_interest, not off_topic
- "applicant": The user asks the business for an industrial attachment (in Kenya, a student's work placement), an internship or a job, wants to send a CV, or follows up on such a request (dates, duration, their course). They are not buying anything. Asking to ENROL in a course is course_inquiry, not applicant
- "off_topic": Questions unrelated to business products, services, or the company — includes general programming tutorials, code samples unrelated to a Codevertex service, weather, sports, politics, homework, cooking, general knowledge
- "book_call": User wants a phone call, a meeting or a demo ("book a call", "call me", "can we meet")
- "escalate": User explicitly asks for a human instead of the assistant, or expresses serious frustration`

// Classification is the full router output.
type Classification struct {
	Intent        Intent
	Confidence    float64
	NeedsLiveInfo bool
}

// ClassifyIntent uses the fast router model to classify a user question.
// Kept for back-compat (returns the subset most callers need).
func (r *Router) ClassifyIntent(ctx context.Context, question string) (Intent, float64, error) {
	c, err := r.Classify(ctx, question)
	return c.Intent, c.Confidence, err
}

// HeuristicClassify attempts to classify the question using cheap keyword
// rules BEFORE burning an LLM call. Returns (cls, true) when confident;
// (zero, false) when the heuristic doesn't match and the caller should
// proceed to the full LLM classifier. Saves ~200ms on 30-40% of traffic.
func HeuristicClassify(question string) (Classification, bool) {
	q := strings.ToLower(strings.TrimSpace(question))

	// An applicant first: "attachment" is not off topic, and "an ICT attachment" is no course.
	if ApplicantKind(q) != "" {
		return Classification{Intent: IntentApplicant, Confidence: 0.92}, true
	}

	// Off-topic blocklist — common chatbot abuse / irrelevant queries.
	// These patterns are universally off-topic for any business assistant
	// regardless of niche (FLP, Codevertex, generic SME, etc.).
	// Whole asks only: "joke" alone caught "is this a joke?" about a price, and "what time"
	// caught "what time do you open?" (22 Dec 2026).
	offTopicPatterns := []string{
		"weather", "football", "soccer", "basketball", "politics",
		"president", "election", "cryptocurrency", "bitcoin",
		"tell me a joke", "what day is it", "what time is it",
		// General programming/code requests — Vera is a business assistant,
		// not a coding tutor. These are off-scope for all niches.
		"python code", "python script", "javascript code", "java code",
		"c++ code", "c# code", "php code", "ruby code", "go code",
		"rust code", "swift code", "kotlin code", "typescript code",
		"show me code", "show me a function", "show me a script",
		"write a program", "write me a program", "sample code",
		"code snippet", "can i see code", "give me code",
		"how to code ", "programming tutorial", "coding tutorial",
		"sorting algorithm", "fibonacci sequence", "binary search algorithm",
		"recursion example", "import os", "import sys",
		"console.log(", "print(f\"", "def main(", "public static void",
	}
	for _, p := range offTopicPatterns {
		if strings.Contains(q, p) {
			return Classification{Intent: IntentOffTopic, Confidence: 0.97}, true
		}
	}

	// A call or a meeting is booked, never answered with a help ticket (bookcall.go).
	if CallAsk(q) {
		return Classification{Intent: IntentBookCall, Confidence: 0.95}, true
	}

	// Escalation signals.
	escalatePatterns := []string{
		"speak to a human", "talk to a person",
		"connect me to", "real person", "agent please",
		"i want to complain", "this is frustrating",
	}
	for _, p := range escalatePatterns {
		if strings.Contains(q, p) {
			return Classification{Intent: IntentEscalate, Confidence: 0.95}, true
		}
	}

	// Task-execute signals (content creation verbs).
	taskPrefixes := []string{
		"write ", "draft ", "create ", "generate ", "compose ",
		"make a post", "design a", "come up with",
	}
	for _, p := range taskPrefixes {
		if strings.HasPrefix(q, p) || strings.Contains(q, p) {
			return Classification{Intent: IntentTaskExecute, Confidence: 0.85}, true
		}
	}

	// Support request signals.
	supportPatterns := []string{
		"help me with", "not working", "broken", "bug", "issue with",
		"open a ticket", "report a problem", "something is wrong",
		"create a ticket", "raise a ticket", "submit a ticket",
		// An existing customer who cannot reach their account, registry or order needs help, never a
		// lead form (7 December 2026: a registry owner was saved as a lead).
		"can't access", "cant access", "cannot access", "unable to access", "not able to access",
		"can't log in", "cant log in", "cannot log in", "can't login", "cannot login", "unable to log in",
		"can't sign in", "cannot sign in", "unable to sign in", "forgot my password", "locked out",
		"can't find my", "cannot find my", "can't open my", "cannot open my",
	}
	for _, p := range supportPatterns {
		if strings.Contains(q, p) {
			return Classification{Intent: IntentSupportRequest, Confidence: 0.9}, true
		}
	}

	// Course inquiry signals.
	coursePatterns := []string{
		"digitika", "code starter", "bootcamp", "course", "enroll",
		"curriculum", "certificate", "training", "class", "learn to code",
	}
	for _, p := range coursePatterns {
		if strings.Contains(q, p) {
			return Classification{Intent: IntentCourseInquiry, Confidence: 0.9}, true
		}
	}

	// Integration-interest signals — checked before the generic service-inquiry
	// patterns below since "integrate treasury" etc. should route here, not there.
	integrationPatterns := []string{
		"etims", "kra pin", "kra integration", "tax fiscalization", "fiscal device",
		"truload", "weighbridge", "weighing hardware", "weighing software",
		"integrate with", "integration with", "connect our", "connect my",
		"hook up our", "camera integration", "cctv integration", "plc",
		"arduino", "iot automation", "iot integration", "hardware automation",
		"developer portal", "api access", "api integration",
	}
	for _, p := range integrationPatterns {
		if strings.Contains(q, p) {
			return Classification{Intent: IntentIntegrationInterest, Confidence: 0.85}, true
		}
	}

	// Service inquiry signals.
	servicePatterns := []string{
		"marketflow", "ordering", "point of sale", "logistics",
		"isp billing", "inventory", "subscriptions", "notifications",
		"truload", "finance service", "treasury",
		// Whole words only: "authentic" and "enterprise" are no platform questions.
		" pos ", " erp ", " auth ", " sso ",
	}
	words := " " + strings.TrimSpace(notWord.ReplaceAllString(q, " ")) + " "
	for _, p := range servicePatterns {
		if strings.Contains(words, p) {
			return Classification{Intent: IntentServiceInquiry, Confidence: 0.85}, true
		}
	}

	// Simple greetings → simple_faq (avoid agent loop on "hi").
	greetings := []string{
		"hi", "hello", "hey", "good morning", "good afternoon",
		"good evening", "thanks", "thank you", "bye", "goodbye",
		// Kenyan visitors often open in Swahili or Sheng.
		"habari", "habari yako", "mambo", "mambo vipi", "niaje", "sasa", "vipi", "hujambo", "sema",
	}
	for _, g := range greetings {
		if q == g || q == g+"!" || q == g+"." {
			return Classification{Intent: IntentSimpleFAQ, Confidence: 0.9}, true
		}
	}

	return Classification{}, false
}

// Classify returns the full classification including the needs_live_info signal.
func (r *Router) Classify(ctx context.Context, question string) (Classification, error) {
	return r.ClassifyFor(ctx, question, "")
}

// businessScopeRule tells the classifier what the business does. Without it, on 11 Dec 2026 a
// parent on the Codevertex site asking "How do I get to my child performance" (the Digitika parent
// portal) was labelled off_topic as homework, and got a canned brush-off instead of help.
func businessScopeRule(business string) string {
	if strings.TrimSpace(business) == "" {
		return ""
	}
	return "\n\nThis assistant works for: " + business + `.
A question that could be about this business's own products, services, platforms, courses, customers or their accounts, orders, bookings, results, reports or certificates is NEVER off_topic, even when it is short, misspelt or vague. An existing customer, parent, student or user who needs help with the business's service is "support_request". Use off_topic only when the question clearly has nothing to do with this business.`
}

// ClassifyFor classifies a question for one business, described in a few words (its persona or
// type, e.g. "Codevertex Africa: IT services, the Power Suite platform and Digitika Academy, a
// school and learning platform"); "" classifies without a business.
func (r *Router) ClassifyFor(ctx context.Context, question, business string) (Classification, error) {
	resp, err := r.routerClient.Chat(ctx, ChatRequest{
		Model: r.routerModel,
		Messages: []Message{
			{Role: "system", Content: classifierSystemPrompt + businessScopeRule(business)},
			{Role: "user", Content: question},
		},
		Temperature: 0.1,
		// Room for a reasoning model's (low effort) thinking before the JSON.
		MaxTokens: 300,
	})
	if err != nil {
		return Classification{Intent: IntentProductQA, Confidence: 0.5}, fmt.Errorf("classify: %w", err)
	}

	if len(resp.Choices) == 0 {
		return Classification{Intent: IntentProductQA, Confidence: 0.5}, nil
	}

	content := strings.TrimSpace(resp.Choices[0].Message.Content)

	var result struct {
		Intent        string  `json:"intent"`
		Confidence    float64 `json:"confidence"`
		NeedsLiveInfo bool    `json:"needs_live_info"`
	}
	if idx := strings.Index(content, "{"); idx >= 0 {
		if end := strings.LastIndex(content, "}"); end > idx {
			content = content[idx : end+1]
		}
	}
	if err := json.Unmarshal([]byte(content), &result); err != nil {
		r.logger.Warn("failed to parse classification", zap.String("raw", content), zap.Error(err))
		return Classification{Intent: IntentProductQA, Confidence: 0.5}, nil
	}

	intent := Intent(result.Intent)
	switch intent {
	case IntentSimpleFAQ, IntentProductQA, IntentBusinessOpp, IntentRecruitment, IntentTaskExecute,
		IntentOffTopic, IntentEscalate, IntentServiceInquiry, IntentCourseInquiry, IntentSupportRequest, IntentDataQuery,
		IntentIntegrationInterest, IntentApplicant, IntentBookCall:
		r.logger.Debug("classified intent",
			zap.String("intent", string(intent)),
			zap.Float64("confidence", result.Confidence),
			zap.Bool("needs_live_info", result.NeedsLiveInfo),
		)
		return Classification{Intent: intent, Confidence: result.Confidence, NeedsLiveInfo: result.NeedsLiveInfo}, nil
	default:
		return Classification{Intent: IntentProductQA, Confidence: 0.5}, nil
	}
}
