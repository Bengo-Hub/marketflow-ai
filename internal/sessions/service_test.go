package sessions

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"
)

// Runs against the local marketflow database (shared with marketflow-api); skips without it.
func openDB(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("SKIP_POSTGRES_TESTS") != "" {
		t.Skip("SKIP_POSTGRES_TESTS set")
	}
	db, err := sql.Open("pgx", "postgres://postgres:postgres@localhost:5432/marketflow?sslmode=disable")
	if err != nil || db.Ping() != nil {
		t.Skip("local postgres unreachable")
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func twoTenants(t *testing.T, db *sql.DB) (uuid.UUID, uuid.UUID) {
	t.Helper()
	rows, err := db.Query(`SELECT id FROM tenants ORDER BY created_at LIMIT 2`)
	if err != nil {
		t.Skipf("tenants table: %v", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		t.Skip("needs two local tenants")
	}
	return ids[0], ids[1]
}

func TestClientChosenSessionID(t *testing.T) {
	db := openDB(t)
	a, b := twoTenants(t, db)
	s := NewService(db, zap.NewNop())
	ctx := context.Background()
	sid := uuid.New()
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM chat_sessions WHERE id = $1`, sid) })

	created, err := s.CreateSessionWithID(ctx, a, sid, "web_widget")
	if err != nil || !created {
		t.Fatalf("create with the client's id: %v %v", created, err)
	}
	if _, err := s.LoadHistory(ctx, a, sid); err != nil {
		t.Fatalf("the session must load for its tenant: %v", err)
	}
	// Another tenant cannot claim the id, and cannot read the session.
	if created, err := s.CreateSessionWithID(ctx, b, sid, "web_widget"); err != nil || created {
		t.Fatalf("another tenant took the id: %v %v", created, err)
	}
	if _, err := s.LoadHistory(ctx, b, sid); err == nil {
		t.Fatal("another tenant read the session")
	}
}

// The conversation keeps its first lead, and only its own tenant can set it.
func TestLinkLead(t *testing.T) {
	db := openDB(t)
	a, b := twoTenants(t, db)
	s := NewService(db, zap.NewNop())
	ctx := context.Background()
	sid, err := s.CreateSession(ctx, a, "web_widget")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM chat_sessions WHERE id = $1`, sid) })
	lead := func(tenant uuid.UUID) uuid.UUID {
		id := uuid.New()
		if _, err := db.Exec(`INSERT INTO leads (id, tenant_id, created_at, updated_at) VALUES ($1, $2, now(), now())`, id, tenant); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM leads WHERE id = $1`, id) })
		return id
	}
	first := lead(a)
	for _, c := range []struct {
		tenant, lead uuid.UUID
	}{{b, lead(b)}, {a, first}, {a, lead(a)}} {
		if err := s.LinkLead(ctx, c.tenant, sid, c.lead); err != nil {
			t.Fatal(err)
		}
	}
	var got uuid.UUID
	if err := db.QueryRow(`SELECT lead_id FROM chat_sessions WHERE id = $1`, sid).Scan(&got); err != nil || got != first {
		t.Fatalf("lead %s, want %s (%v)", got, first, err)
	}
}

func TestDeleteTurnAndClear(t *testing.T) {
	db := openDB(t)
	a, b := twoTenants(t, db)
	s := NewService(db, zap.NewNop())
	ctx := context.Background()
	sid, err := s.CreateSession(ctx, a, "web_widget")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM chat_sessions WHERE id = $1`, sid) })
	for _, q := range []string{"q0", "q1", "q2"} {
		if err := s.AppendMessages(ctx, a, sid, ai.Message{Role: "user", Content: q}, ai.Message{Role: "assistant", Content: "a" + q[1:]}); err != nil {
			t.Fatal(err)
		}
	}

	// Another tenant cannot touch it; out of range is ErrNoTurn.
	if err := s.DeleteTurn(ctx, b, sid, 0); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("other tenant: %v", err)
	}
	if err := s.DeleteTurn(ctx, a, sid, 3); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("out of range: %v", err)
	}
	// Remove the middle turn: q0/a0 and q2/a2 stay, in order.
	if err := s.DeleteTurn(ctx, a, sid, 1); err != nil {
		t.Fatal(err)
	}
	h, _ := s.LoadHistory(ctx, a, sid)
	got := ""
	for _, m := range h {
		got += m.Content + ","
	}
	var count int
	_ = db.QueryRow(`SELECT message_count FROM chat_sessions WHERE id = $1`, sid).Scan(&count)
	if got != "q0,a0,q2,a2," || count != 4 {
		t.Fatalf("after delete: %s count %d", got, count)
	}

	// Clear empties it; clearing an unknown id is not an error.
	if err := s.ClearSession(ctx, a, sid); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.LoadHistory(ctx, a, sid); len(h) != 0 {
		t.Fatalf("after clear: %v", h)
	}
	if err := s.ClearSession(ctx, a, uuid.New()); err != nil {
		t.Fatal(err)
	}
}

func TestRateTurn(t *testing.T) {
	db := openDB(t)
	a, b := twoTenants(t, db)
	s := NewService(db, zap.NewNop())
	ctx := context.Background()
	sid, err := s.CreateSession(ctx, a, "web_widget")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM chat_sessions WHERE id = $1`, sid) })
	for _, q := range []string{"q0", "q1"} {
		if err := s.AppendMessages(ctx, a, sid, ai.Message{Role: "user", Content: q}, ai.Message{Role: "assistant", Content: "a" + q[1:]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RateTurn(ctx, b, sid, 0, true); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("another tenant rated: %v", err)
	}
	if _, err := s.RateTurn(ctx, a, sid, 2, true); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("out of range: %v", err)
	}
	first, err := s.RateTurn(ctx, a, sid, 1, true)
	if err != nil || first.Question != "q1" || first.Answer != "a1" || first.WasHelpful {
		t.Fatalf("first rating: %+v %v", first, err)
	}
	again, err := s.RateTurn(ctx, a, sid, 1, true)
	if err != nil || !again.WasHelpful {
		t.Fatalf("a second helpful must say it was already helpful: %+v %v", again, err)
	}
	if _, err := s.RateTurn(ctx, a, sid, 1, false); err != nil {
		t.Fatal(err)
	}
	var fb string
	_ = db.QueryRow(`SELECT messages->3->>'feedback' FROM chat_sessions WHERE id = $1`, sid).Scan(&fb)
	h, _ := s.LoadHistory(ctx, a, sid)
	if fb != "down" || len(h) != 4 {
		t.Fatalf("feedback %q, history %d", fb, len(h))
	}

	// An answer stored with what produced it gives that back, with the earlier rating.
	if err := s.AppendMessages(ctx, a, sid, ai.Message{Role: "user", Content: "q2"}, ai.Message{Role: "assistant", Content: "a2"},
		AnswerMeta{Route: "kb_direct", Intent: "faq"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RateTurn(ctx, a, sid, 2, false); err != nil {
		t.Fatal(err)
	}
	got, err := s.RateTurn(ctx, a, sid, 2, true)
	if err != nil || got.Route != "kb_direct" || got.Intent != "faq" || got.Previous != "down" {
		t.Fatalf("meta: %+v %v", got, err)
	}
}

// A long conversation keeps its last messages word for word and the rest as a summary; turns
// keep their numbers for ratings and deletes, and stored messages are cut to MaxChars.
func TestCompactionSummarisesAndKeepsTurnNumbers(t *testing.T) {
	db := openDB(t)
	a, _ := twoTenants(t, db)
	ctx := context.Background()
	var seen []ai.Message
	cfg := CompactConfig{After: 10, Keep: 4, HardCap: 20, MaxChars: 50, Timeout: 5 * time.Second, Workers: 1}
	s := NewService(db, zap.NewNop()).WithCompaction(func(_ context.Context, prev string, older []ai.Message) (string, error) {
		seen = older
		return "summary of " + strconv.Itoa(len(older)) + " after " + prev, nil
	}, cfg)
	sid, err := s.CreateSession(ctx, a, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.ClearSession(context.Background(), a, sid) })
	long := strings.Repeat("x", 80) // over MaxChars: stored cut
	for i := 0; i < 6; i++ {
		if err := s.AppendMessages(ctx, a, sid, ai.Message{Role: "user", Content: "q" + strconv.Itoa(i) + long}, ai.Message{Role: "assistant", Content: "a" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	// 12 messages is over After (10): the background compaction may already have run; running
	// it here as well must leave the same result.
	if err := s.Compact(ctx, a, sid); err != nil {
		t.Fatal(err)
	}
	h, err := s.LoadHistory(ctx, a, sid)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 5 || h[0].Role != ai.SummaryRole || !strings.HasPrefix(h[0].Content, "summary of 8") || !strings.HasPrefix(h[1].Content, "q4") {
		t.Fatalf("history after compaction = %+v (summarised %d)", h, len(seen))
	}
	if n := len([]rune(h[1].Content)); n != 51 {
		t.Fatalf("message not cut to MaxChars: %d runes", n)
	}
	// Turn 5 (q5/a5) is still rated by its number from the start; turn 1 was summarised.
	got, err := s.RateTurn(ctx, a, sid, 5, true)
	if err != nil || got.Answer != "a5" {
		t.Fatalf("rate turn 5: %+v %v", got, err)
	}
	if _, err := s.RateTurn(ctx, a, sid, 1, true); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("a summarised turn must be gone: %v", err)
	}
	if err := s.DeleteTurn(ctx, a, sid, 1); !errors.Is(err, ErrNoTurn) {
		t.Fatalf("a summarised turn cannot be deleted: %v", err)
	}
	if err := s.DeleteTurn(ctx, a, sid, 4); err != nil {
		t.Fatalf("delete turn 4: %v", err)
	}
	h, _ = s.LoadHistory(ctx, a, sid)
	if len(h) != 3 || !strings.HasPrefix(h[1].Content, "q5") {
		t.Fatalf("after deleting turn 4: %+v", h)
	}
}

// One alert covers a conversation for some hours; a promise made days later is told again. A trial
// conversation keeps its mark beside it.
func TestHandoffIsRecordedAgainLater(t *testing.T) {
	db := openDB(t)
	a, _ := twoTenants(t, db)
	s := NewService(db, zap.NewNop())
	ctx := context.Background()
	sid := uuid.New()
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM chat_sessions WHERE id = $1`, sid) })
	if created, err := s.CreateSessionWithID(ctx, a, sid, "whatsapp_lead"); err != nil || !created {
		t.Fatalf("session: %v %v", created, err)
	}
	if err := s.MarkTest(ctx, a, sid); err != nil {
		t.Fatal(err)
	}
	promise := func(q string) (question string, alerted, test bool, count int) {
		t.Helper()
		if err := s.AppendMessages(ctx, a, sid, ai.Message{Role: "user", Content: q}, ai.Message{Role: "assistant", Content: "I'll confirm that for you."}, AnswerMeta{Handoff: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT metadata->>'handoff_question', metadata ? 'handoff_alerted_at', COALESCE(metadata->>'test', '') = 'true', escalations FROM chat_sessions WHERE id = $1`, sid).
			Scan(&question, &alerted, &test, &count); err != nil {
			t.Fatal(err)
		}
		return question, alerted, test, count
	}
	set := func(at time.Time, alerted bool) {
		t.Helper()
		m := `jsonb_build_object('handoff_at', $2::text)`
		if alerted {
			m += ` || '{"handoff_alerted_at": "x"}'::jsonb`
		}
		if _, err := db.Exec(`UPDATE chat_sessions SET metadata = metadata || `+m+` WHERE id = $1`, sid, at.UTC().Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}

	if q, _, test, n := promise("first"); q != "first" || !test || n != 1 {
		t.Fatalf("first: %q test=%v %d", q, test, n)
	}
	set(time.Now().Add(-time.Hour), true)
	if q, alerted, _, n := promise("an hour later"); q != "first" || !alerted || n != 1 {
		t.Fatalf("within the window: %q alerted=%v %d", q, alerted, n)
	}
	set(time.Now().Add(-48*time.Hour), true)
	if q, alerted, test, n := promise("two days later"); q != "two days later" || alerted || !test || n != 2 {
		t.Fatalf("after the window: %q alerted=%v test=%v %d", q, alerted, test, n)
	}
	if _, err := db.Exec(`UPDATE chat_sessions SET metadata = metadata || jsonb_build_object('handoff_at', '2020-01-01T00:00:00Z'::text) WHERE id = $1`, sid); err != nil {
		t.Fatal(err)
	}
	if q, _, _, n := promise("still waiting"); q != "two days later" || n != 2 {
		t.Fatalf("a hand-off nobody was told of yet is kept: %q %d", q, n)
	}
}

func TestCompactConfigKeepsPairsAndBounds(t *testing.T) {
	env := map[string]string{"MF_CHAT_KEEP_MESSAGES": "7"}
	cfg, err := CompactConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || cfg.Keep != 8 {
		t.Fatalf("keep %d err %v", cfg.Keep, err)
	}
	env = map[string]string{"MF_CHAT_COMPACT_AFTER": "100", "MF_CHAT_HARD_CAP": "50"}
	if cfg, err = CompactConfigFromEnv(func(k string) string { return env[k] }); err == nil || cfg != DefaultCompactConfig() {
		t.Fatalf("after over hard cap accepted: %+v", cfg)
	}
}
