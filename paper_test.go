package main

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func buyTest(t *testing.T, b *Book, id string, now time.Time) {
	t.Helper()
	r := Result{Pool: Pool{Name: "Paper", Mint: id, Address: id}, Score: 84}
	why, ok := b.buy(r, Audit{Dev: "dev", Good: true}, "anchor", Quote{1, 50000, now}, now)
	if !ok {
		t.Fatal(why)
	}
}
func TestLadder(t *testing.T) {
	now := time.Now().UTC()
	b := newBook()
	b.lossGuard(now)
	buyTest(t, &b, "mint", now)
	if math.Abs(b.Cash-96) > 1e-9 {
		t.Fatal(b.Cash)
	}
	initial := b.Positions[0].Stop
	q := now.Add(time.Second)
	b.update(0, Quote{2.10, 50000, q}, q)
	if b.Positions[0].Stage != 1 || len(b.Fills) != 2 || b.Positions[0].Stop != initial {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{3.20, 50000, q}, q)
	if b.Positions[0].Stage != 2 || len(b.Fills) != 3 || b.Positions[0].Stop < 2.23 {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{2, 50000, q}, q)
	if len(b.Positions) != 0 || !b.Stopped["mint"] || b.Wins != 1 {
		t.Fatal(b)
	}
}
func TestDevExitWaitsAndStopSticks(t *testing.T) {
	now := time.Now().UTC()
	b := newBook()
	b.lossGuard(now)
	buyTest(t, &b, "mint", now)
	b.Positions[0].DevSignal = "devSig"
	q := now.Add(time.Second)
	if b.update(0, Quote{0.1, 0, q}, q) || len(b.Fills) != 1 {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{0.5, 40, q}, q) // insufficient reserve
	if len(b.Positions) != 1 || !b.Positions[0].PendingStop {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{0.9, 50000, q}, q)
	if len(b.Positions) != 0 || b.Fills[1].Price != .9*(1-slip) || !b.Stopped["mint"] {
		t.Fatal(b)
	}
}
func TestDailyLatchAndRate(t *testing.T) {
	now := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	b := newBook()
	b.lossGuard(now)
	for _, i := range []string{"a", "b", "c"} {
		buyTest(t, &b, i, now)
	}
	if _, ok := b.buy(Result{Pool: Pool{Mint: "d"}, Score: 91}, Audit{Good: true}, "a", Quote{1, 50000, now}, now); ok {
		t.Fatal("hourly limit")
	}
	b.Cash = 30
	b.lossGuard(now)
	if !b.Halt {
		t.Fatal("no halt")
	}
	b.Cash = 96
	b.lossGuard(now)
	if !b.Halt {
		t.Fatal("daily halt not sticky")
	}
	b.lossGuard(now.Add(24 * time.Hour))
	if b.Halt {
		t.Fatal("not reset")
	}
}
func TestDirectDevTransferOnly(t *testing.T) {
	var tx Tx
	s := `{"transaction":{"message":{"accountKeys":[{"pubkey":"from"},{"pubkey":"to"}],"instructions":[{"program":"spl-token","parsed":{"type":"transferChecked","info":{"source":"from","destination":"to","mint":"m"}}}]}},"meta":{"err":null,"preTokenBalances":[{"accountIndex":0,"owner":"dev","mint":"m"}],"postTokenBalances":[{"accountIndex":1,"owner":"cex","mint":"m"}]}}`
	if err := json.Unmarshal([]byte(s), &tx); err != nil {
		t.Fatal(err)
	}
	c := map[string]bool{"cex": true}
	if !directTransfer(tx, "dev", "m", c) || directTransfer(tx, "other", "m", c) || directTransfer(tx, "dev", "x", c) || directTransfer(tx, "dev", "m", nil) {
		t.Fatal(tx)
	}
}
