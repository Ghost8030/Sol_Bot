package main

import (
	"fmt"
	"math"
	"time"
)

// simParams are the simulated costs; loadConfig sets them every scan.
type simParams struct {
	slip, fee, fixed float64
	impact           bool
}

var sim = simParams{slip: .03, fee: .001, fixed: .01, impact: true}

type Position struct {
	Name, Pool, Mint, Dev, DevSignal, MonitorNote, Note string
	Opened, MarkAt                                      time.Time
	Entry, Stop, Peak, Left, Original, Mark, PNL        float64
	EntryLiq, Liq, DevBase                              float64
	Stage, Score, MonitorFails                          int
	MonitorOK, PendingStop, Manual                      bool
}

// Change is the unrealised move of the last observed price vs. the entry fill.
func (p Position) Change() float64 {
	if p.Entry <= 0 {
		return 0
	}
	return 100 * (p.Mark/p.Entry - 1)
}

type Fill struct {
	Time                       time.Time
	Mint, Name, Side, Reason   string
	Price, Qty, Net, PNL, Stop float64
	Score                      int
}
type Report struct {
	At                   time.Time
	Equity               float64
	Trades, Wins, Losses int
	Top                  []string
}

// Point is one sample of the equity curve shown in the dashboard.
type Point struct {
	At     time.Time
	Equity float64
}

type Book struct {
	Version                          int
	Start                            float64
	Cash, DayStart, Equity, Realized float64
	Day, ReportKey                   string
	Halt                             bool
	Positions                        []Position
	Fills                            []Fill
	Stopped                          map[string]bool
	Reports                          []Report
	Wins, Losses                     int
	Curve                            []Point
}

// sample appends the current equity to the curve, thinning old samples so
// the history stays below ~1500 points however long the bot runs.
func (b *Book) sample(now time.Time) {
	b.Curve = append(b.Curve, Point{now, b.Equity})
	if len(b.Curve) > 1500 {
		thin := make([]Point, 0, 1000)
		for i, p := range b.Curve[:1000] {
			if i%2 == 0 {
				thin = append(thin, p)
			}
		}
		b.Curve = append(thin, b.Curve[1000:]...)
	}
}

const bookVersion = 3

func newBook(start float64) Book {
	return Book{Version: bookVersion, Start: start, Cash: start, Equity: start, DayStart: start, Stopped: map[string]bool{}}
}

type Quote struct {
	Price, Liquidity float64
	At               time.Time
}

func (q Quote) fresh(t time.Time) bool {
	return !q.At.IsZero() && !q.At.After(t) && t.Sub(q.At) <= 2*time.Minute && q.Price > 0 && q.Liquidity > 0
}

// impact approximates constant-product price impact: trade size relative to
// one side of the pool (half the reported liquidity).
func impact(usd, liq float64) float64 {
	if !sim.impact || liq <= 0 {
		return 0
	}
	return math.Min(.5, usd/(liq/2))
}

func buyPrice(p, usd, liq float64) float64 { return p * (1 + sim.slip + impact(usd, liq)) }
func sellPrice(qty, p, liq float64) float64 {
	return math.Max(0, p*(1-sim.slip-impact(qty*p, liq)))
}
func proceeds(qty, p, liq float64) float64 {
	return math.Max(0, qty*sellPrice(qty, p, liq)*(1-sim.fee)-sim.fixed)
}

func (b *Book) mark() {
	b.Equity = b.Cash
	for _, p := range b.Positions {
		b.Equity += proceeds(p.Left, p.Mark, p.Liq)
	}
}

func (b *Book) lossGuard(now time.Time, c Config) {
	b.mark()
	if day := now.UTC().Format("2006-01-02"); day != b.Day {
		b.Day, b.DayStart, b.Halt = day, b.Equity, false
	}
	if b.Equity <= b.DayStart*(1-c.DailyLossPct/100) {
		b.Halt = true
	}
}

func (b *Book) buy(r Result, a Audit, q Quote, now time.Time, c Config) (string, bool) {
	if b.Halt {
		return "Tagesstopp bis 00:00 UTC", false
	}
	if !a.Good || r.Score < c.MinScore || !q.fresh(now) || q.Liquidity < c.MinLiquidity {
		return "Pflichtprüfung, Score oder frischer Kurs fehlt", false
	}
	if b.Stopped[r.Pool.Mint] {
		return "Kein Wiedereinstieg in diesen Token", false
	}
	if len(b.Positions) >= c.MaxOpen {
		return fmt.Sprintf("%d offene Positionen (Maximum)", c.MaxOpen), false
	}
	for _, p := range b.Positions {
		if p.Mint == r.Pool.Mint {
			return "Kein Nachkauf", false
		}
		if !p.MonitorOK || now.Sub(p.MarkAt) > 3*time.Minute {
			return "Sicherheits-Pause: offener Trade ohne frischen Kurs oder Monitor", false
		}
	}
	n := 0
	for i := len(b.Fills) - 1; i >= 0; i-- {
		f := b.Fills[i]
		if f.Time.Before(now.Add(-time.Hour)) {
			break
		}
		if f.Side == "Kauf" {
			n++
		}
	}
	if n >= c.MaxPerHour {
		return fmt.Sprintf("%d Einstiege pro Stunde erreicht", c.MaxPerHour), false
	}
	size := b.Equity * c.PositionPct / 100
	if size <= sim.fixed || size > b.Cash {
		return "Zu wenig freies virtuelles Cash", false
	}
	p := buyPrice(q.Price, size, q.Liquidity)
	qty := (size - sim.fixed) / (p * (1 + sim.fee))
	l := Position{Name: r.Pool.Name, Pool: r.Pool.Address, Mint: r.Pool.Mint, Dev: a.Dev, DevBase: a.DevBase,
		Opened: now, MarkAt: q.At, Entry: p, Stop: p * (1 - c.StopPct/100), Peak: q.Price, Left: qty, Original: qty,
		Mark: q.Price, EntryLiq: q.Liquidity, Liq: q.Liquidity, Score: r.Score, MonitorOK: true, MonitorNote: "startet"}
	b.Cash -= size
	b.Positions = append(b.Positions, l)
	b.Fills = append(b.Fills, Fill{now, l.Mint, l.Name, "Kauf", fmt.Sprintf("Pflichtregeln bestanden · Score %d · %s", r.Score, a.Why), p, qty, -size, 0, l.Stop, r.Score})
	b.lossGuard(now, c)
	return "", true
}

func (b *Book) sell(p *Position, qty float64, q Quote, reason string, now time.Time) {
	qty = math.Min(p.Left, qty)
	if qty <= 0 {
		return
	}
	net := proceeds(qty, q.Price, q.Liquidity)
	// Entry fees and fixed cost allocated pro rata to each sold unit.
	cost := qty*p.Entry*(1+sim.fee) + sim.fixed*qty/p.Original
	pnl := net - cost
	p.Left -= qty
	p.PNL += pnl
	b.Cash += net
	b.Realized += pnl
	b.Fills = append(b.Fills, Fill{now, p.Mint, p.Name, "Verkauf", reason, sellPrice(qty, q.Price, q.Liquidity), qty, net, pnl, p.Stop, 0})
}

// update applies a new observed quote to position i and runs the exit
// rules. It reports whether the position was closed.
func (b *Book) update(i int, q Quote, now time.Time, c Config) bool {
	p := &b.Positions[i]
	if !q.fresh(now) || !q.At.After(p.MarkAt) {
		return false
	}
	p.Mark, p.MarkAt, p.Liq = q.Price, q.At, q.Liquidity
	if q.Price > p.Peak {
		p.Peak = q.Price
	}
	if q.Price <= p.Stop {
		p.PendingStop = true
	}
	// No paper fill if the pool lacks observable liquidity for this sell.
	if q.Liquidity < math.Max(c.MinExitLiqUSD, p.Left*q.Price*10) {
		p.Note = "Verkauf wartet: zu wenig Liquidität"
		return false
	}
	p.Note = ""
	liqDrop := c.LiqExitPct > 0 && p.EntryLiq > 0 && q.Liquidity < p.EntryLiq*(1-c.LiqExitPct/100)
	timeUp := c.MaxHoldHours > 0 && p.Stage == 0 && now.Sub(p.Opened).Hours() >= c.MaxHoldHours
	switch {
	case p.Manual:
		b.sell(p, p.Left, q, "Manuell im Dashboard geschlossen", now)
	case p.DevSignal != "":
		b.sell(p, p.Left, q, "Dev-Signal · "+p.DevSignal, now)
	case p.PendingStop:
		reason := fmt.Sprintf("Stop −%.0f %% am beobachteten Kurs", c.StopPct)
		if p.Stage > 0 {
			reason = "Trailing-Stop am beobachteten Kurs"
		}
		b.sell(p, p.Left, q, reason, now)
	case liqDrop:
		b.sell(p, p.Left, q, fmt.Sprintf("Liquidität −%.0f %% seit Einstieg (Rug-Schutz)", 100*(1-q.Liquidity/p.EntryLiq)), now)
	case timeUp:
		b.sell(p, p.Left, q, fmt.Sprintf("Zeitstopp: %.0f h ohne Teilverkauf", c.MaxHoldHours), now)
	default:
		if p.Stage == 0 && q.Price >= p.Entry*(1+c.TP1GainPct/100) {
			b.sell(p, p.Original*c.TP1SellPct/100, q, fmt.Sprintf("Teilverkauf +%.0f %%", c.TP1GainPct), now)
			p.Stage = 1
			if c.BreakEven {
				p.Stop = math.Max(p.Stop, p.Entry)
			}
		}
		if p.Stage == 1 && q.Price >= p.Entry*(1+c.TP2GainPct/100) {
			b.sell(p, p.Original*c.TP2SellPct/100, q, fmt.Sprintf("Teilverkauf +%.0f %%", c.TP2GainPct), now)
			p.Stage = 2
		}
		if p.Stage >= 1 {
			p.Stop = math.Max(p.Stop, p.Peak*(1-c.TrailPct/100))
		}
	}
	if p.Left <= p.Original*1e-9 {
		if p.PNL > 0 {
			b.Wins++
		} else if p.PNL < 0 {
			b.Losses++
		}
		if p.PNL <= 0 || !c.ReentryAfterWin {
			b.Stopped[p.Mint] = true
		}
		b.Positions = append(b.Positions[:i], b.Positions[i+1:]...)
		return true
	}
	return false
}
