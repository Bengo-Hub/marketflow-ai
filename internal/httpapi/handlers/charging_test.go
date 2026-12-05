package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

// keySpender records each spend's key and units.
type keySpender struct {
	decision CreditDecision
	keys     []string
	units    []int64
}

func (k *keySpender) Spend(_ context.Context, _ uuid.UUID, units int64, key string) (CreditDecision, error) {
	k.keys, k.units = append(k.keys, key), append(k.units, units)
	return k.decision, nil
}

func (k *keySpender) Refund(context.Context, uuid.UUID, string) error { return nil }

func osWith(c CreditSpender) *OSHandler {
	return &OSHandler{credits: c, logger: zap.NewNop(), registry: func(context.Context) registry.Registry { return registry.Defaults() }}
}

// The same USD cost tops up to the same credits on every path: the registry's CostCredits.
func TestOverrunIsTheRegistryFormulaOnEveryPath(t *testing.T) {
	reg := registry.Defaults()
	for _, usd := range []float64{0.0093, 0.07, 0.245, 1.3} {
		for _, label := range []string{"Storyboard", "Video ad", "Poster", "Picture made with AI", "Video ad script", "Marketing team request"} {
			s := &keySpender{decision: CreditDecision{Allowed: true}}
			got := osWith(s).chargeOverrun(context.Background(), uuid.New(), "render:v1", label, 1, usd)
			want := max(0, reg.CostCredits(usd)-1)
			if got != want {
				t.Fatalf("%s at %v USD: top-up %d, want %d", label, usd, got, want)
			}
			if want > 0 && (len(s.keys) != 1 || s.keys[0] != "render:v1:cost" || s.units[0] != int64(want)) {
				t.Fatalf("%s: spent %v under %v, want %d under render:v1:cost", label, s.units, s.keys, want)
			}
		}
	}
}

func TestOverrunSkipsFreeAndExemptWork(t *testing.T) {
	s := &keySpender{decision: CreditDecision{Allowed: true}}
	h := osWith(s)
	if got := h.chargeOverrun(context.Background(), uuid.New(), "", "Storyboard", 1, 5); got != 0 {
		t.Fatalf("an exempt job (no charge key) was topped up by %d", got)
	}
	if got := h.chargeOverrun(context.Background(), uuid.New(), "render:v1", "Storyboard", 0, 5); got != 0 {
		t.Fatalf("free work was topped up by %d", got)
	}
	ex := &keySpender{decision: CreditDecision{Allowed: true, Exempt: true}}
	if got := osWith(ex).chargeOverrun(context.Background(), uuid.New(), "render:v1", "Storyboard", 1, 5); got != 0 {
		t.Fatalf("an exempt answer still counted %d credits", got)
	}
	if len(s.keys) != 0 {
		t.Fatalf("spent for free or exempt work: %v", s.keys)
	}
}

func TestTurnOverrunUsesTheMeter(t *testing.T) {
	s := &keySpender{decision: CreditDecision{Allowed: true}}
	m := &llm.Meter{}
	m.Add(llm.Call{CostUSD: 0.2, Paid: true})
	got := osWith(s).chargeTurnOverrun(context.Background(), uuid.New(), "run1", "Marketing team request", 1, m)
	if want := registry.Defaults().CostCredits(0.2) - 1; got != want || s.keys[0] != "os:run1:cost" {
		t.Fatalf("turn top-up %d under %v, want %d under os:run1:cost", got, s.keys, want)
	}
}

func TestAttemptKeyKeepsTheFirstAndSeparatesRetries(t *testing.T) {
	if attemptKey("script:v", 0) != "script:v" || attemptKey("script:v", 1) != "script:v" {
		t.Fatal("the first attempt must keep the old key")
	}
	if attemptKey("script:v", 2) != "script:v:2" {
		t.Fatal("a retry must get its own key")
	}
}

func TestFixedPricesComeFromTheRegistry(t *testing.T) {
	over, err := registry.Merge(registry.Defaults(), `{"outputs":{"chat_turn":{"name":"Turn","kind":"fee","credits":2},"agent_run":{"name":"Run","kind":"fee","credits":3}}}`)
	if err != nil {
		t.Fatal(err)
	}
	src := func(context.Context) registry.Registry { return over }
	h := &OSHandler{registry: src, logger: zap.NewNop()}
	if h.turnCredits(context.Background()) != 2 {
		t.Fatal("team turn not priced from the registry")
	}
	if (&ChatHandler{prices: src}).turnCredits(context.Background()) != 2 {
		t.Fatal("chat turn not priced from the registry")
	}
	if fixedPrice(context.Background(), src, registry.AgentRun, 1) != 3 {
		t.Fatal("agent run not priced from the registry")
	}
	if (&ChatHandler{}).turnCredits(context.Background()) != 1 {
		t.Fatal("without prices a chat turn keeps the default 1 credit")
	}
}
