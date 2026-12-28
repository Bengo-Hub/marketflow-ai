package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

// Document reading for treasury (cash control backlog C36). treasury-api reads PDFs that carry a
// text layer itself; photos, scanned PDFs and handwritten receipt sheets come here. A vision model
// lists the lines it can see; every line is checked in code (a real date, a positive amount, a
// known direction) before it goes back, and treasury still shows each line for a person to confirm
// before anything posts. Pictures and PDFs arrive as data URLs only: this endpoint never fetches an
// address.
//
// A read is paid work: it takes the registry's document_read price first, is topped up to the real
// model cost, and is refunded when nothing could be read. A business without credits gets the usual
// 402 credits_exhausted.

// VisionFunc asks a vision model one question with pictures (data URLs).
type VisionFunc func(ctx context.Context, system, user string, images []string) (reply, model string, costUSD float64, err error)

// ErrReplyCut: the model ran out of room before the last row, so the document is too long for one
// read.
var ErrReplyCut = errors.New("the model's answer was cut short")

// DocumentTooLongCode is the error code of a 422 for a document with more rows than one read holds.
const DocumentTooLongCode = "document_too_long"

// DocumentExtractHandler serves POST /api/v1/internal/documents/extract (S2S).
type DocumentExtractHandler struct {
	vision VisionFunc
	os     *OSHandler // charges the read; nil reads for free (tests, no billing)
	logger *zap.Logger
}

func NewDocumentExtractHandler(vision VisionFunc, logger *zap.Logger) *DocumentExtractHandler {
	return &DocumentExtractHandler{vision: vision, logger: logger.Named("documents.extract")}
}

// WithCredits charges each read to the business through os, like every other paid path.
func (h *DocumentExtractHandler) WithCredits(os *OSHandler) *DocumentExtractHandler {
	h.os = os
	return h
}

type documentExtractRequest struct {
	TenantID string   `json:"tenant_id"`
	Kind     string   `json:"kind"` // bank_statement | receipt_sheet | receipt
	Images   []string `json:"images"`
	PDF      string   `json:"pdf,omitempty"` // a scanned PDF, instead of images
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
	maxDocImageBytes = 6 << 20  // per data URL, before decoding
	maxDocPDFBytes   = 14 << 20 // the same for a PDF: about 10 MB of file
	maxDocLines      = 300
	maxDocText       = 200
)

var docKinds = map[string]string{
	"bank_statement": "a bank or M-Pesa statement: every transaction row",
	"receipt_sheet":  "a handwritten daily sales or receipt sheet: every sale or payment row",
	"receipt":        "one receipt: its lines and total",
}

// docCharges is what each kind is called on the business's credit history.
var docCharges = map[string]string{
	"bank_statement": "Bank statement reading",
	"receipt_sheet":  "Receipt sheet reading",
	"receipt":        "Receipt reading",
}

var docImage = regexp.MustCompile(`^data:image/(png|jpeg|jpg|webp);base64,[A-Za-z0-9+/=\s]+$`)

const documentExtractSystem = `You read photos or scans of a Kenyan business document and list the money rows you can see.
Reply with ONE JSON object: {"lines":[{"date":"YYYY-MM-DD","description":"","reference":"","payer":"","phone":"","invoice_no":"","book_no":"","amount":<number>,"direction":"credit|debit","balance":<number>,"unclear":<true if any part was hard to read>}]}
Rules: copy references, names and numbers exactly as written; never guess a figure you cannot read, mark the row unclear instead; amounts are positive numbers without currency or commas; money received is credit, money paid out is debit; leave out a field that is not on the document, and leave out unclear when the row was easy to read; write compact JSON without spaces, line breaks or a code fence; read every page; at most 300 lines; an empty list is a good answer.`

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
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	pages := req.Images
	if req.PDF != "" {
		if len(req.Images) > 0 {
			writeError(w, http.StatusBadRequest, "send images or a pdf, not both")
			return
		}
		if len(req.PDF) > maxDocPDFBytes || !isPDFDataURL(req.PDF) {
			writeError(w, http.StatusBadRequest, "pdf must be a PDF data URL of at most 14 MB")
			return
		}
		pages = []string{req.PDF}
	}
	if len(pages) == 0 || len(req.Images) > maxDocImages {
		writeError(w, http.StatusBadRequest, "1 to 6 images or one pdf are required")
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

	key, price, ok := h.charge(w, r, tenantID, req, pages)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	reply, model, cost, err := h.vision(ctx, documentExtractSystem+"\n"+guardrail.UntrustedRule, user, pages)
	if err != nil {
		h.refund(r, tenantID, key)
		h.logger.Warn("document extract: no model answer", zap.String("tenant_id", req.TenantID), zap.Error(err))
		if errors.Is(err, ErrReplyCut) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": DocumentTooLongCode,
				"message": "the document has more rows than one read can hold; send fewer pages at a time"})
			return
		}
		writeError(w, http.StatusServiceUnavailable, "no vision model available")
		return
	}
	var out struct {
		Lines []DocumentLine `json:"lines"`
	}
	if err := json.Unmarshal([]byte(jsonObjectIn(reply)), &out); err != nil {
		h.logger.Warn("document extract: unreadable model answer", zap.String("tenant_id", req.TenantID), zap.String("model", model))
	}
	kept, dropped := FilterDocumentLines(out.Lines)
	if len(kept) == 0 {
		h.refund(r, tenantID, key)
	} else if h.os != nil {
		h.os.chargeOverrun(r.Context(), tenantID, key, docCharges[req.Kind], price, cost)
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": kept, "dropped": dropped, "model": model, "cost_usd": cost})
}

// charge takes the price of one read before any model runs. key is empty when nothing was charged
// (no billing, an exempt business); ok is false when the refusal was already written. The key holds
// the caller's Idempotency-Key, so a resend of the same read is charged once.
func (h *DocumentExtractHandler) charge(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req documentExtractRequest, pages []string) (key string, price int, ok bool) {
	if h.os == nil || h.os.credits == nil {
		return "", 0, true
	}
	ctx := r.Context()
	// The readers are paid models, so a trial's starter credits do not cover them (owner, 2026-12-03).
	// An unreadable balance goes on to the charge, which refuses when it cannot be taken.
	if paid, _ := h.os.paidBalance(ctx, tenantID, -1); paid == 0 {
		writeCreditsExhausted(w, "")
		return "", 0, false
	}
	id := docClip(strings.TrimSpace(r.Header.Get("Idempotency-Key")), 100)
	if id == "" {
		sum := sha256.New()
		for _, p := range pages {
			sum.Write([]byte(p))
		}
		id = hex.EncodeToString(sum.Sum(nil)[:16])
	}
	price = h.os.prices(ctx).Price(registry.DocumentRead, 1)
	key, ok = h.os.charge(w, r.WithContext(WithBoughtFirst(ctx)), tenantID, int64(price),
		"docread:"+tenantID.String()+":"+id, docCharges[req.Kind])
	return key, price, ok
}

func (h *DocumentExtractHandler) refund(r *http.Request, tenantID uuid.UUID, key string) {
	if h.os != nil {
		h.os.refund(r, tenantID, key)
	}
}

// isPDFDataURL checks the prefix and that the data really starts as a PDF.
func isPDFDataURL(s string) bool {
	data, ok := strings.CutPrefix(s, ai.PDFDataURL)
	if !ok || len(data) < 8 {
		return false
	}
	head, err := base64.StdEncoding.DecodeString(data[:8])
	return err == nil && strings.HasPrefix(string(head), "%PDF")
}

// jsonObjectIn is the JSON object in a model's reply: Claude may put it in a code fence or add a
// line of its own, and the whole answer was then read as no rows at all.
func jsonObjectIn(s string) string {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return s
	}
	return s[i : j+1]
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
