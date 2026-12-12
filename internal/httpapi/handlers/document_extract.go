package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// Document reading for treasury (cash control backlog C36). treasury-api reads PDFs that carry a
// text layer itself; photos and scans of bank statements, M-Pesa statements and handwritten
// receipt sheets come here. A vision model lists the lines it can see; every line is checked in
// code (a real date, a positive amount, a known direction) before it goes back, and treasury still
// shows each line for a person to confirm before anything posts. Images arrive as data URLs only:
// this endpoint never fetches an address.

// VisionFunc asks a vision model one question with pictures (data URLs).
type VisionFunc func(ctx context.Context, system, user string, images []string) (reply, model string, costUSD float64, err error)

// DocumentExtractHandler serves POST /api/v1/internal/documents/extract (S2S).
type DocumentExtractHandler struct {
	vision VisionFunc
	logger *zap.Logger
}

func NewDocumentExtractHandler(vision VisionFunc, logger *zap.Logger) *DocumentExtractHandler {
	return &DocumentExtractHandler{vision: vision, logger: logger.Named("documents.extract")}
}

type documentExtractRequest struct {
	TenantID string   `json:"tenant_id"`
	Kind     string   `json:"kind"` // bank_statement | receipt_sheet | receipt
	Images   []string `json:"images"`
	Currency string   `json:"currency,omitempty"`
	Hint     string   `json:"hint,omitempty"` // e.g. the bank or the branch, from treasury's own data
}

// DocumentLine is one row read from the document.
type DocumentLine struct {
	Date        string  `json:"date"`
	Description string  `json:"description,omitempty"`
	Reference   string  `json:"reference,omitempty"`
	Payer       string  `json:"payer,omitempty"`
	Phone       string  `json:"phone,omitempty"`
	InvoiceNo   string  `json:"invoice_no,omitempty"`
	BookNo      string  `json:"book_no,omitempty"`
	Amount      float64 `json:"amount"`
	Direction   string  `json:"direction"` // credit | debit
	Balance     float64 `json:"balance,omitempty"`
	Unclear     bool    `json:"unclear,omitempty"`
}

const (
	maxDocImages     = 6
	maxDocImageBytes = 6 << 20 // per data URL, before decoding
	maxDocLines      = 300
	maxDocText       = 200
)

var docKinds = map[string]string{
	"bank_statement": "a bank or M-Pesa statement: every transaction row",
	"receipt_sheet":  "a handwritten daily sales or receipt sheet: every sale or payment row",
	"receipt":        "one receipt: its lines and total",
}

var docImage = regexp.MustCompile(`^data:image/(png|jpeg|jpg|webp);base64,[A-Za-z0-9+/=\s]+$`)

const documentExtractSystem = `You read photos or scans of a Kenyan business document and list the money rows you can see.
Reply with ONE JSON object: {"lines":[{"date":"YYYY-MM-DD","description":"","reference":"","payer":"","phone":"","invoice_no":"","book_no":"","amount":<number>,"direction":"credit|debit","balance":<number or 0>,"unclear":<true if any part was hard to read>}]}
Rules: copy references, names and numbers exactly as written; never guess a figure you cannot read, mark the row unclear instead; amounts are positive numbers without currency or commas; money received is credit, money paid out is debit; leave a field empty when it is not on the document; at most 300 lines; an empty list is a good answer.`

// Extract handles POST /api/v1/internal/documents/extract.
func (h *DocumentExtractHandler) Extract(w http.ResponseWriter, r *http.Request) {
	var req documentExtractRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDocImages*maxDocImageBytes+64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	what, ok := docKinds[req.Kind]
	if !ok {
		writeError(w, http.StatusBadRequest, "kind must be bank_statement, receipt_sheet or receipt")
		return
	}
	if strings.TrimSpace(req.TenantID) == "" || len(req.Images) == 0 || len(req.Images) > maxDocImages {
		writeError(w, http.StatusBadRequest, "tenant_id and 1 to 6 images are required")
		return
	}
	for _, img := range req.Images {
		if len(img) > maxDocImageBytes || !docImage.MatchString(img) {
			writeError(w, http.StatusBadRequest, "images must be PNG, JPEG or WebP data URLs of at most 6 MB")
			return
		}
	}
	if h.vision == nil {
		writeError(w, http.StatusServiceUnavailable, "no vision model configured")
		return
	}
	user := "This is " + what + "."
	if c := strings.TrimSpace(req.Currency); c != "" {
		user += " Currency: " + docClip(c, 8) + "."
	}
	if hint := strings.TrimSpace(req.Hint); hint != "" {
		user += "\nContext from the business's own records:\n" + guardrail.Quote("hint", docClip(hint, 500))
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	reply, model, cost, err := h.vision(ctx, documentExtractSystem+"\n"+guardrail.UntrustedRule, user, req.Images)
	if err != nil {
		h.logger.Warn("document extract: no model answer", zap.String("tenant_id", req.TenantID), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "no vision model available")
		return
	}
	var out struct {
		Lines []DocumentLine `json:"lines"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		h.logger.Warn("document extract: unreadable model answer", zap.String("tenant_id", req.TenantID))
		writeJSON(w, http.StatusOK, map[string]any{"lines": []DocumentLine{}, "model": model, "cost_usd": cost})
		return
	}
	kept, dropped := FilterDocumentLines(out.Lines)
	writeJSON(w, http.StatusOK, map[string]any{"lines": kept, "dropped": dropped, "model": model, "cost_usd": cost})
}

// FilterDocumentLines keeps rows with a real date, a positive amount and a known direction,
// trims the text fields, and caps the list. It returns how many rows it left out.
func FilterDocumentLines(lines []DocumentLine) ([]DocumentLine, int) {
	out := make([]DocumentLine, 0, len(lines))
	dropped := 0
	for _, l := range lines {
		if len(out) >= maxDocLines {
			dropped++
			continue
		}
		l.Direction = strings.ToLower(strings.TrimSpace(l.Direction))
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(l.Date)); err != nil ||
			l.Amount <= 0 || l.Amount > 1e12 || (l.Direction != "credit" && l.Direction != "debit") {
			dropped++
			continue
		}
		l.Date = strings.TrimSpace(l.Date)
		l.Description = docClip(strings.TrimSpace(l.Description), maxDocText)
		l.Reference = docClip(strings.TrimSpace(l.Reference), 64)
		l.Payer = docClip(strings.TrimSpace(l.Payer), 120)
		l.Phone = docClip(strings.TrimSpace(l.Phone), 20)
		l.InvoiceNo = docClip(strings.TrimSpace(l.InvoiceNo), 40)
		l.BookNo = docClip(strings.TrimSpace(l.BookNo), 40)
		if l.Balance < 0 || l.Balance > 1e13 {
			l.Balance = 0
		}
		out = append(out, l)
	}
	return out, dropped
}

func docClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
