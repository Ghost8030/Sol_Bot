package main

import "time"

type Gate struct{ Rule, Status, Detail string }
type Result struct {
	Score        int
	Pool         Pool
	Gates        []Gate
	Rule, Reason string
}

func examine(p Pool, now time.Time) Result {
	r := Result{Pool: p}
	add := func(rule, status, detail string) { r.Gates = append(r.Gates, Gate{rule, status, detail}) }
	switch {
	case !p.HasLiquidity:
		add("1", "Offen", "Pool-Liquidität fehlt")
	case p.Liquidity < 20000:
		add("1", "Nein", "Pool-Liquidität unter $20’000")
	default:
		add("1", "Ja", "Gemeldete Pool-Liquidität ≥ $20’000, keine Ausführungsgarantie")
	}
	age := now.Sub(p.Created)
	switch {
	case p.Created.IsZero() || age < 0:
		add("2", "Offen", "Erstellungszeit des Pools nicht plausibel")
	case age > 6*time.Hour:
		add("2", "Nein", "Pool älter als sechs Stunden")
	default:
		add("2", "Offen", "Pool jung; Alter des Tokens selbst nicht belegt")
	}
	add("3", "Offen", "Anteil der Top-10-Wallets nicht verifiziert")
	if p.MintStatus == "Aktiv" {
		add("4", "Nein", "Mint-Autorität ist aktiv")
	} else if p.MintStatus == "Widerrufen" {
		add("4", "Offen", "Mint-Autorität widerrufen; Dev-Wallet-Anteil nicht verifiziert")
	} else {
		add("4", "Offen", "Mint-Autorität oder Dev-Wallet-Anteil nicht verifiziert")
	}
	add("7", "Offen", "Dev-Überwachung muss vor jedem Einstieg startklar sein")
	for _, g := range r.Gates {
		if g.Status == "Nein" {
			r.Rule, r.Reason = g.Rule, g.Detail
			return r
		}
	}
	for _, g := range r.Gates {
		if g.Status != "Ja" {
			r.Rule, r.Reason = g.Rule, g.Detail
			return r
		}
	}
	r.Rule, r.Reason = "7", "Ausführung in dieser Scanner-Version deaktiviert"
	return r
}
