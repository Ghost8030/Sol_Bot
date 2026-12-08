package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

const version = "3.1"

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

// publish stores the journal and the two CSV exports.
func publish(dir string, s Scan) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = atomic(filepath.Join(dir, "journal.json"), b); err != nil {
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
	_ = wt.Write([]string{"UTC", "Token", "Mint", "Seite", "Preis USD", "Menge", "Cash Delta USD", "PnL netto USD", "Stop USD", "Grund"})
	for _, f := range s.Book.Fills {
		_ = wt.Write([]string{f.Time.Format(time.RFC3339), f.Name, f.Mint, f.Side, fmt.Sprint(f.Price), fmt.Sprint(f.Qty), fmt.Sprint(f.Net), fmt.Sprint(f.PNL), fmt.Sprint(f.Stop), f.Reason})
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

// scanOnce manages open positions, reads the market and, unless paused,
// opens new paper positions. It returns the new state and the feed error.
func scanOnce(ctx context.Context, s Scan, c Config, ce error, paused bool) (Scan, error) {
	s.Cfg = c
	s.Book.lossGuard(time.Now().UTC(), c)
	warning := manage(ctx, &s.Book, c)
	s.Book.lossGuard(time.Now().UTC(), c)
	next, e := poll(ctx, s, c)
	next.Cfg = c
	if ctx.Err() != nil {
		return next, ctx.Err()
	}
	switch {
	case e != nil:
		next.Status = "Kein neuer Scan: " + e.Error()
		next.Gate = "Keine Einstiege: Marktfeed nicht verfügbar"
	case ce != nil:
		next.Gate = "Keine Einstiege: " + ce.Error()
	case paused:
		next.Gate = "Pausiert · keine neuen Einstiege; offene Positionen werden weiter verwaltet"
	case warning != "":
		next.Gate = "Keine Einstiege: " + warning
	default:
		admit(ctx, &next, c)
	}
	if ctx.Err() != nil {
		return next, ctx.Err()
	}
	if e == nil {
		next.record()
	}
	now := time.Now().UTC()
	next.Book.lossGuard(now, c)
	next.Book.report(now, next.Log)
	next.Book.sample(now)
	return next, e
}

func loadScan(dir string, c Config) (Scan, error) {
	var s Scan
	b, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err == nil {
		if err = json.Unmarshal(b, &s); err != nil {
			return s, fmt.Errorf("beschädigtes Journal (journal.json löschen setzt das Konto zurück): %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if s.Book.Version == 0 {
		s.Book = newBook(c.StartCash)
	}
	if s.Book.Version != bookVersion || s.Book.Stopped == nil {
		return s, fmt.Errorf("Paper-Konto ungültig (journal.json löschen setzt das Konto zurück)")
	}
	s.Cfg = c
	return s, nil
}

// errAlreadyRunning means another instance holds the data folder.
var errAlreadyRunning = errors.New("läuft bereits")

// run starts the bot. With once it does a single scan without dashboard
// server (used by tests and for a quick check from the command line).
func run(ctx context.Context, dir string, once, noBrowser bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	c, ce := loadConfig(dir)
	release, err := takeLock(filepath.Join(dir, "scanner.lock"))
	if err != nil {
		if !once && !noBrowser {
			_ = openDashboard(fmt.Sprintf("http://127.0.0.1:%d/", c.Port))
		}
		return errAlreadyRunning
	}
	defer release()
	initLog(dir)
	s, err := loadScan(dir, c)
	if err != nil {
		return err
	}
	if once {
		next, e := scanOnce(ctx, s, c, ce, false)
		if err := publish(dir, next); err != nil {
			return err
		}
		logf("%d Pools | Konto $%.2f | %s", len(next.Results), next.Book.Equity, next.Status)
		return e
	}
	a := newApp(dir, s)
	url, err := a.serve(ctx, c.Port)
	if err != nil {
		return err
	}
	logf("Solana Paper Desk V%s gestartet · Dashboard %s · Daten %s", version, url, dir)
	logf("%s", c.sourceNote())
	if ce != nil {
		logf("Einstellungen: %v", ce)
	}
	if !noBrowser {
		if e := openDashboard(url); e != nil {
			logf("%v", e)
		}
	}
	a.loop(ctx)
	return nil
}

func main() {
	once := flag.Bool("once", false, "Ein Scan, dann beenden")
	noBrowser := flag.Bool("no-browser", false, "Dashboard beim Start nicht öffnen")
	headless := flag.Bool("headless", false, "Ohne Symbol im Infobereich")
	dir := flag.String("data-dir", "", "Anderer Datenordner")
	flag.Parse()
	if *dir == "" {
		base, err := defaultDir()
		if err != nil {
			fatal(err)
		}
		*dir = filepath.Join(base, "Solana_Paper_Desk_V3")
	}
	p, err := filepath.Abs(*dir)
	if err != nil {
		fatal(err)
	}
	// SIGTERM also arrives on Windows logoff/shutdown.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, p, *once, *noBrowser) }()
	if *once || *headless {
		err = <-done
	} else {
		err = withTray(ctx, cancel, p, done)
	}
	if err != nil && !errors.Is(err, errAlreadyRunning) && !errors.Is(err, context.Canceled) {
		fatal(err)
	}
}
