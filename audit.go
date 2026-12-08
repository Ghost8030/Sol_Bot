package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

const birdeyeBase = "https://public-api.birdeye.so"

type Audit struct {
	Good, Err    bool
	Why          string
	Score        int
	Dev          string
	DevBase      float64 // creator's raw token balance at audit time
	Top10, DevPc float64 // shares in percent
	HasDev       bool
	TokenAgeOK   bool
	Source       string
	At           time.Time
}

// rpcCall performs one JSON-RPC request against the configured endpoint.
func rpcCall(ctx context.Context, method string, params []any, out any) error {
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	var env struct {
		Result json.RawMessage
		Error  *struct {
			Code    int
			Message string
		}
	}
	if err := readJSON(ctx, rpc, req, &env); err != nil {
		return fmt.Errorf("RPC %s: %w", method, err)
	}
	if env.Error != nil {
		return fmt.Errorf("RPC %s: %s", method, env.Error.Message)
	}
	return json.Unmarshal(env.Result, out)
}

// Owners of AMM / bonding-curve vaults: liquidity, not holders.
var ammAuthorities = map[string]bool{
	"5Q544fKrFoe6tsEbD7S8EmxGTJYAKtTVhAW5Q5pge4j1": true, // Raydium AMM v4
	"GpMZbSM2GgvTKHJirzeGfMFoaZ8UR2X7F4v8vHTvxFbL": true, // Raydium CPMM
	"WLHv2UAZm6z4KyaaELi5pjdbJh6RESMva1Rnn8pJVVh":  true, // Raydium LaunchLab
}

// rpcTop10 returns the percentage of supply held by the ten largest
// accounts that are not the pool's own vault.
func rpcTop10(ctx context.Context, p Pool) (float64, error) {
	if p.Supply <= 0 {
		return 0, fmt.Errorf("Supply unbekannt")
	}
	var largest struct {
		Value []struct{ Address, Amount string }
	}
	if err := rpcCall(ctx, "getTokenLargestAccounts", []any{p.Mint, map[string]string{"commitment": "confirmed"}}, &largest); err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(largest.Value))
	for _, a := range largest.Value {
		ids = append(ids, a.Address)
	}
	owners := map[string]string{}
	if len(ids) > 0 {
		var acc struct {
			Value []*struct {
				Data struct {
					Parsed struct{ Info struct{ Owner string } }
				}
			}
		}
		if err := rpcCall(ctx, "getMultipleAccounts", []any{ids, map[string]string{"encoding": "jsonParsed", "commitment": "confirmed"}}, &acc); err != nil {
			return 0, err
		}
		for i, v := range acc.Value {
			if v != nil && i < len(ids) {
				owners[ids[i]] = v.Data.Parsed.Info.Owner
			}
		}
	}
	return top10Share(largest.Value, owners, p), nil
}

func top10Share(accs []struct{ Address, Amount string }, owners map[string]string, p Pool) float64 {
	// Tokens the pool should hold if it is roughly 50/50 in value.
	poolTokens := 0.0
	if p.HasPrice && p.Price > 0 {
		poolTokens = p.Liquidity / 2 / p.Price * math.Pow10(p.Decimals)
	}
	sum, n, vaultSeen := 0.0, 0, false
	for _, a := range accs {
		if n == 10 {
			break
		}
		amt, _ := strconv.ParseFloat(a.Amount, 64)
		o := owners[a.Address]
		if o == p.Address || ammAuthorities[o] {
			vaultSeen = true
			continue
		}
		if !vaultSeen && poolTokens > 0 && math.Abs(amt-poolTokens) < 0.25*poolTokens {
			vaultSeen = true
			continue
		}
		sum += amt
		n++
	}
	return 100 * sum / p.Supply
}

type birdeyeReply struct {
	Success bool
	Data    *struct {
		CreatorAddress      *string  `json:"creatorAddress"`
		CreatorOwnerAddress *string  `json:"creatorOwnerAddress"`
		CreationTime        *float64 `json:"creationTime"`
		CreatorPercentage   *float64 `json:"creatorPercentage"`
		Top10HolderPercent  *float64 `json:"top10HolderPercent"`
	}
}

func pct(f *float64) float64 {
	if *f <= 1 { // Birdeye reports fractions
		return *f * 100
	}
	return *f
}

func birdeyeAudit(ctx context.Context, mint string, maxAge time.Duration) (a Audit, err error) {
	var r birdeyeReply
	if err = readJSON(ctx, birdeyeBase+"/defi/token_security?address="+mint, nil, &r); err != nil {
		return a, fmt.Errorf("Birdeye-Audit nicht erreichbar: %w", err)
	}
	d := r.Data
	if !r.Success || d == nil || d.Top10HolderPercent == nil || d.CreatorPercentage == nil {
		return a, fmt.Errorf("Birdeye-Audit nicht vollständig")
	}
	a.Top10, a.DevPc, a.HasDev = pct(d.Top10HolderPercent), pct(d.CreatorPercentage), true
	if d.CreatorAddress != nil && addr.MatchString(*d.CreatorAddress) {
		a.Dev = *d.CreatorAddress
	} else if d.CreatorOwnerAddress != nil && addr.MatchString(*d.CreatorOwnerAddress) {
		a.Dev = *d.CreatorOwnerAddress
	}
	if d.CreationTime != nil && *d.CreationTime > 0 {
		created := time.Unix(int64(*d.CreationTime), 0)
		a.TokenAgeOK = time.Since(created) <= maxAge
		if !a.TokenAgeOK {
			a.Why = fmt.Sprintf("Token laut Birdeye älter als %s", maxAge)
		}
	}
	a.Source = "Birdeye"
	return a, nil
}

// devBalance sums the creator's raw balance of mint.
func devBalance(ctx context.Context, dev, mint string) (float64, error) {
	var r struct {
		Value []struct {
			Account struct {
				Data struct {
					Parsed struct {
						Info struct{ TokenAmount struct{ Amount string } }
					}
				}
			}
		}
	}
	err := rpcCall(ctx, "getTokenAccountsByOwner", []any{dev, map[string]string{"mint": mint}, map[string]string{"encoding": "jsonParsed", "commitment": "confirmed"}}, &r)
	if err != nil {
		return 0, err
	}
	sum := 0.0
	for _, v := range r.Value {
		f, _ := strconv.ParseFloat(v.Account.Data.Parsed.Info.TokenAmount.Amount, 64)
		sum += f
	}
	return sum, nil
}

// score: 0..100 from the distance to each limit. Deterministic, no AI.
//
//	liquidity 25 · top-10 25 · dev share 15 · buy pressure 20 · activity 15
func score(p Pool, a Audit, c Config) int {
	part := func(x float64) float64 { return math.Max(0, math.Min(1, x)) }
	s := 25 * part(math.Log(p.Liquidity/c.MinLiquidity)/math.Log(5))
	s += 25 * part((c.MaxTop10Pct-a.Top10)/c.MaxTop10Pct)
	if a.HasDev {
		s += 15 * part((c.MaxDevPct-a.DevPc)/c.MaxDevPct)
	} else {
		s += 7.5 // unknown: neutral
	}
	if p.SellsH1 > 0 {
		s += 20 * part(float64(p.BuysH1)/float64(p.SellsH1)-1)
	} else if p.BuysH1 > 0 {
		s += 20
	}
	if p.Liquidity > 0 {
		s += 15 * part(p.VolumeH1/p.Liquidity)
	}
	return int(math.Round(s))
}

// audit runs the expensive checks for one candidate.
func (c Config) audit(ctx context.Context, p Pool, now time.Time) Audit {
	sub, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var a Audit
	var err error
	if c.Birdeye != "" {
		a, err = birdeyeAudit(sub, p.Mint, c.maxAge())
		if err == nil && a.Dev != "" {
			a.DevBase, err = devBalance(sub, a.Dev, p.Mint)
			if err != nil {
				err = fmt.Errorf("Dev-Bestand nicht lesbar: %w", err)
			}
		}
	} else {
		a.Source = "Solana-RPC"
		a.TokenAgeOK = true // only the pool age is known
		a.Top10, err = rpcTop10(sub, p)
	}
	a.At = now
	if err != nil {
		a.Why, a.Err = err.Error(), true
		return a
	}
	if a.Why != "" { // token too old
		return a
	}
	a.Score = score(p, a, c)
	switch {
	case a.Top10 > c.MaxTop10Pct:
		a.Why = fmt.Sprintf("Top-10-Wallets %.1f %% > %.0f %%", a.Top10, c.MaxTop10Pct)
	case a.HasDev && a.DevPc > c.MaxDevPct:
		a.Why = fmt.Sprintf("Dev-Anteil %.1f %% > %.0f %%", a.DevPc, c.MaxDevPct)
	default:
		a.Good = true
		a.Why = fmt.Sprintf("%s: Top 10 %.1f %%", a.Source, a.Top10)
		if a.HasDev {
			a.Why += fmt.Sprintf(" · Dev %.2f %%", a.DevPc)
		}
	}
	return a
}

// monitor checks whether the creator sold or moved tokens since entry.
// Without a known creator there is nothing to watch: that is not a fault.
func monitor(ctx context.Context, p *Position, c Config) {
	if p.Dev == "" {
		p.MonitorOK, p.MonitorNote = true, "kein Creator bekannt"
		return
	}
	bal, err := devBalance(ctx, p.Dev, p.Mint)
	if err != nil {
		p.MonitorFails++
		p.MonitorOK = p.MonitorFails < 3
		p.MonitorNote = "RPC-Fehler"
		return
	}
	p.MonitorFails, p.MonitorOK = 0, true
	p.MonitorNote = "Letzter Check OK"
	if p.DevBase > 0 && bal < p.DevBase*(1-c.DevSellExitPct/100) && p.DevSignal == "" {
		p.DevSignal = fmt.Sprintf("Dev-Bestand −%.0f %%", 100*(1-bal/p.DevBase))
	}
}
