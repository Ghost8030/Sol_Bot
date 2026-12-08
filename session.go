package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

func (b *Book) report(now time.Time, log []Event) {
	h := now.UTC().Hour()
	if h != 8 && h != 20 {
		return
	}
	key := now.UTC().Format("2006-01-02T15")
	if key == b.ReportKey {
		return
	}
	b.ReportKey = key
	m := map[string]int{}
	for _, e := range log {
		if !e.At.Before(now.Add(-12 * time.Hour)) {
			m[e.Rule]++
		}
	}
	rules := make([]string, 0, len(m))
	for k := range m {
		rules = append(rules, k)
	}
	sort.Slice(rules, func(i, j int) bool {
		if m[rules[i]] == m[rules[j]] {
			return rules[i] < rules[j]
		}
		return m[rules[i]] > m[rules[j]]
	})
	var top []string
	for i, k := range rules {
		if i == 3 {
			break
		}
		top = append(top, fmt.Sprintf("R%s: %d", k, m[k]))
	}
	b.Reports = append(b.Reports, Report{now, b.Equity, len(b.Fills), b.Wins, b.Losses, top})
	if len(b.Reports) > 60 {
		b.Reports = b.Reports[len(b.Reports)-60:]
	}
}

// manage refreshes dev monitor and price of every open position and runs
// the exit rules. A non-empty result pauses new entries for this scan.
func manage(ctx context.Context, b *Book, c Config) string {
	if len(b.Positions) == 0 {
		return ""
	}
	// Check the dev wallet before obtaining the price used by the simulator.
	ids := make([]string, 0, len(b.Positions))
	for i := range b.Positions {
		p := &b.Positions[i]
		sub, cancel := context.WithTimeout(ctx, 10*time.Second)
		monitor(sub, p, c)
		cancel()
		ids = append(ids, p.Pool)
	}
	pools, err := getPoolURL(ctx, geckoMulti+strings.Join(ids, ","))
	if err != nil {
		return "Kurse offener Positionen fehlen; keine Simulationsausführung"
	}
	now := time.Now().UTC()
	q := map[string]Pool{}
	for _, p := range pools {
		q[p.Address] = p
	}
	gaps := 0
	for i := len(b.Positions) - 1; i >= 0; i-- {
		pos := b.Positions[i]
		p, ok := q[pos.Pool]
		if !ok || pos.Mint != p.Mint || !p.HasPrice || !p.HasLiquidity || p.Price <= 0 || p.Liquidity <= 0 || !pos.MonitorOK {
			gaps++
		}
		if ok && pos.Mint == p.Mint && p.HasPrice && p.HasLiquidity {
			b.update(i, Quote{p.Price, p.Liquidity, now}, now, c)
		}
	}
	if gaps > 0 {
		return fmt.Sprintf("%d offene Position(en) mit fehlendem Kurs oder Dev-Monitor", gaps)
	}
	return ""
}

// Audits are cached so a candidate is not re-audited every minute.
var auditCache = map[string]Audit{}

const auditTTL = 10 * time.Minute

func setGate(r *Result, g Gate) {
	for j := range r.Gates {
		if r.Gates[j].Rule == g.Rule {
			r.Gates[j] = g
		}
	}
}

func admit(ctx context.Context, s *Scan, c Config) {
	for k, a := range auditCache {
		if s.At.Sub(a.At) > auditTTL {
			delete(auditCache, k)
		}
	}
	if why := c.gate(); why != "" {
		s.Gate = "Scan-Modus · " + why
		return
	}
	if !s.Healthy {
		s.Gate = "Keine Einstiege bei Teildaten oder veraltetem Scan"
		return
	}
	s.Gate = "Paper-Modus · " + c.sourceNote()
	held := map[string]bool{}
	for _, p := range s.Book.Positions {
		held[p.Mint] = true
	}
	n := 0
	for i := range s.Results {
		r := &s.Results[i]
		p := r.Pool
		if !r.Ready || ctx.Err() != nil {
			continue
		}
		if held[p.Mint] {
			r.Rule, r.Reason = "PAPER", "Virtuelle Position offen"
			continue
		}
		if s.Book.Stopped[p.Mint] {
			r.Rule, r.Reason = "STAGER", "Kein Wiedereinstieg in diesen Token"
			continue
		}
		a, ok := auditCache[p.Mint]
		if !ok {
			if n == c.AuditsPerScan {
				r.Rule, r.Reason = "AUDIT", "Audit-Limit pro Scan erreicht; nächster Scan"
				continue
			}
			n++
			a = c.audit(ctx, p, s.At)
			if !a.Err {
				auditCache[p.Mint] = a
			}
		}
		if !a.Err && a.Good {
			a.Score = score(p, a, c) // market part changes every scan
		}
		r.Score = a.Score
		if !a.Good {
			r.Rule, r.Reason = "AUDIT", a.Why
			continue
		}
		if c.Birdeye != "" {
			setGate(r, Gate{"2", "Ja", fmt.Sprintf("Token-Erstellung laut Birdeye innerhalb %.0f h", c.MaxAgeHours)})
		}
		setGate(r, Gate{"3", "Ja", a.Why})
		if a.Score < c.MinScore {
			r.Rule, r.Reason = "JUDGE", fmt.Sprintf("Score %d/100 unter %d", a.Score, c.MinScore)
			continue
		}
		if c.Birdeye != "" {
			if a.Dev == "" {
				r.Rule, r.Reason = "7", "Dev-Wallet nicht eindeutig; kein Monitor möglich"
				continue
			}
			setGate(r, Gate{"7", "Ja", fmt.Sprintf("Dev-Bestand erfasst; Ausstieg bei −%.0f %%", c.DevSellExitPct)})
		}
		now := time.Now().UTC()
		s.Book.lossGuard(now, c)
		if why, ok := s.Book.buy(*r, a, Quote{p.Price, p.Liquidity, s.At}, now, c); !ok {
			r.Rule, r.Reason = "STAGER", why
		} else {
			held[p.Mint] = true
			r.Rule, r.Reason = "PAPER", "Virtuelle Position eröffnet · "+a.Why
		}
	}
}
