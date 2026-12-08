package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	satomic "sync/atomic"
	"time"
)

//go:embed web
var webFiles embed.FS

// ---------------------------------------------------------------- logging

type logLine struct {
	At  time.Time
	Msg string
}

var logs struct {
	sync.Mutex
	path  string
	lines []logLine
}

func initLog(dir string) {
	logs.Lock()
	logs.path = filepath.Join(dir, "bot.log")
	if st, err := os.Stat(logs.path); err == nil && st.Size() > 2<<20 {
		_ = os.Rename(logs.path, logs.path+".1")
	}
	logs.Unlock()
}

// logf records a line for the dashboard, bot.log and (if any) the console.
func logf(format string, args ...any) {
	l := logLine{time.Now().UTC(), fmt.Sprintf(format, args...)}
	logs.Lock()
	defer logs.Unlock()
	logs.lines = append(logs.lines, l)
	if len(logs.lines) > 400 {
		logs.lines = append([]logLine(nil), logs.lines[100:]...)
	}
	text := l.At.Format("2006-01-02 15:04:05") + " UTC  " + l.Msg + "\n"
	fmt.Print(text)
	if logs.path != "" {
		if f, err := os.OpenFile(logs.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
			_, _ = f.WriteString(text)
			f.Close()
		}
	}
}

func recentLogs() []logLine {
	logs.Lock()
	defer logs.Unlock()
	return append([]logLine(nil), logs.lines...)
}

// ---------------------------------------------------------------- app

type cmdKind int

const (
	cmdScanNow cmdKind = iota
	cmdPause
	cmdResume
	cmdClose
	cmdReset
)

type command struct {
	kind cmdKind
	mint string
}

type App struct {
	dir    string
	cmds   chan command
	paused satomic.Bool

	mu       sync.RWMutex
	scan     Scan
	cfg      Config
	nextScan time.Time
	scanning bool
}

// currentApp lets the tray menu reach the running bot.
var currentApp satomic.Pointer[App]

func newApp(dir string, s Scan) *App {
	a := &App{dir: dir, cmds: make(chan command, 16), scan: s, cfg: s.Cfg}
	currentApp.Store(a)
	return a
}

func (a *App) set(s Scan, c Config, next time.Time, scanning bool) {
	a.mu.Lock()
	a.scan, a.cfg, a.nextScan, a.scanning = s, c, next, scanning
	a.mu.Unlock()
}

func (a *App) send(c command) {
	select {
	case a.cmds <- c:
	default:
	}
}

// loop is the only goroutine that changes the paper account.
func (a *App) loop(ctx context.Context) {
	a.mu.RLock()
	s := a.scan
	a.mu.RUnlock()
	for ctx.Err() == nil {
		start := time.Now()
		c, ce := loadConfig(a.dir)
		a.set(s, c, time.Time{}, true)
		next, e := scanOnce(ctx, s, c, ce, a.paused.Load())
		if ctx.Err() != nil {
			break
		}
		s = next
		if err := publish(a.dir, s); err != nil {
			logf("Speichern fehlgeschlagen: %v", err)
		}
		if e != nil {
			logf("%v", e)
		} else {
			logf("Scan: %d Pools · Konto $%.2f · %d offen · %s", len(s.Results), s.Book.Equity, len(s.Book.Positions), s.Gate)
		}
		wait := time.Until(start.Add(time.Duration(c.ScanSeconds) * time.Second))
		wait = max(wait, 10*time.Second)
		if e != nil {
			wait = max(wait, 2*time.Minute)
		}
		timer := time.NewTimer(wait)
		a.set(s, c, time.Now().Add(wait), false)
	waiting:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				break waiting
			case <-timer.C:
				break waiting
			case cm := <-a.cmds:
				switch cm.kind {
				case cmdScanNow:
					timer.Stop()
					break waiting
				case cmdPause:
					a.paused.Store(true)
					s.Gate = "Pausiert · keine neuen Einstiege; offene Positionen werden weiter verwaltet"
					logf("Neue Einstiege pausiert")
				case cmdResume:
					a.paused.Store(false)
					s.Gate = "Fortgesetzt · Einstiege ab dem nächsten Scan"
					logf("Einstiege fortgesetzt")
				case cmdClose:
					for i := range s.Book.Positions {
						if s.Book.Positions[i].Mint == cm.mint {
							s.Book.Positions[i].Manual = true
							logf("Position %s wird beim nächsten Kurs geschlossen", s.Book.Positions[i].Name)
						}
					}
					timer.Stop()
					break waiting
				case cmdReset:
					s = Scan{Book: newBook(c.StartCash), Cfg: c, Status: "Konto zurückgesetzt", At: time.Now().UTC()}
					auditCache = map[string]Audit{}
					if err := publish(a.dir, s); err != nil {
						logf("Speichern fehlgeschlagen: %v", err)
					}
					logf("Paper-Konto auf $%.2f zurückgesetzt", c.StartCash)
				}
				a.set(s, c, time.Now().Add(time.Until(start.Add(wait))), false)
			}
		}
	}
	s.Status = "Bot gestoppt"
	if err := publish(a.dir, s); err != nil {
		logf("Speichern fehlgeschlagen: %v", err)
	}
	logf("Bot beendet")
}

// ---------------------------------------------------------------- server

type cfgView struct {
	Config
	BirdeyeSet bool `json:"birdeye_gesetzt"`
}

func view(c Config) cfgView {
	v := cfgView{Config: c, BirdeyeSet: c.Birdeye != ""}
	v.BirdeyeKey = ""
	return v
}

type stateView struct {
	Version   string
	Status    string
	Gate      string
	Healthy   bool
	At        time.Time
	Slot      int64
	Paused    bool
	Scanning  bool
	NextScan  time.Time
	Book      Book
	Results   []Result
	Cfg       cfgView
	Source    string
	DataDir   string
	Autostart bool
	CanAuto   bool
	Logs      []logLine
}

func (a *App) state() stateView {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.scan
	auto, can := autostartEnabled()
	return stateView{
		Version: version, Status: s.Status, Gate: s.Gate, Healthy: s.Healthy, At: s.At, Slot: s.Slot,
		Paused: a.paused.Load(), Scanning: a.scanning, NextScan: a.nextScan,
		Book: s.Book, Results: s.Results, Cfg: view(a.cfg), Source: a.cfg.sourceNote(),
		DataDir: a.dir, Autostart: auto, CanAuto: can, Logs: recentLogs(),
	}
}

// guard only admits requests addressed to this machine and, for changes,
// only requests sent by the dashboard itself (no cross-site forms, no DNS
// rebinding).
func guard(port int, next http.Handler) http.Handler {
	hosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", port): true,
		fmt.Sprintf("localhost:%d", port): true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			o := r.Header.Get("Origin")
			if r.Header.Get("X-Desk") != "1" || (o != "" && !hosts[strings.TrimPrefix(o, "http://")]) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(sub))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.state()) })
	post := func(path string, f func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc("POST "+path, f)
	}
	post("/api/scan", func(w http.ResponseWriter, r *http.Request) { a.send(command{kind: cmdScanNow}); writeJSON(w, "ok") })
	post("/api/pause", func(w http.ResponseWriter, r *http.Request) { a.send(command{kind: cmdPause}); writeJSON(w, "ok") })
	post("/api/resume", func(w http.ResponseWriter, r *http.Request) { a.send(command{kind: cmdResume}); writeJSON(w, "ok") })
	post("/api/reset", func(w http.ResponseWriter, r *http.Request) { a.send(command{kind: cmdReset}); writeJSON(w, "ok") })
	post("/api/close/{mint}", func(w http.ResponseWriter, r *http.Request) {
		a.send(command{kind: cmdClose, mint: r.PathValue("mint")})
		writeJSON(w, "ok")
	})
	post("/api/settings", a.saveSettings)
	post("/api/folder", func(w http.ResponseWriter, r *http.Request) {
		if err := openDashboard(a.dir); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, "ok")
	})
	post("/api/autostart", func(w http.ResponseWriter, r *http.Request) {
		on, _ := strconv.ParseBool(r.URL.Query().Get("on"))
		if err := setAutostart(on); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		logf("Autostart %s", map[bool]string{true: "aktiviert", false: "deaktiviert"}[on])
		writeJSON(w, "ok")
	})
	for _, name := range []string{"Paper-Trades.csv", "Pruefjournal.csv"} {
		mux.HandleFunc("GET /export/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
			http.ServeFile(w, r, filepath.Join(a.dir, name))
		})
	}
	return mux
}

// saveSettings merges the posted keys into papier-einstellungen.json.
func (a *App) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	path := filepath.Join(a.dir, settingsFile)
	cur := map[string]json.RawMessage{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &cur)
	}
	for k, v := range in {
		if k == "birdeye_api_key" && string(v) == `""` {
			continue // empty field keeps the stored key
		}
		if k == "birdeye_loeschen" {
			cur["birdeye_api_key"] = json.RawMessage(`""`)
			continue
		}
		cur[k] = v
	}
	merged, _ := json.Marshal(cur)
	c := defaultConfig()
	if err := json.Unmarshal(merged, &c); err != nil {
		http.Error(w, "Ungültiger Wert: "+err.Error(), http.StatusBadRequest)
		return
	}
	c.sanitize()
	out, _ := json.MarshalIndent(c, "", "  ")
	if err := atomic(path, append(out, '\n')); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	nc, _ := loadConfig(a.dir)
	a.mu.Lock()
	a.cfg = nc
	a.mu.Unlock()
	logf("Einstellungen gespeichert; gelten ab dem nächsten Scan")
	writeJSON(w, view(nc))
}

// serve starts the dashboard on 127.0.0.1 and returns its URL.
func (a *App) serve(ctx context.Context, port int) (string, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", fmt.Errorf("Dashboard-Port %d ist belegt. In %s einen anderen dashboard_port eintragen. (%w)", port, filepath.Join(a.dir, settingsFile), err)
	}
	srv := &http.Server{Handler: guard(port, a.routes()), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("Dashboard-Server: %v", err)
		}
	}()
	go func() {
		<-ctx.Done()
		sub, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sub)
	}()
	return fmt.Sprintf("http://127.0.0.1:%d/", port), nil
}
