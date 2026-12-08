package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	satomic "sync/atomic"
	"testing"
	"time"
)

const (
	tMint = "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	tPool = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
	tRug  = "HZ1JovNiVvGrGNiiYvEozEVgZ58xaU3RKwX8eACQBCt3"
)

// mockMarket serves GeckoTerminal and Solana RPC from memory.
func mockMarket(t *testing.T, price *satomic.Value) *httptest.Server {
	pool := func(addr, mint string, p float64) string {
		return fmt.Sprintf(`{"attributes":{"address":%q,"name":"MEME / SOL","pool_created_at":%q,"reserve_in_usd":"60000","base_token_price_usd":"%g","volume_usd":{"h1":"80000"},"price_change_percentage":{"h1":"40"},"transactions":{"h1":{"buys":300,"sells":150}}},"relationships":{"base_token":{"data":{"id":"solana_%s"}},"quote_token":{"data":{"id":"solana_So11111111111111111111111111111111111111112"}},"dex":{"data":{"id":"raydium"}}}}`,
			addr, time.Now().Add(-40*time.Minute).UTC().Format(time.RFC3339), p, mint)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := price.Load().(float64)
		switch {
		case strings.Contains(r.URL.Path, "new_pools"):
			if r.URL.Query().Get("page") != "1" {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			fmt.Fprintf(w, `{"data":[%s,%s]}`, pool(tPool, tMint, p), pool(tRug, tRug, p))
		case strings.Contains(r.URL.Path, "multi"):
			fmt.Fprintf(w, `{"data":[%s]}`, pool(tPool, tMint, p))
		default: // JSON-RPC
			b, _ := io.ReadAll(r.Body)
			var req struct {
				Method string
				Params []json.RawMessage
			}
			_ = json.Unmarshal(b, &req)
			switch req.Method {
			case "getMultipleAccounts":
				if strings.Contains(string(req.Params[0]), tMint) {
					// tMint is clean; tRug keeps its mint authority.
					fmt.Fprintf(w, `{"result":{"context":{"slot":42},"value":[
{"owner":%q,"data":{"parsed":{"type":"mint","info":{"mintAuthority":null,"freezeAuthority":null,"supply":"1000000000000","decimals":6}}}},
{"owner":%q,"data":{"parsed":{"type":"mint","info":{"mintAuthority":%q,"freezeAuthority":null,"supply":"1000","decimals":0}}}}]}}`, tokenProgram, tokenProgram, tRug)
					return
				}
				fmt.Fprint(w, `{"result":{"value":[{"data":{"parsed":{"info":{"owner":"5Q544fKrFoe6tsEbD7S8EmxGTJYAKtTVhAW5Q5pge4j1"}}}},{"data":{"parsed":{"info":{"owner":"w1"}}}},{"data":{"parsed":{"info":{"owner":"w2"}}}}]}}`)
			case "getTokenLargestAccounts":
				fmt.Fprint(w, `{"result":{"value":[{"address":"v","amount":"500000000000"},{"address":"a","amount":"80000000000"},{"address":"b","amount":"40000000000"}]}}`)
			default:
				fmt.Fprint(w, `{"error":{"code":-32601,"message":"unknown"}}`)
			}
		}
	}))
}

func TestEndToEndPaperTrade(t *testing.T) {
	var price satomic.Value
	price.Store(0.0001)
	srv := mockMarket(t, &price)
	defer srv.Close()
	oldG, oldM := gecko, geckoMulti
	gecko, geckoMulti = srv.URL+"/new_pools?page=", srv.URL+"/multi/"
	defer func() { gecko, geckoMulti, rpc = oldG, oldM, defaultRPC }()
	t.Setenv("BIRDEYE_API_KEY", "")
	dir := t.TempDir()
	settings := fmt.Sprintf(`{"solana_rpc_url": %q}`, srv.URL+"/rpc")
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), dir, true, true); err != nil {
		t.Fatal(err)
	}
	var s Scan
	b, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Book.Positions) != 1 || s.Book.Positions[0].Mint != tMint {
		t.Fatalf("no paper entry: %+v", s.Results)
	}
	for _, r := range s.Results {
		if r.Pool.Mint == tRug && r.Rule != "4" {
			t.Fatalf("token with mint authority not blocked: %+v", r)
		}
	}
	// Price doubles: the next scan books the first partial sale.
	price.Store(0.00021)
	time.Sleep(1100 * time.Millisecond)
	if err := run(context.Background(), dir, true, true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "journal.json"))
	s = Scan{}
	_ = json.Unmarshal(b, &s)
	if len(s.Book.Fills) != 2 || s.Book.Positions[0].Stage != 1 || s.Book.Realized <= 0 {
		t.Fatalf("no partial sale: %+v", s.Book)
	}
	for _, f := range []string{"Dashboard.html", "Paper-Trades.csv", "Pruefjournal.csv"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
}
