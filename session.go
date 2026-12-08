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
}
func manage(ctx context.Context, b *Book, c Config) string {
	if len(b.Positions) == 0 {
		return ""
	}
	// Check for a dev transfer before obtaining the price used by the simulator.
	ids := make([]string, 0, len(b.Positions))
	for i := range b.Positions {
		p := &b.Positions[i]
		sub, cancel := context.WithTimeout(ctx, 8*time.Second)
		p.MonitorOK = monitor(sub, p, c.CEX)
		cancel()
		ids = append(ids, p.Pool)
	}
	pools, err := getPoolURL(ctx, "https://api.geckoterminal.com/api/v2/networks/solana/pools/multi/"+strings.Join(ids, ","))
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
			b.update(i, Quote{p.Price, p.Liquidity, now}, now)
		}
	}
	if gaps > 0 {
		return fmt.Sprintf("%d offene Position(en) mit fehlendem Kurs oder Dev-Monitor", gaps)
	}
	return ""
}
func admit(ctx context.Context, s *Scan, c Config) {
	if why := c.gate(); why != "" {
		s.Gate = "Scan-Modus · " + why
		return
	}
	if !s.Healthy {
		s.Gate = "Keine Einstiege bei Teildaten oder veraltetem Scan"
		return
	}
	s.Gate = "Paper-Modus · nur bei bestandenen Pflichtprüfungen"
	n := 0
	for i := range s.Results {
		r := &s.Results[i]
		p := r.Pool
		if p.Mint == "" || !p.HasLiquidity || p.Liquidity < 20000 || p.Created.IsZero() || s.At.Sub(p.Created) < 0 || s.At.Sub(p.Created) > 6*time.Hour || p.MintStatus != "Widerrufen" || !p.HasPrice || p.Price <= 0 {
			continue
		}
		if n == 3 {
			r.Rule, r.Reason = "AUDIT", "Audit-Limit pro Scan; kein Einstieg"
			continue
		}
		n++
		a := c.audit(ctx, p, s.At)
		r.Score = a.Score
		if !a.Good {
			r.Rule, r.Reason = "AUDIT", a.Why
			continue
		}
		for j := range r.Gates {
			switch r.Gates[j].Rule {
			case "2":
				r.Gates[j] = Gate{"2", "Ja", "Token-Erstellung laut Birdeye innerhalb sechs Stunden"}
			case "3":
				r.Gates[j] = Gate{"3", "Ja", a.Why}
			case "4":
				r.Gates[j] = Gate{"4", "Ja", "Mint-Autorität widerrufen; Dev-Anteil im Rahmen laut Birdeye"}
			}
		}
		if a.Score < 80 {
			r.Rule, r.Reason = "JUDGE", fmt.Sprintf("Score %d/100 unter 80", a.Score)
			continue
		}
		sigs, err := latest(ctx, a.Dev, 1)
		if err != nil || len(sigs) == 0 || sigs[0].Signature == "" {
			r.Rule, r.Reason = "7", "Dev-Monitor nicht startklar"
			continue
		}
		for j := range r.Gates {
			if r.Gates[j].Rule == "7" {
				r.Gates[j] = Gate{"7", "Ja", "Letzte Dev-Signatur erfasst; nur direkte Transfers an eingetragene Adressen"}
			}
		}
		now := time.Now().UTC()
		s.Book.lossGuard(now)
		if why, ok := s.Book.buy(*r, a, sigs[0].Signature, Quote{p.Price, p.Liquidity, s.At}, now); !ok {
			r.Rule, r.Reason = "STAGER", why
		} else {
			r.Rule, r.Reason = "PAPER", "Virtuelle Position eröffnet · "+a.Why
		}
	}
}
