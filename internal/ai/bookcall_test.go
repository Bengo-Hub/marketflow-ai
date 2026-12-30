package ai

import "testing"

func TestCallAsk(t *testing.T) {
	for _, q := range []string{"Book a call", "book a quick video call", "Can I schedule a meeting?", "call me", "Please give me a call",
		"I need a demo", "Nipigie", "naomba kupigiwa simu", "can we talk on phone"} {
		if !BareCallAsk(q) {
			t.Errorf("%q is a bare ask for a call", q)
		}
		if c, ok := HeuristicClassify(q); !ok || c.Intent != IntentBookCall {
			t.Errorf("%q classified %v %v, want book_call without a model", q, c.Intent, ok)
		}
	}
	// Details to act on go to the booking tools.
	for _, q := range []string{"Call me tomorrow at 10 on 0712 345 678", "book a call for jane@example.com"} {
		if !CallAsk(q) || BareCallAsk(q) {
			t.Errorf("%q asks for a call and has details", q)
		}
	}
	for _, q := range []string{"I want to call you", "book a table", "What products do you offer?", "the meeting was good", "I have a problem", "is there a call centre"} {
		if CallAsk(q) {
			t.Errorf("%q is not an ask for a call", q)
		}
	}
}

// Short product words are read as whole words: "authentic" was taken for a question about sign-in
// and "enterprise" for one about the ERP.
func TestServiceWordsAreWhole(t *testing.T) {
	for _, q := range []string{"Are your products authentic?", "who is the author", "do you sell to an enterprise"} {
		if c, ok := HeuristicClassify(q); ok && c.Intent == IntentServiceInquiry {
			t.Errorf("%q classified as a platform question", q)
		}
	}
	for _, q := range []string{"how does the ERP work", "tell me about your POS", "is SSO included"} {
		if c, ok := HeuristicClassify(q); !ok || c.Intent != IntentServiceInquiry {
			t.Errorf("%q classified %v %v, want service_inquiry", q, c.Intent, ok)
		}
	}
}
