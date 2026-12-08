package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func goodPool(now time.Time) Pool {
	return Pool{Name: "x", Address: "pool", Mint: "mint", Created: now.Add(-30 * time.Minute),
		HasLiquidity: true, Liquidity: 30000, HasPrice: true, Price: 0.001,
		MintStatus: "Widerrufen", FreezeStatus: "Widerrufen", VolumeH1: 20000, BuysH1: 120, SellsH1: 80}
}

func TestStrict(t *testing.T) {
	c := testConfig()
	now := time.Now()
	good := goodPool(now)
	r := examine(good, now, c)
	if !r.Ready || len(r.Gates) != 7 {
		t.Fatal(r)
	}
	bad := good
	bad.MintStatus = "Aktiv"
	if r = examine(bad, now, c); r.Rule != "4" || r.Ready {
		t.Fatal(r)
	}
	bad = good
	bad.FreezeStatus = "Aktiv"
	if r = examine(bad, now, c); r.Rule != "6" {
		t.Fatal(r)
	}
	bad = good
	bad.Risky = []string{"permanentDelegate"}
	if r = examine(bad, now, c); r.Rule != "6" {
		t.Fatal(r)
	}
	bad = good
	bad.SellsH1 = 200
	if r = examine(bad, now, c); r.Rule != "5" {
		t.Fatal(r)
	}
	bad = good
	bad.Created = now.Add(-time.Minute)
	if r = examine(bad, now, c); r.Rule != "2" {
		t.Fatal(r)
	}
	bad = good
	bad.Created = time.Time{}
	if r = examine(bad, now, c); r.Rule != "2" || r.Ready {
		t.Fatal(r)
	}
	bad = good
	bad.Liquidity = 19999
	if r = examine(bad, now, c); r.Rule != "1" {
		t.Fatal(r)
	}
	c.Birdeye = "key"
	if r = examine(good, now, c); !r.Ready || r.Gates[1].Status != "Offen" {
		t.Fatal(r)
	}
}

func TestMint(t *testing.T) {
	o := tokenProgram
	if mintStatus(o, "mint", json.RawMessage("null"), true) != "Widerrufen" {
		t.Fatal("explicit null")
	}
	if mintStatus(o, "mint", nil, false) != "Unbekannt" {
		t.Fatal("missing field")
	}
	if mintStatus(o, "mint", json.RawMessage(`"So11111111111111111111111111111111111111112"`), true) != "Aktiv" {
		t.Fatal("authority")
	}
}

func TestRiskyExtensions(t *testing.T) {
	raw := json.RawMessage(`[{"extension":"metadataPointer"},{"extension":"transferFeeConfig","state":{"newerTransferFee":{"transferFeeBasisPoints":0},"olderTransferFee":{"transferFeeBasisPoints":0}}},{"extension":"permanentDelegate"}]`)
	if got := riskyExtensions(raw); len(got) != 1 || got[0] != "permanentDelegate" {
		t.Fatal(got)
	}
	raw = json.RawMessage(`[{"extension":"transferFeeConfig","state":{"newerTransferFee":{"transferFeeBasisPoints":500}}}]`)
	if got := riskyExtensions(raw); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestTop10SkipsPoolVault(t *testing.T) {
	p := Pool{Address: "POOL", Supply: 1000, Decimals: 0, HasPrice: true, Price: 1, Liquidity: 800}
	accs := []struct{ Address, Amount string }{{"vault", "400"}, {"a", "100"}, {"b", "50"}, {"c", "10"}}
	if got := top10Share(accs, map[string]string{"vault": "POOL"}, p); got != 16 {
		t.Fatal(got)
	}
	// Unknown owner: the account matching the pool reserve is skipped once.
	if got := top10Share(accs, map[string]string{}, p); got != 16 {
		t.Fatal(got)
	}
}

func TestScore(t *testing.T) {
	c := testConfig()
	p := goodPool(time.Now())
	weak := score(p, Audit{Top10: 34}, c)
	p.Liquidity, p.BuysH1, p.SellsH1, p.VolumeH1 = 100000, 200, 100, 100000
	strong := score(p, Audit{Top10: 10, HasDev: true, DevPc: 0.5}, c)
	if weak >= strong || strong < 80 || strong > 100 {
		t.Fatal(weak, strong)
	}
}

func TestGeckoInvertedPool(t *testing.T) {
	raw := `{"data":[{"attributes":{"address":"7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU","name":"SOL / MEME","pool_created_at":"2026-12-08T10:00:00Z","reserve_in_usd":"50000","base_token_price_usd":"140","quote_token_price_usd":"0.002","volume_usd":{"h1":"9000"},"price_change_percentage":{"h1":"-12.5"},"transactions":{"h1":{"buys":10,"sells":40}}},"relationships":{"base_token":{"data":{"id":"solana_So11111111111111111111111111111111111111112"}},"quote_token":{"data":{"id":"solana_9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"}},"dex":{"data":{"id":"raydium"}}}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(raw)) }))
	defer srv.Close()
	pools, err := getPoolURL(context.Background(), srv.URL)
	if err != nil || len(pools) != 1 {
		t.Fatal(pools, err)
	}
	p := pools[0]
	if p.Mint != "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin" || p.Price != 0.002 || p.BuysH1 != 40 || p.SellsH1 != 10 || p.VolumeH1 != 9000 || p.Dex != "raydium" {
		t.Fatal(p)
	}
}

func TestConfigCreatedAndMerged(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, settingsFile)
	if err := os.WriteFile(path, []byte("\uFEFF{\"min_score\": 75, \"stop_loss_prozent\": 500}"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig(d)
	if err != nil || c.MinScore != 75 || c.StopPct != 95 || c.MaxOpen != 6 {
		t.Fatal(c, err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "max_offene_positionen") {
		t.Fatal(string(b))
	}
}

func TestJournal(t *testing.T) {
	c := testConfig()
	p := []Pool{{Name: "<b>external</b>", Address: "a"}}
	now := time.Now().UTC()
	s := derive(Scan{Book: newBook(100)}, p, now, 0, 1, "online", c)
	s.record()
	s = derive(s, p, now, 0, 1, "online", c)
	s.record()
	if len(s.Log) != 1 {
		t.Fatal(s)
	}
	d := t.TempDir()
	if err := publish(d, s); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(filepath.Join(d, "Dashboard.html")); e != nil || !strings.Contains(string(b), "&lt;b&gt;external") {
		t.Fatal(e)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "journal.json")); strings.Contains(string(b), "birdeye") {
		t.Fatal("settings leaked into journal")
	}
}
