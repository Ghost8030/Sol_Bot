package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStrict(t *testing.T) {
	now := time.Now()
	good := Pool{Name: "x", Address: "pool", Created: now.Add(-time.Minute), HasLiquidity: true, Liquidity: 20000, MintStatus: "Widerrufen"}
	r := examine(good, now)
	if r.Rule != "2" || len(r.Gates) != 5 || r.Gates[4].Status != "Offen" {
		t.Fatal(r)
	}
	good.MintStatus = "Aktiv"
	if r = examine(good, now); r.Rule != "4" {
		t.Fatal(r)
	}
	good.Liquidity = 19999
	if r = examine(good, now); r.Rule != "1" {
		t.Fatal(r)
	}
}
func TestMint(t *testing.T) {
	o := "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"
	if mintStatus(o, "mint", json.RawMessage("null"), true) != "Widerrufen" {
		t.Fatal("explicit null")
	}
	if mintStatus(o, "mint", nil, false) != "Unbekannt" {
		t.Fatal("missing field")
	}
	if mintStatus(o, "mint", json.RawMessage(`"So11111111111111111111111111111111111111112"`), true) != "Aktiv" {
		t.Fatal("authority")
	}
}
func TestJournal(t *testing.T) {
	p := []Pool{{Name: "<b>external</b>", Address: "a"}}
	now := time.Now().UTC()
	s := derive(Scan{}, p, now, 0, 1, "online")
	s.record()
	s = derive(s, p, now, 0, 1, "online")
	s.record()
	if len(s.Log) != 1 {
		t.Fatal(s)
	}
	d := t.TempDir()
	if err := publish(d, s); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(filepath.Join(d, "Dashboard.html")); e != nil || !strings.Contains(string(b), "&lt;b&gt;external") {
		t.Fatal(e)
	}
}
