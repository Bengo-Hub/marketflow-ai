package team

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// The Meta primary text asks for the hook in the first 125 characters, and an answer with an
// offer the facts do not give is refused.
func TestMetaPrimaryText(t *testing.T) {
	var gotSystem string
	reply := `{"text":"Is your child bored at home? Tech Explorers is an 8-week coding class in Kisumu.\nTap Sign up and we will call you."}`
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, _ string) string { gotSystem = system; return reply }, nil)
	form := map[string]string{"offer": "Tech Explorers: an 8-week coding class for ages 6-10", "goal": "leads", "cta": "Sign up"}
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "meta_primary_text", Form: form})
	if err != nil || !strings.HasPrefix(out.Text, "Is your child") {
		t.Fatalf("got %+v, %v", out, err)
	}
	if !strings.Contains(gotSystem, "125 characters") || !strings.Contains(gotSystem, "500") {
		t.Fatalf("system misses the hook rule or the limit:\n%s", gotSystem)
	}
	reply = `{"text":"Is your child bored at home? Get 20% off Tech Explorers this week only. Order before Dec 15."}`
	if _, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "meta_primary_text", Form: form}); err == nil {
		t.Fatal("an invented discount and deadline were accepted")
	}
}
