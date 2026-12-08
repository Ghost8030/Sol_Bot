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

// API endpoints (variables so tests can point them at a local mock).
var gecko = "https://api.geckoterminal.com/api/v2/networks/solana/new_pools?include=base_token,quote_token&page="
var geckoMulti = "https://api.geckoterminal.com/api/v2/networks/solana/pools/multi/"

const defaultRPC = "https://api.mainnet-beta.solana.com"

const tokenProgram = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"
const token2022 = "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"

// rpc is the Solana JSON-RPC endpoint; loadConfig may point it elsewhere.
var rpc = defaultRPC

var addr = regexp.MustCompile("^[1-9A-HJ-NP-Za-km-z]{32,44}$")
var hc = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Quote assets. A pool listed as SOL/TOKEN is read from the token side.
var quoteMints = map[string]bool{
	"So11111111111111111111111111111111111111112":  true, // wSOL
	"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v": true, // USDC
	"Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB": true, // USDT
	"USD1ttGY1N17NEEHLmELoaybftRBUSErhqYiQzvEmuB":  true, // USD1
}

type Pool struct {
	Name, Address, Mint, Dex string
	Created                  time.Time
	Liquidity, Price         float64
	HasLiquidity, HasPrice   bool
	MintStatus               string
	// Market activity of the last hour (GeckoTerminal).
	VolumeH1, ChangeH1 float64
	BuysH1, SellsH1    int
	// On-chain mint data (getMultipleAccounts).
	FreezeStatus string
	Supply       float64
	Decimals     int
	Risky        []string
}

type txs struct{ Buys, Sells int }
type geckoReply struct {
	Data []struct {
		Attributes struct {
			Address      string
			Name         string
			Created      string                       `json:"pool_created_at"`
			Liquidity    json.RawMessage              `json:"reserve_in_usd"`
			Price        json.RawMessage              `json:"base_token_price_usd"`
			QuotePrice   json.RawMessage              `json:"quote_token_price_usd"`
			Volume       struct{ H1 json.RawMessage } `json:"volume_usd"`
			Change       struct{ H1 json.RawMessage } `json:"price_change_percentage"`
			Transactions struct{ H1 txs }             `json:"transactions"`
		}
		Relationships struct {
			BaseToken  struct{ Data struct{ ID string } } `json:"base_token"`
			QuoteToken struct{ Data struct{ ID string } } `json:"quote_token"`
			Dex        struct{ Data struct{ ID string } } `json:"dex"`
		}
	}
}

type statusErr int

func (e statusErr) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

// readJSON fetches JSON; rate limits (429) and server errors are retried
// twice with a growing pause instead of failing the whole scan.
func readJSON(ctx context.Context, endpoint string, body []byte, out any) error {
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-time.After(time.Duration(try*try) * 3 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		err = readOnce(ctx, endpoint, body, out)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if s, ok := err.(statusErr); ok && s != http.StatusTooManyRequests && s < 500 {
			return err
		}
	}
	return err
}

func readOnce(ctx context.Context, endpoint string, body []byte, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Solana-Paper-Desk/3.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extraHeaders(endpoint) {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return statusErr(resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8_000_000)).Decode(out)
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
		quote := strings.TrimPrefix(x.Relationships.QuoteToken.Data.ID, "solana_")
		if !addr.MatchString(v.Address) || seen[v.Address] {
			continue
		}
		a, _ := time.Parse(time.RFC3339, v.Created)
		l, ok := number(v.Liquidity)
		q, qok := number(v.Price)
		vol, _ := number(v.Volume.H1)
		chg, _ := strconv.ParseFloat(strings.Trim(string(v.Change.H1), `"`), 64)
		buys, sells := v.Transactions.H1.Buys, v.Transactions.H1.Sells
		if quoteMints[m] && addr.MatchString(quote) && !quoteMints[quote] {
			// Listed as SOL/TOKEN: price, buys and sells refer to SOL here.
			m = quote
			q, qok = number(v.QuotePrice)
			buys, sells = sells, buys
			chg = 0
		} else if quoteMints[m] {
			m = ""
		}
		if !addr.MatchString(m) {
			m = ""
		}
		n := []rune(v.Name)
		if len(n) > 100 {
			n = n[:100]
		}
		p = append(p, Pool{
			Name: string(n), Address: v.Address, Mint: m,
			Dex:     strings.TrimPrefix(x.Relationships.Dex.Data.ID, "solana_"),
			Created: a, Liquidity: l, Price: q, HasLiquidity: ok, HasPrice: qok && q > 0,
			MintStatus: "Nicht geprüft", FreezeStatus: "Nicht geprüft",
			VolumeH1: vol, ChangeH1: chg, BuysH1: buys, SellsH1: sells,
		})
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
		Value   []*struct {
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
	if (owner != tokenProgram && owner != token2022) || typ != "mint" || !ok {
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

// Token-2022 extensions that let the issuer seize, freeze, tax, pause or
// block transfers. Any of them makes a token unsellable in practice.
var riskyExt = map[string]bool{
	"permanentDelegate": true, "transferHook": true, "nonTransferable": true,
	"defaultAccountState": true, "pausableConfig": true, "transferFeeConfig": true,
}

func riskyExtensions(raw json.RawMessage) []string {
	var ext []struct {
		Extension string
		State     struct {
			Newer struct {
				BPS int `json:"transferFeeBasisPoints"`
			} `json:"newerTransferFee"`
			Older struct {
				BPS int `json:"transferFeeBasisPoints"`
			} `json:"olderTransferFee"`
		}
	}
	if len(raw) == 0 || json.Unmarshal(raw, &ext) != nil {
		return nil
	}
	var out []string
	for _, e := range ext {
		if !riskyExt[e.Extension] {
			continue
		}
		if e.Extension == "transferFeeConfig" && e.State.Newer.BPS == 0 && e.State.Older.BPS == 0 {
			continue
		}
		out = append(out, e.Extension)
	}
	return out
}

// attachMints reads mint and freeze authority, supply and Token-2022
// extensions for all young pools with a single getMultipleAccounts call.
func attachMints(ctx context.Context, pools []Pool, now time.Time, maxAge time.Duration) (int64, error) {
	var ids []string
	idx := map[string]int{}
	for _, p := range pools {
		if p.Mint == "" || (!p.Created.IsZero() && now.Sub(p.Created) > maxAge) {
			continue
		}
		if _, ok := idx[p.Mint]; !ok && len(ids) < 100 {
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
		if err != nil || d.Result.Value[j] == nil {
			pools[i].MintStatus, pools[i].FreezeStatus = "Unbekannt", "Unbekannt"
			continue
		}
		v := d.Result.Value[j]
		info := v.Data.Parsed.Info
		a, found := info["mintAuthority"]
		pools[i].MintStatus = mintStatus(v.Owner, v.Data.Parsed.Type, a, found)
		f, found := info["freezeAuthority"]
		pools[i].FreezeStatus = mintStatus(v.Owner, v.Data.Parsed.Type, f, found)
		var supply string
		_ = json.Unmarshal(info["supply"], &supply)
		pools[i].Supply, _ = strconv.ParseFloat(supply, 64)
		_ = json.Unmarshal(info["decimals"], &pools[i].Decimals)
		pools[i].Risky = riskyExtensions(info["extensions"])
	}
	if err != nil {
		return 0, err
	}
	return d.Result.Context.Slot, nil
}
