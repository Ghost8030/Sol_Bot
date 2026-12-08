package main

import (
	"fmt"
	"math"
	"time"
)

const slip = .03
const fee = .001
const fixed = .01

type Position struct {
	Name, Pool, Mint, Dev, Cursor, DevSignal     string
	Opened, MarkAt                               time.Time
	Entry, Stop, Peak, Left, Original, Mark, PNL float64
	Stage                                        int
	MonitorOK, PendingStop                       bool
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
type Book struct {
	Version                          int
	Cash, DayStart, Equity, Realized float64
	Day, ReportKey                   string
	Halt                             bool
	Positions                        []Position
	Fills                            []Fill
	Stopped                          map[string]bool
	Reports                          []Report
	Wins, Losses                     int
}

func newBook() Book {
	return Book{Version: 1, Cash: 100, Equity: 100, DayStart: 100, Stopped: map[string]bool{}}
}

type Quote struct {
	Price, Liquidity float64
	At               time.Time
}

func (q Quote) fresh(t time.Time) bool {
	return !q.At.IsZero() && !q.At.After(t) && t.Sub(q.At) <= 2*time.Minute && q.Price > 0 && q.Liquidity > 0
}
func buyPrice(p float64) float64      { return p * (1 + slip) }
func proceeds(qty, p float64) float64 { return math.Max(0, qty*p*(1-slip)*(1-fee)-fixed) }
func (b *Book) mark() {
	b.Equity = b.Cash
	for _, p := range b.Positions {
		b.Equity += proceeds(p.Left, p.Mark)
	}
}
func (b *Book) lossGuard(now time.Time) {
	b.mark()
	if day := now.UTC().Format("2006-01-02"); day != b.Day {
		b.Day, b.DayStart, b.Halt = day, b.Equity, false
	}
	if b.Equity <= b.DayStart*.9 {
		b.Halt = true
	}
}
func (b *Book) buy(r Result, a Audit, cursor string, q Quote, now time.Time) (string, bool) {
	if b.Halt {
		return "Tagesstopp bis 00:00 UTC", false
	}
	if !a.Good || r.Score < 80 || cursor == "" || !q.fresh(now) || q.Liquidity < 20_000 {
		return "Pflichtprüfung, Monitor, Score oder frischer Kurs fehlt", false
	}
	if b.Stopped[r.Pool.Mint] {
		return "Nach Stop kein Wiedereinstieg", false
	}
	if len(b.Positions) >= 6 {
		return "Sechs offene Positionen", false
	}
	for _, p := range b.Positions {
		if p.Mint == r.Pool.Mint {
			return "Kein Nachkauf", false
		}
		if !p.MonitorOK || now.Sub(p.MarkAt) > 2*time.Minute {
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
	if n >= 3 {
		return "Drei Einstiege pro Stunde", false
	}
	size := b.Equity * .04
	if size <= fixed || size > b.Cash {
		return "Zu wenig freies virtuelles Cash", false
	}
	p := buyPrice(q.Price)
	qty := (size - fixed) / (p * (1 + fee))
	l := Position{Name: r.Pool.Name, Pool: r.Pool.Address, Mint: r.Pool.Mint, Dev: a.Dev, Cursor: cursor, Opened: now, MarkAt: q.At, Entry: p, Stop: p * .75, Peak: q.Price, Left: qty, Original: qty, Mark: q.Price, MonitorOK: true}
	b.Cash -= size
	b.Positions = append(b.Positions, l)
	b.Fills = append(b.Fills, Fill{now, l.Mint, l.Name, "Kauf", fmt.Sprintf("Pflichtregeln bestanden · Score %d", r.Score), p, qty, -size, 0, l.Stop, r.Score})
	b.lossGuard(now)
	return "", true
}
func (b *Book) sell(p *Position, qty float64, q Quote, reason string, now time.Time) {
	qty = math.Min(p.Left, qty)
	if qty <= 0 {
		return
	}
	net := proceeds(qty, q.Price)
	// Entry fees and fixed cost allocated pro rata to each sold unit.
	cost := qty*p.Entry*(1+fee) + fixed*qty/p.Original
	pnl := net - cost
	p.Left -= qty
	p.PNL += pnl
	b.Cash += net
	b.Realized += pnl
	b.Fills = append(b.Fills, Fill{now, p.Mint, p.Name, "Verkauf", reason, q.Price * (1 - slip), qty, net, pnl, p.Stop, 0})
}
func (b *Book) update(i int, q Quote, now time.Time) bool {
	p := &b.Positions[i]
	if !q.fresh(now) || !q.At.After(p.MarkAt) {
		return false
	}
	p.Mark, p.MarkAt = q.Price, q.At
	if q.Price <= p.Stop {
		p.PendingStop = true
	}
	// No paper fill if the pool lacks observable liquidity for this sell.
	if q.Liquidity < math.Max(500, p.Left*q.Price*10) {
		return false
	}
	switch {
	case p.DevSignal != "":
		if p.PendingStop {
			b.Stopped[p.Mint] = true
		}
		b.sell(p, p.Left, q, "Dev-Transfer zur erfassten Börse · "+p.DevSignal, now)
	case p.PendingStop:
		b.sell(p, p.Left, q, "Stop am beobachteten Kurs", now)
		b.Stopped[p.Mint] = true
	default:
		if q.Price > p.Peak {
			p.Peak = q.Price
		}
		if p.Stage == 0 && q.Price >= 2*p.Entry {
			b.sell(p, p.Original*.5, q, "Teilverkauf +100 %", now)
			p.Stage = 1
		}
		if p.Stage == 1 && q.Price >= 3*p.Entry {
			b.sell(p, p.Original*.25, q, "Teilverkauf +200 %", now)
			p.Stage = 2
		}
		if p.Stage == 2 {
			p.Stop = math.Max(p.Stop, p.Peak*.70)
		}
	}
	if p.Left <= p.Original*1e-12 {
		if p.PNL > 0 {
			b.Wins++
		} else if p.PNL < 0 {
			b.Losses++
		}
		b.Positions = append(b.Positions[:i], b.Positions[i+1:]...)
		return true
	}
	return false
}
