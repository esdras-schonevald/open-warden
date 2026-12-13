// Package balance fetches the remaining provider credit for providers that
// expose a balance endpoint. It is best-effort: unsupported providers and
// failures are reported as errors and never block a session.
package balance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrUnsupported means the provider has no public balance endpoint for a
// regular inference key.
var ErrUnsupported = errors.New("provider does not expose a balance endpoint")

// Endpoints are variables for tests; production uses the provider defaults.
var (
	deepSeekURL    = "https://api.deepseek.com/user/balance"
	openRouterURL  = "https://openrouter.ai/api/v1/credits"
	siliconFlowURL = "https://api.siliconflow.com/v1/user/info"
)

// Snapshot is one provider balance reading.
type Snapshot struct {
	Provider  string    `json:"provider"`
	Currency  string    `json:"currency"`
	Amount    float64   `json:"amount"`
	Available bool      `json:"available"`
	Detail    string    `json:"detail,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// Fetch reads the remaining balance for a provider. apiKey must be the
// provider inference key; it is sent only to the provider's own endpoint.
func Fetch(ctx context.Context, providerID, apiKey string) (Snapshot, error) {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	if apiKey == "" {
		return Snapshot{}, fmt.Errorf("%s: missing API key", providerID)
	}
	switch providerID {
	case "deepseek":
		return fetchDeepSeek(ctx, apiKey)
	case "openrouter":
		return fetchOpenRouter(ctx, apiKey)
	case "siliconflow":
		return fetchSiliconFlow(ctx, apiKey)
	default:
		return Snapshot{}, ErrUnsupported
	}
}

func fetchDeepSeek(ctx context.Context, apiKey string) (Snapshot, error) {
	var out struct {
		IsAvailable  bool `json:"is_available"`
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := getJSON(ctx, deepSeekURL, apiKey, &out); err != nil {
		return Snapshot{}, err
	}
	if len(out.BalanceInfos) == 0 {
		return Snapshot{}, errors.New("deepseek: empty balance response")
	}
	info := out.BalanceInfos[0]
	for _, candidate := range out.BalanceInfos {
		if strings.EqualFold(candidate.Currency, "USD") {
			info = candidate
			break
		}
	}
	if !strings.EqualFold(info.Currency, "USD") {
		return Snapshot{}, fmt.Errorf("deepseek: no USD balance (currency %s)", info.Currency)
	}
	amount, err := parseAmount(info.TotalBalance)
	if err != nil {
		return Snapshot{}, fmt.Errorf("deepseek: %w", err)
	}
	return Snapshot{
		Provider:  "deepseek",
		Currency:  info.Currency,
		Amount:    amount,
		Available: out.IsAvailable,
		Detail:    "total_balance",
		CheckedAt: time.Now().UTC(),
	}, nil
}

func fetchOpenRouter(ctx context.Context, apiKey string) (Snapshot, error) {
	var out struct {
		Data struct {
			TotalCredits float64 `json:"total_credits"`
			TotalUsage   float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := getJSON(ctx, openRouterURL, apiKey, &out); err != nil {
		return Snapshot{}, err
	}
	amount := out.Data.TotalCredits - out.Data.TotalUsage
	if amount < 0 {
		amount = 0
	}
	return Snapshot{
		Provider:  "openrouter",
		Currency:  "USD",
		Amount:    amount,
		Available: true,
		Detail:    "credits - usage",
		CheckedAt: time.Now().UTC(),
	}, nil
}

func fetchSiliconFlow(ctx context.Context, apiKey string) (Snapshot, error) {
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Balance      string `json:"balance"`
			TotalBalance string `json:"totalBalance"`
		} `json:"data"`
	}
	if err := getJSON(ctx, siliconFlowURL, apiKey, &out); err != nil {
		return Snapshot{}, err
	}
	if out.Code != 20000 {
		return Snapshot{}, fmt.Errorf("siliconflow: %s", strings.TrimSpace(out.Message))
	}
	raw := out.Data.TotalBalance
	if raw == "" {
		raw = out.Data.Balance
	}
	amount, err := parseAmount(raw)
	if err != nil {
		return Snapshot{}, fmt.Errorf("siliconflow: %w", err)
	}
	return Snapshot{
		Provider:  "siliconflow",
		Currency:  "USD",
		Amount:    amount,
		Available: true,
		Detail:    "totalBalance",
		CheckedAt: time.Now().UTC(),
	}, nil
}

func getJSON(ctx context.Context, url, apiKey string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "warden-balance")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("balance endpoint returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("parse balance: %w", err)
	}
	return nil
}

func parseAmount(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errors.New("empty amount")
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q", raw)
	}
	return v, nil
}
