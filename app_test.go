package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	satomic "sync/atomic"
	"testing"
	"time"
)

func TestAPIGuardAndSettings(t *testing.T) {
	dir := t.TempDir()
	c, _ := loadConfig(dir)
	a := newApp(dir, Scan{Book: newBook(100), Cfg: c})
	h := guard(8091, a.routes())
	do := func(method, path, host, body string, hdr bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = host
		if hdr {
			r.Header.Set("X-Desk", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("GET", "/api/state", "127.0.0.1:8091", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"Version"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("GET", "/", "localhost:8091", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "Solana Paper Desk") {
		t.Fatal(w.Code)
	}
	if w := do("GET", "/api/state", "evil.example:8091", "", false); w.Code != 403 {
		t.Fatal("foreign host allowed", w.Code)
	}
	if w := do("POST", "/api/settings", "127.0.0.1:8091", `{"min_score":70}`, false); w.Code != 403 {
		t.Fatal("POST without dashboard header allowed", w.Code)
	}
	w := do("POST", "/api/settings", "127.0.0.1:8091", `{"min_score":70,"birdeye_api_key":"secret-key"}`, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-key") || !strings.Contains(w.Body.String(), `"birdeye_gesetzt":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	c, _ = loadConfig(dir)
	if c.MinScore != 70 || c.Birdeye != "secret-key" {
		t.Fatal(c.MinScore)
	}
	// An empty key field keeps the stored key; the delete flag removes it.
	do("POST", "/api/settings", "127.0.0.1:8091", `{"birdeye_api_key":""}`, true)
	if c, _ = loadConfig(dir); c.Birdeye != "secret-key" {
		t.Fatal("key lost")
	}
	do("POST", "/api/settings", "127.0.0.1:8091", `{"birdeye_loeschen":true}`, true)
	if c, _ = loadConfig(dir); c.Birdeye != "" {
		t.Fatal("key not removed")
	}
	if w := do("GET", "/api/state", "127.0.0.1:8091", "", false); strings.Contains(w.Body.String(), "secret-key") {
		t.Fatal("key leaked")
	}
	birdeyeKey = ""
}

func TestLoopCommands(t *testing.T) {
	var price satomic.Value
	price.Store(0.0001)
	srv := mockMarket(t, &price)
	defer srv.Close()
	oldG, oldM := gecko, geckoMulti
	gecko, geckoMulti = srv.URL+"/new_pools?page=", srv.URL+"/multi/"
	defer func() { gecko, geckoMulti, rpc = oldG, oldM, defaultRPC }()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, settingsFile), []byte(fmt.Sprintf(`{"solana_rpc_url": %q}`, srv.URL+"/rpc")), 0600)
	c, _ := loadConfig(dir)
	auditCache = map[string]Audit{}
	a := newApp(dir, Scan{Book: newBook(100), Cfg: c})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.loop(ctx); close(done) }()
	wait := func(f func(stateView) bool) stateView {
		for i := 0; i < 100; i++ {
			if s := a.state(); f(s) {
				return s
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout: %+v", a.state().Book)
		return stateView{}
	}
	wait(func(s stateView) bool { return len(s.Book.Positions) == 1 && !s.Scanning })
	a.send(command{kind: cmdClose, mint: tMint})
	s := wait(func(s stateView) bool { return len(s.Book.Positions) == 0 && len(s.Book.Fills) == 2 })
	if !strings.Contains(s.Book.Fills[1].Reason, "Manuell") || len(s.Book.Curve) == 0 {
		t.Fatal(s.Book.Fills)
	}
	a.send(command{kind: cmdReset})
	wait(func(s stateView) bool { return len(s.Book.Fills) == 0 })
	cancel()
	<-done
	b, _ := json.Marshal(a.state())
	if !strings.Contains(string(b), "Bot beendet") {
		t.Fatal("no shutdown log")
	}
}

// TestUIPreview serves the dashboard against the mock market for manual
// inspection: SPD_PREVIEW=8099 go test -run TestUIPreview
func TestUIPreview(t *testing.T) {
	port := os.Getenv("SPD_PREVIEW")
	if port == "" {
		t.Skip("set SPD_PREVIEW=<port> to run")
	}
	var price satomic.Value
	price.Store(0.0001)
	srv := mockMarket(t, &price)
	defer srv.Close()
	gecko, geckoMulti = srv.URL+"/new_pools?page=", srv.URL+"/multi/"
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, settingsFile), []byte(fmt.Sprintf(`{"solana_rpc_url": %q, "dashboard_port": %s, "scan_intervall_sekunden": 30}`, srv.URL+"/rpc", port)), 0600)
	c, _ := loadConfig(dir)
	s := Scan{Book: newBook(100), Cfg: c}
	// Some history for the chart.
	for i := 0; i < 120; i++ {
		s.Book.Curve = append(s.Book.Curve, Point{time.Now().Add(time.Duration(i-120) * 5 * time.Minute), 100 + 3*float64(i%37)/37 + float64(i)/30})
	}
	a := newApp(dir, s)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var p int
	fmt.Sscan(port, &p)
	if _, err := a.serve(ctx, p); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(3 * time.Second); price.Store(0.00016) }()
	a.loop(ctx)
}
