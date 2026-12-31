package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/chatlead"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/rag"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
)

// oneAnswer is a model that always says the same.
type oneAnswer string

func (a oneAnswer) Chat(context.Context, ai.ChatRequest) (*ai.ChatResponse, error) {
	resp := &ai.ChatResponse{}
	return resp, json.Unmarshal([]byte(`{"choices":[{"message":{"role":"assistant","content":`+quoted(string(a))+`}}]}`), resp)
}

func (a oneAnswer) ChatStream(context.Context, ai.ChatRequest) (<-chan ai.StreamDelta, error) {
	ch := make(chan ai.StreamDelta, 2)
	ch <- ai.StreamDelta{Content: string(a)}
	ch <- ai.StreamDelta{Done: true}
	close(ch)
	return ch, nil
}

func (a oneAnswer) Provider(_ context.Context, name string) (llm.Provider, bool) {
	return llm.Provider{Client: a, Models: llm.Models{Main: "m", Router: "m", Fallback: "m"}}, name == "groq"
}

func quoted(s string) string { b, _ := json.Marshal(s); return string(b) }

// The chat window gets the next step with the first event, and the form for a promise only once the
// answer is finished; a visitor who closed the form gets neither (public/widget/chat.js reads this).
func TestChatSendsTheNextStep(t *testing.T) {
	call := func(answer, body string) string {
		t.Helper()
		router := llm.NewRouter(llm.Config{Providers: oneAnswer(answer), Defaults: llm.DefaultPolicy(llm.Defaults{}), Logger: zap.NewNop()})
		p := rag.NewPipeline(rag.Config{
			LLM: router, Router: ai.NewRouter(router.Client(llm.Nano), "", zap.NewNop()), RedisNamespace: "test", Logger: zap.NewNop(),
			Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialerRetries: 1}),
			Card: func(context.Context, uuid.UUID) rag.BusinessCard {
				return rag.BusinessCard{Name: "Studio", Sales: salesplay.Sales{Play: salesplay.Play{Steps: []salesplay.Step{{
					Key: "price", Topics: []string{salesplay.TopicBuy}, Goal: "send the price", Title: "Get the price", Button: "Send it",
				}}}}}
			},
		})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/public/chat", strings.NewReader(body))
		r.Header.Set("X-Tenant-ID", uuid.NewString())
		rec := httptest.NewRecorder()
		NewChatHandler(p, nil, nil, zap.NewNop()).Chat(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	const promise, late = "I'll confirm the fee for you.", `{"type":"next"`

	got := call("Braids are done on Saturday.", `{"question":"how much are braids?","stream":true,"business_type":"salon"}`)
	if !strings.Contains(got, `"key":"price"`) || strings.Contains(got, late) {
		t.Errorf("the step of the question comes with the first event only:\n%s", got)
	}
	got = call(promise, `{"question":"Where can I park?","stream":true,"business_type":"salon"}`)
	first, rest, ok := strings.Cut(got, late)
	if !ok || strings.Contains(first, `"next"`) || !strings.Contains(rest, `"key":"confirm"`) || !strings.Contains(rest, "[DONE]") {
		t.Errorf("a promise opens its form before the stream ends:\n%s", got)
	}
	if got = call(promise, `{"question":"how much are braids?","stream":true,"business_type":"salon","no_form":true}`); strings.Contains(got, `"form"`) {
		t.Errorf("a closed form came back:\n%s", got)
	}
	if got = call(promise, `{"question":"Where can I park?","business_type":"salon"}`); !strings.Contains(got, `"key":"confirm"`) {
		t.Errorf("the plain answer carries it too:\n%s", got)
	}
}

// A trial conversation makes no lead. On 31 December 2026 trial questions reached a business as a
// customer's.
func TestATrialChatMakesNoLead(t *testing.T) {
	hits := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits <- struct{}{}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	h := NewChatHandler(nil, nil, nil, zap.NewNop()).WithLeadSaver(&chatlead.Saver{BaseURL: srv.URL, Key: "k", Logger: zap.NewNop()})
	turn := rag.ChatInput{TenantID: uuid.New(), SessionID: uuid.New(), Question: "Jane, 0712 345 678", PublicMode: true}
	h.keepLead(withTestChat(context.Background()), turn, "")
	select {
	case <-hits:
		t.Fatal("a trial chat made a lead")
	case <-time.After(200 * time.Millisecond):
	}
}
