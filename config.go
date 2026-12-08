package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const settingsFile = "papier-einstellungen.json"

// Config holds every rule. papier-einstellungen.json is created with these
// defaults on first start; edit it and the next scan picks up the change.
type Config struct {
	PaperMode bool `json:"paper_modus"`

	// Konto
	StartCash      float64 `json:"startkapital_usd"`
	PositionPct    float64 `json:"positionsgroesse_prozent"`
	MaxOpen        int     `json:"max_offene_positionen"`
	MaxPerHour     int     `json:"max_einstiege_pro_stunde"`
	DailyLossPct   float64 `json:"tagesverlust_stopp_prozent"`
	SlippagePct    float64 `json:"slippage_prozent_je_seite"`
	FeePct         float64 `json:"gebuehr_prozent"`
	FeeFixedUSD    float64 `json:"gebuehr_fix_usd"`
	MinExitLiqUSD  float64 `json:"min_liquiditaet_fuer_verkauf_usd"`
	PriceImpactSim bool    `json:"preiseinfluss_simulieren"`

	// Ausstieg
	StopPct         float64 `json:"stop_loss_prozent"`
	TP1GainPct      float64 `json:"teilverkauf1_ab_gewinn_prozent"`
	TP1SellPct      float64 `json:"teilverkauf1_anteil_prozent"`
	TP2GainPct      float64 `json:"teilverkauf2_ab_gewinn_prozent"`
	TP2SellPct      float64 `json:"teilverkauf2_anteil_prozent"`
	TrailPct        float64 `json:"trailing_stop_prozent"`
	BreakEven       bool    `json:"stop_auf_einstieg_nach_teilverkauf1"`
	LiqExitPct      float64 `json:"ausstieg_bei_liquiditaetsverlust_prozent"`
	MaxHoldHours    float64 `json:"zeitstopp_stunden_ohne_teilverkauf"`
	DevSellExitPct  float64 `json:"ausstieg_bei_dev_verkauf_prozent"`
	ReentryAfterWin bool    `json:"wiedereinstieg_nach_gewinn_erlaubt"`

	// Filter vor dem Audit (nur GeckoTerminal-Daten, kostet nichts)
	MinLiquidity    float64 `json:"min_liquiditaet_usd"`
	MinAgeMin       float64 `json:"min_pool_alter_minuten"`
	MaxAgeHours     float64 `json:"max_pool_alter_stunden"`
	MinVolumeH1     float64 `json:"min_volumen_1h_usd"`
	MinBuysH1       int     `json:"min_kaeufe_1h"`
	MinBuySellRatio float64 `json:"min_kauf_verkauf_verhaeltnis_1h"`
	MaxChangeH1     float64 `json:"max_kursanstieg_1h_prozent"`

	// Audit
	MaxTop10Pct    float64 `json:"max_top10_anteil_prozent"`
	MaxDevPct      float64 `json:"max_dev_anteil_prozent"`
	MinScore       int     `json:"min_score"`
	AuditsPerScan  int     `json:"max_audits_pro_scan"`
	RequireBirdeye bool    `json:"birdeye_pflicht"`

	// Technik
	ScanSeconds int    `json:"scan_intervall_sekunden"`
	Pages       int    `json:"gecko_seiten"`
	RPC         string `json:"solana_rpc_url"`
	BirdeyeKey  string `json:"birdeye_api_key"`
	Port        int    `json:"dashboard_port"`

	Birdeye string `json:"-"` // effective key (env var wins)
}

func defaultConfig() Config {
	return Config{
		PaperMode: true,

		StartCash: 100, PositionPct: 4, MaxOpen: 6, MaxPerHour: 3, DailyLossPct: 10,
		SlippagePct: 3, FeePct: 0.1, FeeFixedUSD: 0.01, MinExitLiqUSD: 500, PriceImpactSim: true,

		StopPct: 25, TP1GainPct: 100, TP1SellPct: 50, TP2GainPct: 200, TP2SellPct: 25,
		TrailPct: 30, BreakEven: true, LiqExitPct: 40, MaxHoldHours: 6, DevSellExitPct: 20,

		MinLiquidity: 20000, MinAgeMin: 5, MaxAgeHours: 6, MinVolumeH1: 5000,
		MinBuysH1: 30, MinBuySellRatio: 1.0, MaxChangeH1: 1000,

		MaxTop10Pct: 35, MaxDevPct: 5, MinScore: 60, AuditsPerScan: 5,

		ScanSeconds: 60, Pages: 3, RPC: defaultRPC, Port: 8091,
	}
}

func clamp(v *float64, lo, hi float64) {
	*v = max(lo, min(hi, *v))
}

func clampInt(v *int, lo, hi int) {
	*v = max(lo, min(hi, *v))
}

func (c *Config) sanitize() {
	if c.StartCash <= 0 {
		c.StartCash = 100
	}
	clamp(&c.PositionPct, 0.1, 100)
	clampInt(&c.MaxOpen, 1, 50)
	clampInt(&c.MaxPerHour, 1, 60)
	clamp(&c.DailyLossPct, 1, 100)
	clamp(&c.SlippagePct, 0, 50)
	clamp(&c.FeePct, 0, 10)
	clamp(&c.FeeFixedUSD, 0, 10)
	clamp(&c.StopPct, 1, 95)
	clamp(&c.TP1SellPct, 0, 100)
	clamp(&c.TP2SellPct, 0, 100-c.TP1SellPct)
	clamp(&c.TrailPct, 1, 95)
	clamp(&c.LiqExitPct, 0, 100)
	clamp(&c.DevSellExitPct, 0, 100)
	clamp(&c.MaxAgeHours, 0.1, 72)
	clampInt(&c.MinScore, 0, 100)
	clampInt(&c.AuditsPerScan, 1, 30)
	clampInt(&c.ScanSeconds, 30, 3600)
	clampInt(&c.Pages, 1, 10)
	if c.Port < 1024 || c.Port > 65535 {
		c.Port = 8091
	}
	c.RPC = strings.TrimSpace(c.RPC)
	if !strings.HasPrefix(c.RPC, "https://") && !strings.HasPrefix(c.RPC, "http://") {
		c.RPC = defaultRPC
	}
}

func (c Config) maxAge() time.Duration { return time.Duration(c.MaxAgeHours * float64(time.Hour)) }

var birdeyeKey string

// extraHeaders adds the Birdeye key only to Birdeye requests.
func extraHeaders(endpoint string) map[string]string {
	if birdeyeKey != "" && strings.HasPrefix(endpoint, birdeyeBase) {
		return map[string]string{"X-API-KEY": birdeyeKey, "x-chain": "solana"}
	}
	return nil
}

// loadConfig reads the settings (creating them on first start) and applies
// RPC endpoint, Birdeye key and simulation costs for this scan.
func loadConfig(dir string) (Config, error) {
	c := defaultConfig()
	path := filepath.Join(dir, settingsFile)
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if err == nil {
		raw = bytes.TrimPrefix(raw, []byte("\uFEFF")) // Notepad BOM
		if err := json.Unmarshal(raw, &c); err != nil {
			return defaultConfig(), fmt.Errorf("%s ist kein gültiges JSON: %w", settingsFile, err)
		}
	}
	c.sanitize()
	if out, e := json.MarshalIndent(c, "", "  "); e == nil {
		out = append(out, '\n')
		if !bytes.Equal(out, raw) { // also adds keys from newer versions
			_ = atomic(path, out)
		}
	}
	c.Birdeye = strings.TrimSpace(c.BirdeyeKey)
	if k := strings.TrimSpace(os.Getenv("BIRDEYE_API_KEY")); k != "" {
		c.Birdeye = k
	}
	rpc, birdeyeKey = c.RPC, c.Birdeye
	sim = simParams{c.SlippagePct / 100, c.FeePct / 100, c.FeeFixedUSD, c.PriceImpactSim}
	return c, nil
}

// gate explains why paper entries are off, or returns "".
func (c Config) gate() string {
	switch {
	case !c.PaperMode:
		return "paper_modus ist in den Einstellungen ausgeschaltet"
	case c.RequireBirdeye && c.Birdeye == "":
		return "birdeye_pflicht ist an, aber kein BIRDEYE_API_KEY gesetzt"
	}
	return ""
}

func (c Config) sourceNote() string {
	if c.Birdeye != "" {
		return "Birdeye-Audit aktiv (Top-10, Dev-Anteil, Token-Alter, Dev-Monitor)"
	}
	return "Ohne Birdeye: Top-10 per Solana-RPC, Token-Alter = Pool-Alter, kein Dev-Monitor"
}
