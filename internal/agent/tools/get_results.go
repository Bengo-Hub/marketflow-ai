package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// maxFiguresBytes bounds one reply of marketflow-api's figures routes.
const maxFiguresBytes = 64 << 10

// readFigures reads one of marketflow-api's internal figures routes for a tenant and a number of
// days. The status is 0 when there was no answer.
func readFigures(ctx context.Context, c *http.Client, baseURL, apiKey, path string, tenantID uuid.UUID, days int) ([]byte, int, error) {
	q := url.Values{"tenant_id": {tenantID.String()}, "days": {strconv.Itoa(days)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(baseURL, "/")+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-API-Key", apiKey)
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFiguresBytes))
	return body, resp.StatusCode, err
}

// figureDays reads the "days" argument: 1 to 90, 30 when it is missing or outside that.
func figureDays(argsJSON string) int {
	var a struct {
		Days int `json:"days"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	if a.Days <= 0 || a.Days > 90 {
		return 30
	}
	return a.Days
}

const resultsPath = "/api/v1/internal/os/results"

// GetResults reads what the business's marketing brought in (marketflow-api
// marketingos.Results): leads by source, customers won, deals, orders, meetings and posts, each
// next to the same number of days before. Counts only, no person's details.
type GetResults struct {
	apiBaseURL string
	apiKey     string
	http       *http.Client
	logger     *zap.Logger
}

func NewGetResults(apiBaseURL, apiKey string, logger *zap.Logger) *GetResults {
	return &GetResults{apiBaseURL: apiBaseURL, apiKey: apiKey, http: serviceHTTP(15 * time.Second),
		logger: logger.Named("tool.get_results")}
}

func (*GetResults) Name() string { return "get_results" }
func (*GetResults) Description() string {
	return "Reads what the business's marketing brought in over the last days and over the same number of days before: leads by source and status, leads that became customers, deals won, orders from contacts, meetings, posts published, minutes to the first reply, and the connected accounts. Use it for questions such as why leads went up or down. Counts only. Read only."
}
func (*GetResults) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"days": map[string]any{"type": "integer", "description": "How many days back, 1 to 90 (default 30)"},
	}}
}

func (t *GetResults) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	body, status, err := readFigures(ctx, t.http, t.apiBaseURL, t.apiKey, resultsPath, tenantID, figureDays(argsJSON))
	if err != nil {
		return "", fmt.Errorf("get_results: %w", err)
	}
	if status >= 300 {
		return "", fmt.Errorf("get_results: the figures are not available (status %d)", status)
	}
	return string(body), nil
}
