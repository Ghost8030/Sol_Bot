package main

import (
	"fmt"
	"strings"
	"time"
)

type Gate struct{ Rule, Status, Detail string }
type Result struct {
	Score        int
	Pool         Pool
	Gates        []Gate
	Rule, Reason string
	Ready        bool // all cheap rules passed; audit may run
}

func usd(v float64) string {
	s := fmt.Sprintf("%.0f", v)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune('’')
		}
		b.WriteRune(r)
	}
	return "$" + b.String()
}

// examine applies the free rules (GeckoTerminal + one batched RPC call).
// Top-10 and dev share (rule 3) need the per-token audit afterwards.
func examine(p Pool, now time.Time, c Config) Result {
	r := Result{Pool: p}
	add := func(rule, status, detail string) { r.Gates = append(r.Gates, Gate{rule, status, detail}) }
	switch {
	case !p.HasLiquidity:
		add("1", "Offen", "Pool-Liquidität fehlt")
	case p.Liquidity < c.MinLiquidity:
		add("1", "Nein", "Pool-Liquidität unter "+usd(c.MinLiquidity))
	default:
		add("1", "Ja", "Gemeldete Pool-Liquidität ≥ "+usd(c.MinLiquidity)+", keine Ausführungsgarantie")
	}
	age := now.Sub(p.Created)
	switch {
	case p.Created.IsZero() || age < 0:
		add("2", "Nein", "Erstellungszeit des Pools fehlt oder ist nicht plausibel")
	case age > c.maxAge():
		add("2", "Nein", fmt.Sprintf("Pool älter als %.0f h", c.MaxAgeHours))
	case age.Minutes() < c.MinAgeMin:
		add("2", "Nein", fmt.Sprintf("Pool jünger als %.0f min (Startphase)", c.MinAgeMin))
	case c.Birdeye != "":
		add("2", "Offen", "Pool jung; Token-Alter prüft das Birdeye-Audit")
	default:
		add("2", "Ja", "Pool jung; Token-Alter ohne Birdeye nicht separat belegt")
	}
	add("3", "Offen", "Top-10- und Dev-Anteil werden im Audit geprüft")
	switch p.MintStatus {
	case "Aktiv":
		add("4", "Nein", "Mint-Autorität ist aktiv (Dev kann nachdrucken)")
	case "Widerrufen":
		add("4", "Ja", "Mint-Autorität widerrufen")
	default:
		add("4", "Offen", "Mint-Autorität nicht verifiziert")
	}
	switch {
	case p.VolumeH1 < c.MinVolumeH1:
		add("5", "Nein", "Volumen 1 h unter "+usd(c.MinVolumeH1))
	case p.BuysH1 < c.MinBuysH1:
		add("5", "Nein", fmt.Sprintf("Nur %d Käufe in 1 h (min. %d)", p.BuysH1, c.MinBuysH1))
	case p.SellsH1 > 0 && float64(p.BuysH1)/float64(p.SellsH1) < c.MinBuySellRatio:
		add("5", "Nein", fmt.Sprintf("Mehr Verkäufe als Käufe (%d/%d)", p.BuysH1, p.SellsH1))
	case c.MaxChangeH1 > 0 && p.ChangeH1 > c.MaxChangeH1:
		add("5", "Nein", fmt.Sprintf("Kurs +%.0f %% in 1 h – zu überhitzt", p.ChangeH1))
	default:
		add("5", "Ja", fmt.Sprintf("Aktiv: %s Volumen, %d Käufe / %d Verkäufe in 1 h", usd(p.VolumeH1), p.BuysH1, p.SellsH1))
	}
	switch {
	case len(p.Risky) > 0:
		add("6", "Nein", "Riskante Token-2022-Funktion: "+strings.Join(p.Risky, ", "))
	case p.FreezeStatus == "Aktiv":
		add("6", "Nein", "Freeze-Autorität aktiv (Dev kann Wallets sperren)")
	case p.FreezeStatus == "Widerrufen":
		add("6", "Ja", "Keine Freeze-Autorität, keine Sperr-/Gebühren-Erweiterung")
	default:
		add("6", "Offen", "Freeze-Autorität nicht verifiziert")
	}
	if c.Birdeye != "" {
		add("7", "Offen", "Dev-Monitor wird beim Audit eingerichtet")
	} else {
		add("7", "Ja", "Ohne Birdeye kein Dev-Monitor; Rug-Schutz über Liquiditätsabfall")
	}
	for _, g := range r.Gates {
		if g.Status == "Nein" {
			r.Rule, r.Reason = g.Rule, g.Detail
			return r
		}
	}
	for _, g := range r.Gates {
		if g.Status != "Ja" && g.Rule != "2" && g.Rule != "3" && g.Rule != "7" {
			r.Rule, r.Reason = g.Rule, g.Detail
			return r
		}
	}
	if p.Mint == "" || !p.HasPrice {
		r.Rule, r.Reason = "1", "Kein verwertbarer Token-Kurs"
		return r
	}
	r.Ready = true
	r.Rule, r.Reason = "3", "Wartet auf Audit"
	return r
}
