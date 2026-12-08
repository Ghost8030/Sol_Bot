package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

//go:embed dashboard.html
var layout string
var page = template.Must(template.New("dashboard").Funcs(template.FuncMap{
	"age": func(now, then time.Time) string {
		if then.IsZero() || then.After(now) {
			return "–"
		}
		d := now.Sub(then).Round(time.Minute)
		if d < time.Hour {
			return fmt.Sprintf("%d min", int(d.Minutes()))
		}
		return fmt.Sprintf("%d h %02d min", int(d.Hours()), int(d.Minutes())%60)
	},
	"clock": func(t time.Time) string {
		if t.IsZero() {
			return "–"
		}
		return t.UTC().Format("02.01.2006 15:04:05 UTC")
	},
	"usd": func(v float64) string {
		if v < 0 {
			return fmt.Sprintf("−$%.2f", -v)
		}
		return fmt.Sprintf("$%.2f", v)
	},
	"big":    usd,
	"signed": func(v float64) string { return fmt.Sprintf("%+.1f %%", v) },
	"recent": func(f []Fill, n int) []Fill {
		out := make([]Fill, 0, n)
		for i := len(f) - 1; i >= 0 && len(out) < n; i-- {
			out = append(out, f[i])
		}
		return out
	},
	"gain": func(b Book) float64 {
		if b.Start <= 0 {
			return 0
		}
		return 100 * (b.Equity/b.Start - 1)
	},
}).Parse(layout))

// maxLog caps the review journal so journal.json stays small on long runs.
const maxLog = 20000

type Event struct {
	At                       time.Time
	Pool, Mint, Rule, Detail string
}
type Scan struct {
	Book      Book
	Gate      string
	Healthy   bool
	At        time.Time
	Slot      int64
	Status    string
	PageCount int
	Results   []Result
	Log       []Event
	Cfg       Config `json:"-"`
}

func atomic(path string, d []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".desk-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(d); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replace(f.Name(), path)
}
func publish(dir string, s Scan) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = atomic(filepath.Join(dir, "journal.json"), b); err != nil {
		return err
	}
	var html bytes.Buffer
	if err = page.Execute(&html, s); err != nil {
		return err
	}
	if err = atomic(filepath.Join(dir, "Dashboard.html"), html.Bytes()); err != nil {
		return err
	}
	var csvFile bytes.Buffer
	csvFile.WriteString("\uFEFF")
	w := csv.NewWriter(&csvFile)
	w.Comma = ';'
	_ = w.Write([]string{"Zeit UTC", "Pool-Adresse", "Mint-Adresse", "Regel", "Grund"})
	for _, e := range s.Log {
		_ = w.Write([]string{e.At.UTC().Format(time.RFC3339), e.Pool, e.Mint, e.Rule, e.Detail})
	}
	w.Flush()
	if w.Error() != nil {
		return w.Error()
	}
	if err := atomic(filepath.Join(dir, "Pruefjournal.csv"), csvFile.Bytes()); err != nil {
		return err
	}
	var tb bytes.Buffer
	tb.WriteString("\uFEFF")
	wt := csv.NewWriter(&tb)
	wt.Comma = ';'
	_ = wt.Write([]string{"UTC", "Mint", "Seite", "Preis USD", "Menge", "Cash Delta USD", "PnL netto USD", "Stop USD", "Grund"})
	for _, f := range s.Book.Fills {
		_ = wt.Write([]string{f.Time.Format(time.RFC3339), f.Mint, f.Side, fmt.Sprint(f.Price), fmt.Sprint(f.Qty), fmt.Sprint(f.Net), fmt.Sprint(f.PNL), fmt.Sprint(f.Stop), f.Reason})
	}
	wt.Flush()
	if wt.Error() != nil {
		return wt.Error()
	}
	return atomic(filepath.Join(dir, "Paper-Trades.csv"), tb.Bytes())
}
func derive(old Scan, p []Pool, now time.Time, slot int64, pages int, status string, c Config) Scan {
	s := Scan{At: now, Slot: slot, Status: status, PageCount: pages, Book: old.Book, Log: append([]Event(nil), old.Log...), Cfg: c}
	for _, p := range p {
		s.Results = append(s.Results, examine(p, now, c))
	}
	sort.SliceStable(s.Results, func(i, j int) bool { return s.Results[i].Pool.Liquidity > s.Results[j].Pool.Liquidity })
	return s
}
func (s *Scan) record() {
	last := map[string]string{}
	for _, e := range s.Log {
		last[e.Pool] = e.Rule + " " + e.Detail
	}
	for _, r := range s.Results {
		p := r.Pool
		if last[p.Address] != r.Rule+" "+r.Reason {
			s.Log = append(s.Log, Event{s.At, p.Address, p.Mint, r.Rule, r.Reason})
			last[p.Address] = r.Rule + " " + r.Reason
		}
	}
	if len(s.Log) > maxLog {
		s.Log = append([]Event(nil), s.Log[len(s.Log)-maxLog:]...)
	}
}
func poll(ctx context.Context, old Scan, c Config) (Scan, error) {
	p, err := getPools(ctx, 1)
	if err != nil {
		return old, fmt.Errorf("Datenquelle GeckoTerminal: %w", err)
	}
	pages := 1
	missing := false
	for k := 2; k <= c.Pages; k++ {
		ex, err := getPools(ctx, k)
		if err != nil {
			missing = true
			break
		}
		p = append(p, ex...)
		pages++
	}
	clean := p[:0]
	seen := map[string]bool{}
	for _, x := range p {
		if !seen[x.Address] {
			seen[x.Address] = true
			clean = append(clean, x)
		}
	}
	now := time.Now().UTC()
	slot, err := attachMints(ctx, clean, now, c.maxAge())
	status := fmt.Sprintf("Scan abgeschlossen · %d/%d Seiten", pages, c.Pages)
	if missing {
		status += " · Teildaten der Pool-API"
	}
	if err != nil {
		status += " · Solana-Mintprüfung nicht verfügbar"
	}
	s := derive(old, clean, now, slot, pages, status, c)
	// Missing later pages only mean fewer candidates, never wrong data.
	s.Healthy = err == nil
	return s, nil
}
func run(ctx context.Context, dir string, once, noBrowser bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	release, err := takeLock(filepath.Join(dir, "scanner.lock"))
	if err != nil {
		return err
	}
	defer release()
	dash := filepath.Join(dir, "Dashboard.html")
	c, ce := loadConfig(dir)
	var s Scan
	b, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err == nil {
		if err = json.Unmarshal(b, &s); err != nil {
			return fmt.Errorf("beschädigtes Journal (journal.json löschen setzt das Konto zurück): %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.Book.Version == 0 {
		s.Book = newBook(c.StartCash)
	}
	if s.Book.Version != bookVersion || s.Book.Stopped == nil {
		return fmt.Errorf("Paper-Konto ungültig (journal.json löschen setzt das Konto zurück)")
	}
	s.Cfg = c
	s.Status = "Verbindung wird aufgebaut"
	if err := publish(dir, s); err != nil {
		return err
	}
	if !noBrowser {
		if e := openDashboard(dash); e != nil {
			fmt.Println(e)
		}
	}
	fmt.Printf("SOLANA PAPER DESK V3 – Simulation; keine echten Orders\nDashboard: %s\nEinstellungen: %s\n%s\nSchliessen oder Strg+C stoppt den Scan.\n\n",
		dash, filepath.Join(dir, settingsFile), c.sourceNote())
	if ce != nil {
		fmt.Println("Einstellungen:", ce)
	}
	for ctx.Err() == nil {
		start := time.Now()
		c, ce = loadConfig(dir)
		s.Cfg = c
		s.Book.lossGuard(time.Now().UTC(), c)
		warning := manage(ctx, &s.Book, c)
		s.Book.lossGuard(time.Now().UTC(), c)
		next, e := poll(ctx, s, c)
		next.Cfg = c
		if ctx.Err() != nil {
			break
		}
		if e != nil {
			next.Status = "Kein neuer Scan: " + e.Error()
			next.Gate = "Keine Einstiege: Marktfeed nicht verfügbar"
		} else if ce != nil {
			next.Gate = "Keine Einstiege: " + ce.Error()
		} else if warning != "" {
			next.Gate = "Keine Einstiege: " + warning
		} else {
			admit(ctx, &next, c)
		}
		if ctx.Err() != nil {
			s = next
			break
		}
		if e == nil {
			next.record()
		}
		next.Book.lossGuard(time.Now().UTC(), c)
		next.Book.report(time.Now().UTC(), next.Log)
		if err := publish(dir, next); err != nil {
			return err
		}
		s = next
		bk := s.Book
		fmt.Printf("%s | %d Pools | Konto %s (%+.1f %%) | %d offen | W/L %d/%d | %s\n",
			time.Now().Format("15:04:05"), len(s.Results), fmt.Sprintf("$%.2f", bk.Equity), 100*(bk.Equity/bk.Start-1),
			len(bk.Positions), bk.Wins, bk.Losses, s.Status)
		if once {
			return e
		}
		wait := time.Until(start.Add(time.Duration(c.ScanSeconds) * time.Second))
		if wait < 10*time.Second {
			wait = 10 * time.Second
		}
		if e != nil && wait < 2*time.Minute {
			wait = 2 * time.Minute
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
	s.Status = "Scanner gestoppt"
	return publish(dir, s)
}
func main() {
	once := flag.Bool("once", false, "Ein Scan, dann beenden")
	noBrowser := flag.Bool("no-browser", false, "Browser nicht öffnen")
	dir := flag.String("data-dir", "", "Anderer Datenordner")
	flag.Parse()
	if *dir == "" {
		base, err := defaultDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			waitOnError()
			os.Exit(1)
		}
		*dir = filepath.Join(base, "Solana_Paper_Desk_V3")
	}
	p, err := filepath.Abs(*dir)
	// SIGTERM also arrives when the console window is closed on Windows.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err == nil {
		err = run(ctx, p, *once, *noBrowser)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		waitOnError()
		os.Exit(1)
	}
}
