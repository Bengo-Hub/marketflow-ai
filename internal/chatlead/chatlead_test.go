package chatlead

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

func TestPhone(t *testing.T) {
	for in, want := range map[string]string{
		"my number is 0712 345 678":          "0712345678",
		"call 0112-345-678 after 5":          "0112345678",
		"254712345678":                       "+254712345678",
		"+254 (712) 345 678 thanks":          "+254712345678",
		"+44 7700 900123":                    "+447700900123",
		"I want 2 of the 015 and 3 of 028":   "",
		"on 2026-12-30 at 10:30":             "",
		"KES 1,250,000 for 12 months":        "",
		"order 9948372615":                   "",
		".m ,.788889vm=b =bxm al=,.,  ..98.": "",
		"":                                   "",
	} {
		if got := Phone(in); got != want {
			t.Errorf("Phone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestName(t *testing.T) {
	for in, want := range map[string]string{
		"Jane Wanjiku 0712345678":                          "Jane Wanjiku",
		"my name is jane and my number is 0712345678":      "Jane",
		"Naitwa Otieno Brian, 0712345678":                  "Otieno Brian",
		"0712345678 mary atieno mary@example.com":          "Mary Atieno",
		"call me on 0712345678":                            "",
		"0712345678":                                       "",
		"how much is the aloe gel, my number 0712345678":   "",
		"i want to buy arctic sea deliver to me 071234567": "",
	} {
		if got := Name(in); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
}

type intake struct {
	mu     sync.Mutex
	status []int // answers in order; the last one repeats
	bodies []map[string]any
	id     uuid.UUID
}

func (i *intake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var b map[string]any
	_ = json.NewDecoder(r.Body).Decode(&b)
	n := len(i.bodies)
	i.bodies = append(i.bodies, b)
	if n >= len(i.status) {
		n = len(i.status) - 1
	}
	w.WriteHeader(i.status[n])
	_ = json.NewEncoder(w).Encode(map[string]any{"lead": map[string]any{"id": i.id.String()}, "created": true})
}

func saver(t *testing.T, in *intake) (*Saver, chan uuid.UUID) {
	t.Helper()
	srv := httptest.NewServer(in)
	t.Cleanup(srv.Close)
	linked := make(chan uuid.UUID, 1)
	return &Saver{BaseURL: srv.URL, Key: "k", Logger: zap.NewNop(), wait: []time.Duration{0, 0},
		Own:  func(context.Context, uuid.UUID) []string { return []string{"+254 700 000 001", ""} },
		Link: func(_ context.Context, _, _, lead uuid.UUID) error { linked <- lead; return nil }}, linked
}

// A number typed in the chat becomes one lead with its name, its email from earlier in the chat and
// the ad it came from, and the chat is linked to it. A server fault is tried again.
func TestKeepSavesAndLinks(t *testing.T) {
	in := &intake{status: []int{502, 201}, id: uuid.New()}
	s, linked := saver(t, in)
	turn := Turn{TenantID: uuid.New(), SessionID: uuid.New(), Text: "Jane Wanjiku 0712 345 678", Intent: string(ai.IntentBusinessOpp),
		Before:      []ai.Message{{Role: "user", Content: "how can I join? jane@example.com"}, {Role: "assistant", Content: "What's your number?"}},
		Attribution: map[string]string{"gclid": "g1"}}
	if !s.Keep(context.Background(), turn) {
		t.Fatal("the number was not read")
	}
	select {
	case got := <-linked:
		if got != in.id {
			t.Fatalf("linked %s, want %s", got, in.id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the chat was never linked")
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.bodies) != 2 {
		t.Fatalf("%d calls, want the failed one and one more", len(in.bodies))
	}
	b := in.bodies[1]
	md, _ := b["metadata"].(map[string]any)
	if b["phone"] != "0712345678" || b["first_name"] != "Jane" || b["last_name"] != "Wanjiku" || b["email"] != "jane@example.com" ||
		b["lead_type"] != "recruit" || b["source"] != "vera_chat" || md["gclid"] != "g1" || md["chat_session_id"] != turn.SessionID.String() {
		t.Fatalf("lead = %v", b)
	}
}

func TestKeepLeavesTheRestAlone(t *testing.T) {
	said := func(s ...string) (out []ai.Message) {
		for _, m := range s {
			out = append(out, ai.Message{Role: "user", Content: m})
		}
		return out
	}
	s, _ := saver(t, &intake{status: []int{201}})
	for name, turn := range map[string]Turn{
		"no number":        {Text: "How much is the gel?"},
		"typed before":     {Text: "yes 0712345678", Before: said("0712 345 678")},
		"a job seeker":     {Text: "I am looking for a job, 0712345678"},
		"numbers by dozen": {Text: "0712345679", Before: said("0712345678", "0713345678")},
	} {
		if s.Keep(context.Background(), turn) {
			t.Errorf("%s made a lead", name)
		}
	}
	if (&Saver{}).Keep(context.Background(), Turn{Text: "0712345678"}) {
		t.Error("a saver without an address must do nothing")
	}
}

// The business's own number quoted back is no lead, and a refused lead is not sent again.
func TestSaveStopsWhenItShould(t *testing.T) {
	in := &intake{status: []int{402}, id: uuid.New()}
	s, linked := saver(t, in)
	s.save(context.Background(), Turn{Text: "is 0700000001 yours?"}, "0700000001")
	if len(in.bodies) != 0 {
		t.Fatal("the business's own number was saved")
	}
	s.save(context.Background(), Turn{Text: "0712345678"}, "0712345678")
	if len(in.bodies) != 1 || len(linked) != 0 {
		t.Fatalf("a refusal is final: %d calls, %d links", len(in.bodies), len(linked))
	}
}
