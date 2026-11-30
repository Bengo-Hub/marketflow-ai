package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/library"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/rag"
	"github.com/bengobox/marketflow-ai/internal/team"
)

type fakeSpender struct {
	decision CreditDecision
	err      error
	spent    int
	refunded []string
}

func (f *fakeSpender) Spend(_ context.Context, _ uuid.UUID, units int64, _ string) (CreditDecision, error) {
	f.spent += int(units)
	return f.decision, f.err
}

func (f *fakeSpender) Refund(_ context.Context, _ uuid.UUID, key string) error {
	f.refunded = append(f.refunded, key)
	return nil
}

func newChat(c CreditSpender) *ChatHandler {
	return &ChatHandler{credits: c, logger: zap.NewNop()}
}

func TestChargeMessageRefusalIsA402(t *testing.T) {
	f := &fakeSpender{decision: CreditDecision{Allowed: false, Reason: "insufficient_credits"}}
	rec := httptest.NewRecorder()
	key, ok := newChat(f).chargeMessage(rec, httptest.NewRequest(http.MethodPost, "/chat", nil), uuid.New(), true)
	if ok || key != "" || rec.Code != http.StatusPaymentRequired {
		t.Fatalf("a refused message must stop with 402: ok=%v key=%q code=%d", ok, key, rec.Code)
	}
}

func TestChargeMessageFailsClosedWhenBillingIsUnreachable(t *testing.T) {
	f := &fakeSpender{err: errors.New("down")}
	rec := httptest.NewRecorder()
	if _, ok := newChat(f).chargeMessage(rec, httptest.NewRequest(http.MethodPost, "/chat", nil), uuid.New(), true); ok || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unknown balance must not run the message: ok=%v code=%d", ok, rec.Code)
	}
}

func TestChargeMessageChargesOneCreditAndRefundsOnFailure(t *testing.T) {
	f := &fakeSpender{decision: CreditDecision{Allowed: true}}
	h := newChat(f)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat", nil)
	tid := uuid.New()
	key, ok := h.chargeMessage(rec, req, tid, true)
	if !ok || key == "" || f.spent != 1 {
		t.Fatalf("one credit per message: ok=%v key=%q spent=%d", ok, key, f.spent)
	}
	h.refund(req, tid, key)
	if len(f.refunded) != 1 || f.refunded[0] != key {
		t.Fatalf("refund: %v", f.refunded)
	}
	h.refund(req, tid, "")
	if len(f.refunded) != 1 {
		t.Fatal("nothing was charged, so nothing to refund")
	}
}

func TestExemptAndUnidentifiedTenantsAreNotCharged(t *testing.T) {
	f := &fakeSpender{decision: CreditDecision{Allowed: true, Exempt: true}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat", nil)
	if key, ok := newChat(f).chargeMessage(rec, req, uuid.New(), true); !ok || key != "" {
		t.Fatalf("an exempt tenant has nothing to refund: key=%q ok=%v", key, ok)
	}
	f2 := &fakeSpender{}
	if key, ok := newChat(f2).chargeMessage(rec, req, uuid.New(), false); !ok || key != "" || f2.spent != 0 {
		t.Fatal("a tenant that could not be identified is not billed")
	}
	if key, ok := newChat(nil).chargeMessage(rec, req, uuid.New(), true); !ok || key != "" {
		t.Fatal("no billing configured means unmetered")
	}
}

// Owner rule (2026-10-24): a free model's answer is charged; only a reply flagged
// as made without a model is refunded, and only when no paid model was used.
func TestRefundableOnlyFlaggedAndUnpaid(t *testing.T) {
	kb := &rag.ChatResult{Model: rag.ModelKnowledgeBase}
	free := &llm.Meter{}
	free.Add(llm.Call{Provider: "ollama", Paid: false})
	paid := &llm.Meter{}
	paid.Add(llm.Call{Provider: "openai", Paid: true})

	if !refundable(kb, nil) || !refundable(kb, free) {
		t.Fatal("a knowledge-base answer with no paid call is refunded")
	}
	if refundable(kb, paid) {
		t.Fatal("paid tokens were spent (e.g. the classifier): no refund")
	}
	if refundable(&rag.ChatResult{Model: "llama3.1:8b"}, free) {
		t.Fatal("a free model's answer is charged")
	}
}

// emptyWallet is a spender with a known balance of zero.
type emptyWallet struct{ fakeSpender }

func (emptyWallet) Balance(context.Context, uuid.UUID) (int64, bool, error) { return 0, false, nil }

// Team work is charged just before it starts: refused is ErrNoCredits, exempt costs nothing, and
// a credit service that cannot answer fails closed.
func TestChargeTeamWork(t *testing.T) {
	tid := uuid.New()
	h := &OSHandler{credits: &fakeSpender{decision: CreditDecision{Allowed: true}}, logger: zap.NewNop()}
	if key, err := h.chargeTeamWork(context.Background(), tid, "os:r1:turn"); err != nil || key != "os:r1:turn" {
		t.Fatalf("allowed: %q %v", key, err)
	}
	h.credits = &fakeSpender{decision: CreditDecision{Allowed: true, Exempt: true}}
	if key, err := h.chargeTeamWork(context.Background(), tid, "k"); err != nil || key != "" {
		t.Fatalf("exempt: %q %v", key, err)
	}
	h.credits = &fakeSpender{decision: CreditDecision{Allowed: false}}
	if _, err := h.chargeTeamWork(context.Background(), tid, "k"); !errors.Is(err, team.ErrNoCredits) {
		t.Fatalf("refused: %v", err)
	}
	h.credits = &fakeSpender{err: errors.New("down")}
	if _, err := h.chargeTeamWork(context.Background(), tid, "k"); err == nil || errors.Is(err, team.ErrNoCredits) {
		t.Fatalf("unreachable credits must fail closed: %v", err)
	}
}

// With the chat allowance on, a business with no free turn left and no credits is stopped before
// any work; nothing is charged.
func TestAskWithoutAllowanceOrCredits(t *testing.T) {
	w := &emptyWallet{}
	h := (&OSHandler{lib: library.MustLoad(), credits: w, logger: zap.NewNop()}).
		WithChatAllowance(func(context.Context, uuid.UUID) bool { return false }, func(context.Context, uuid.UUID) bool { return false })
	rec := askCall(t, h, map[string]any{"text": "what are my best selling products?"})
	if rec.Code != http.StatusPaymentRequired || w.spent != 0 {
		t.Fatalf("status %d spent %d: %s", rec.Code, w.spent, rec.Body.String())
	}
}
