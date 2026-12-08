package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const gecko = "https://api.geckoterminal.com/api/v2/networks/solana/new_pools?page="
const rpc = "https://api.mainnet-beta.solana.com"

var addr = regexp.MustCompile("^[1-9A-HJ-NP-Za-km-z]{32,44}$")
var hc = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type Pool struct {
	Name, Address, Mint    string
	Created                time.Time
	Liquidity, Price       float64
	HasLiquidity, HasPrice bool
	MintStatus             string
}
type geckoReply struct {
	Data []struct {
		Attributes struct {
			Address   string
			Name      string
			Created   string          `json:"pool_created_at"`
			Liquidity json.RawMessage `json:"reserve_in_usd"`
			Price     json.RawMessage `json:"base_token_price_usd"`
		}
		Relationships struct {
			BaseToken struct{ Data struct{ ID string } } `json:"base_token"`
		}
	}
}

func readJSON(ctx context.Context, endpoint string, body []byte, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Solana-Paper-Desk/0.1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4_000_000)).Decode(out)
}
func number(v json.RawMessage) (float64, bool) {
	raw := string(v)
	if len(v) > 0 && v[0] == '"' {
		if json.Unmarshal(v, &raw) != nil {
			return 0, false
		}
	}
	f, err := strconv.ParseFloat(raw, 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0
}
func getPools(ctx context.Context, page int) ([]Pool, error) {
	return getPoolURL(ctx, gecko+strconv.Itoa(page))
}
func getPoolURL(ctx context.Context, u string) ([]Pool, error) {
	var d geckoReply
	if err := readJSON(ctx, u, nil, &d); err != nil {
		return nil, err
	}
	if d.Data == nil {
		return nil, fmt.Errorf("unerwartete Antwort von GeckoTerminal")
	}
	p := make([]Pool, 0, len(d.Data))
	seen := map[string]bool{}
	for _, x := range d.Data {
		v := x.Attributes
		m := strings.TrimPrefix(x.Relationships.BaseToken.Data.ID, "solana_")
		if !addr.MatchString(v.Address) || seen[v.Address] {
			continue
		}
		if !addr.MatchString(m) {
			m = ""
		}
		a, _ := time.Parse(time.RFC3339, v.Created)
		l, ok := number(v.Liquidity)
		q, qok := number(v.Price)
		n := []rune(v.Name)
		if len(n) > 100 {
			n = n[:100]
		}
		p = append(p, Pool{string(n), v.Address, m, a, l, q, ok, qok, "Nicht geprüft"})
		seen[v.Address] = true
	}
	return p, nil
}

type MintReply struct {
	Error *struct {
		Code    int
		Message string
	}
	Result *struct {
		Context struct{ Slot int64 }
		Value   []struct {
			Owner string
			Data  struct {
				Parsed struct {
					Type string
					Info map[string]json.RawMessage
				}
			}
		}
	}
}

func mintStatus(owner, typ string, field json.RawMessage, ok bool) string {
	if (owner != "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA" && owner != "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb") || typ != "mint" || !ok {
		return "Unbekannt"
	}
	if string(field) == "null" {
		return "Widerrufen"
	}
	var a string
	if json.Unmarshal(field, &a) == nil && addr.MatchString(a) {
		return "Aktiv"
	}
	return "Unbekannt"
}
func attachMints(ctx context.Context, pools []Pool, now time.Time) (int64, error) {
	var ids []string
	idx := map[string]int{}
	for _, p := range pools {
		if p.Mint == "" || (!p.Created.IsZero() && now.Sub(p.Created) > 6*time.Hour) {
			continue
		}
		if _, ok := idx[p.Mint]; !ok && len(ids) < 70 {
			idx[p.Mint] = len(ids)
			ids = append(ids, p.Mint)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "getMultipleAccounts", "params": []any{ids, map[string]string{"encoding": "jsonParsed", "commitment": "confirmed"}}})
	var d MintReply
	err := readJSON(ctx, rpc, req, &d)
	if err == nil && d.Error != nil {
		err = fmt.Errorf("RPC %d", d.Error.Code)
	}
	if err == nil && (d.Result == nil || len(d.Result.Value) != len(ids)) {
		err = fmt.Errorf("unvollständige RPC-Antwort")
	}
	for i := range pools {
		j, ok := idx[pools[i].Mint]
		if !ok {
			continue
		}
		if err != nil {
			pools[i].MintStatus = "Unbekannt"
			continue
		}
		v := d.Result.Value[j]
		a, found := v.Data.Parsed.Info["mintAuthority"]
		pools[i].MintStatus = mintStatus(v.Owner, v.Data.Parsed.Type, a, found)
	}
	if err != nil {
		return 0, err
	}
	return d.Result.Context.Slot, nil
}
