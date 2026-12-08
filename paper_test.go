package main

import (
	"math"
	"testing"
	"time"
)

func testConfig() Config {
	c := defaultConfig()
	c.sanitize()
	sim = simParams{c.SlippagePct / 100, c.FeePct / 100, c.FeeFixedUSD, false}
	return c
}

func buyTest(t *testing.T, b *Book, id string, now time.Time, c Config) {
	t.Helper()
	r := Result{Pool: Pool{Name: "Paper", Mint: id, Address: id}, Score: 84}
	why, ok := b.buy(r, Audit{Dev: "dev", DevBase: 1000, Good: true}, Quote{1, 50000, now}, now, c)
	if !ok {
		t.Fatal(why)
	}
}

func TestLadderTrailsAfterFirstSale(t *testing.T) {
	c := testConfig()
	now := time.Now().UTC()
	b := newBook(100)
	b.lossGuard(now, c)
	buyTest(t, &b, "mint", now, c)
	if math.Abs(b.Cash-96) > 1e-9 {
		t.Fatal(b.Cash)
	}
	entry := b.Positions[0].Entry
	q := now.Add(time.Second)
	b.update(0, Quote{2.10, 50000, q}, q, c)
	p := b.Positions[0]
	// Half sold at +100 %, rest trails 30 % below the peak (above entry).
	if p.Stage != 1 || len(b.Fills) != 2 || math.Abs(p.Stop-2.10*.7) > 1e-9 || p.Stop < entry {
		t.Fatal(p)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{3.20, 50000, q}, q, c)
	if b.Positions[0].Stage != 2 || len(b.Fills) != 3 || b.Positions[0].Stop < 2.23 {
		t.Fatal(b.Positions[0])
	}
	q = q.Add(time.Second)
	b.update(0, Quote{2, 50000, q}, q, c)
	if len(b.Positions) != 0 || !b.Stopped["mint"] || b.Wins != 1 || b.Realized <= 0 {
		t.Fatal(b)
	}
}

func TestStopLoss(t *testing.T) {
	c := testConfig()
	now := time.Now().UTC()
	b := newBook(100)
	b.lossGuard(now, c)
	buyTest(t, &b, "mint", now, c)
	q := now.Add(time.Second)
	b.update(0, Quote{0.7, 50000, q}, q, c)
	if len(b.Positions) != 0 || b.Losses != 1 || !b.Stopped["mint"] {
		t.Fatal(b)
	}
	if _, ok := b.buy(Result{Pool: Pool{Mint: "mint"}, Score: 90}, Audit{Good: true}, Quote{1, 50000, q}, q, c); ok {
		t.Fatal("re-entry after stop")
	}
}

func TestDevExitWaitsForLiquidity(t *testing.T) {
	c := testConfig()
	now := time.Now().UTC()
	b := newBook(100)
	b.lossGuard(now, c)
	buyTest(t, &b, "mint", now, c)
	b.Positions[0].DevSignal = "Dev-Bestand −50 %"
	q := now.Add(time.Second)
	if b.update(0, Quote{0.1, 0, q}, q, c) || len(b.Fills) != 1 {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{0.5, 40, q}, q, c) // insufficient reserve
	if len(b.Positions) != 1 || !b.Positions[0].PendingStop {
		t.Fatal(b)
	}
	q = q.Add(time.Second)
	b.update(0, Quote{0.9, 50000, q}, q, c)
	if len(b.Positions) != 0 || math.Abs(b.Fills[1].Price-.9*(1-sim.slip)) > 1e-12 || !b.Stopped["mint"] {
		t.Fatal(b)
	}
}

func TestLiquidityPullExits(t *testing.T) {
	c := testConfig()
	now := time.Now().UTC()
	b := newBook(100)
	b.lossGuard(now, c)
	buyTest(t, &b, "mint", now, c)
	q := now.Add(time.Second)
	b.update(0, Quote{0.95, 20000, q}, q, c) // 60 % of the liquidity gone
	if len(b.Positions) != 0 || b.Fills[1].Reason == "" {
		t.Fatal(b)
	}
}

func TestTimeStop(t *testing.T) {
	c := testConfig()
	now := time.Now().UTC()
	b := newBook(100)
	b.lossGuard(now, c)
	buyTest(t, &b, "mint", now, c)
	b.Positions[0].Opened = now.Add(-7 * time.Hour)
	q := now.Add(time.Second)
	b.update(0, Quote{1.1, 50000, q}, q, c)
	if len(b.Positions) != 0 {
		t.Fatal("no time stop")
	}
}

func TestDailyLatchAndRate(t *testing.T) {
	c := testConfig()
	now := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	b := newBook(100)
	b.lossGuard(now, c)
	for _, i := range []string{"a", "b", "c"} {
		buyTest(t, &b, i, now, c)
	}
	if _, ok := b.buy(Result{Pool: Pool{Mint: "d"}, Score: 91}, Audit{Good: true}, Quote{1, 50000, now}, now, c); ok {
		t.Fatal("hourly limit")
	}
	b.Cash = 30
	b.lossGuard(now, c)
	if !b.Halt {
		t.Fatal("no halt")
	}
	b.Cash = 96
	b.lossGuard(now, c)
	if !b.Halt {
		t.Fatal("daily halt not sticky")
	}
	b.lossGuard(now.Add(24*time.Hour), c)
	if b.Halt {
		t.Fatal("not reset")
	}
}

func TestPriceImpact(t *testing.T) {
	testConfig()
	sim.impact = true
	defer func() { sim.impact = false }()
	small, big := buyPrice(1, 4, 50000), buyPrice(1, 5000, 50000)
	if small >= big || math.Abs(big-(1+.03+.2)) > 1e-9 {
		t.Fatal(small, big)
	}
}
