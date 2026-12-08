"use strict";
// Solana Paper Desk dashboard. Talks only to the local bot (127.0.0.1).

const $ = (s, el = document) => el.querySelector(s);
let S = null;            // last state from /api/state
let page = "overview";
let candFilter = "all", candSearch = "";
const open = new Set();  // expanded candidate rows

// ------------------------------------------------------------ helpers
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const nf = (d) => new Intl.NumberFormat("de-CH", { minimumFractionDigits: d, maximumFractionDigits: d });
const usd = (v, d = 2) => (v < 0 ? "−$" : "$") + nf(d).format(Math.abs(v || 0));
const big = (v) => usd(v, 0);
const pct = (v, d = 1) => (v > 0 ? "+" : v < 0 ? "−" : "") + nf(d).format(Math.abs(v || 0)) + " %";
const cls = (v) => (v > 0 ? "pos" : v < 0 ? "neg" : "");
const price = (v) => {
  if (!v) return "–";
  if (v >= 1) return "$" + nf(4).format(v);
  const digits = Math.min(12, Math.max(2, 3 - Math.floor(Math.log10(v))));
  return "$" + v.toFixed(digits);
};
const valid = (t) => t && !String(t).startsWith("0001");
const time = (t) => (valid(t) ? new Date(t).toLocaleString("de-CH", { dateStyle: "short", timeStyle: "medium" }) : "–");
const ago = (t) => {
  if (!valid(t)) return "–";
  const s = Math.round((Date.now() - new Date(t)) / 1000);
  if (s < 60) return `vor ${s} s`;
  if (s < 3600) return `vor ${Math.round(s / 60)} min`;
  return `vor ${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`;
};
const age = (t) => {
  if (!valid(t)) return "–";
  const m = Math.round((Date.now() - new Date(t)) / 60000);
  return m < 60 ? `${m} min` : `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, "0")} min`;
};
const short = (a) => (a ? a.slice(0, 4) + "…" + a.slice(-4) : "");
const gt = (a) => `https://www.geckoterminal.com/solana/pools/${encodeURIComponent(a)}`;
const sx = (a) => `https://solscan.io/token/${encodeURIComponent(a)}`;

function toast(msg) {
  const t = $("#toast");
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toast.t);
  toast.t = setTimeout(() => (t.hidden = true), 3200);
}

async function post(path, body) {
  const r = await fetch(path, {
    method: "POST",
    headers: { "X-Desk": "1", "Content-Type": "application/json" },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!r.ok) throw new Error((await r.text()) || r.statusText);
  return r.json();
}

// ------------------------------------------------------------ polling
async function refresh() {
  try {
    const r = await fetch("/api/state", { cache: "no-store" });
    if (!r.ok) throw new Error(r.statusText);
    S = await r.json();
    $("#offline").hidden = true;
    renderTop();
    if (page !== "settings" || !$("#settingsForm")) render();
  } catch (e) {
    $("#offline").hidden = false;
    $("#dot").className = "dot bad";
  }
}

function renderTop() {
  const b = S.Book;
  $("#ver").textContent = "V" + S.Version + " · Simulation";
  $("#gate").textContent = S.Gate || S.Status || "–";
  let stamp = `${S.Status || ""} · Letzter Scan ${ago(S.At)}`;
  if (S.Scanning) stamp = "Scan läuft …";
  else if (valid(S.NextScan)) stamp += ` · nächster in ${Math.max(0, Math.round((new Date(S.NextScan) - Date.now()) / 1000))} s`;
  $("#stamp").textContent = stamp;
  const blocked = /Keine Einstiege|nicht verfügbar|Scan-Modus/.test(S.Gate || "");
  $("#dot").className = "dot " + (S.Scanning ? "busy" : S.Paused ? "paused" : blocked ? "bad" : "ok");
  $("#btnPause").textContent = S.Paused ? "▶ Einstiege fortsetzen" : "❚❚ Einstiege pausieren";
  $("#btnPause").classList.toggle("primary", S.Paused);
  $("#nPos").textContent = b.Positions?.length || "";
  const ready = (S.Results || []).filter((r) => r.Ready).length;
  $("#nCand").textContent = ready || "";
}

// ------------------------------------------------------------ pages
function render() {
  if (!S) return;
  document.querySelectorAll("#nav a").forEach((a) => a.classList.toggle("active", a.dataset.page === page));
  const el = $("#page");
  const f = { overview, positions, candidates, trades, settings, system }[page] || overview;
  const act = document.activeElement, fid = act && act.id, sel = fid && act.selectionStart;
  el.innerHTML = f();
  if (fid && $("#" + fid)) { const n = $("#" + fid); n.focus(); if (sel != null) n.setSelectionRange(sel, sel); }
  if (page === "settings") bindSettings();
}

function kpis() {
  const b = S.Book;
  const gain = b.Start ? (100 * (b.Equity / b.Start - 1)) : 0;
  const closed = b.Wins + b.Losses;
  const wr = closed ? Math.round((100 * b.Wins) / closed) + " %" : "–";
  const open = b.Positions || [];
  const invested = open.reduce((s, p) => s + p.Left * p.Mark, 0);
  return `<div class="cards">
    <div class="card"><div class="k">Virtueller Kontowert</div><div class="v">${usd(b.Equity)}</div><div class="s ${cls(gain)}">${pct(gain)} seit Start (${usd(b.Start)})</div></div>
    <div class="card"><div class="k">Realisierter Gewinn</div><div class="v ${cls(b.Realized)}">${usd(b.Realized)}</div><div class="s muted">nach Slippage &amp; Gebühren</div></div>
    <div class="card"><div class="k">Freies Cash</div><div class="v">${usd(b.Cash)}</div><div class="s muted">${usd(invested)} in Positionen</div></div>
    <div class="card"><div class="k">Offene Positionen</div><div class="v">${open.length} / ${S.Cfg.max_offene_positionen}</div><div class="s muted">${b.Halt ? '<span class="neg">Tagesstopp aktiv</span>' : "Tagesstopp nicht aktiv"}</div></div>
    <div class="card"><div class="k">Trefferquote</div><div class="v">${wr}</div><div class="s muted">${b.Wins} Gewinner / ${b.Losses} Verlierer</div></div>
  </div>`;
}

function chart(points, start) {
  if (!points || points.length < 2) return `<div class="empty">Der Verlauf erscheint nach den ersten Scans.</div>`;
  const W = 900, H = 240, P = { l: 58, r: 12, t: 12, b: 24 };
  const xs = points.map((p) => new Date(p.At).getTime()), ys = points.map((p) => p.Equity);
  let lo = Math.min(...ys, start), hi = Math.max(...ys, start);
  if (hi - lo < 1) { lo -= 0.5; hi += 0.5; }
  const pad = (hi - lo) * 0.08; lo -= pad; hi += pad;
  const x0 = xs[0], x1 = xs[xs.length - 1] || x0 + 1;
  const X = (t) => P.l + ((t - x0) / (x1 - x0 || 1)) * (W - P.l - P.r);
  const Y = (v) => P.t + (1 - (v - lo) / (hi - lo)) * (H - P.t - P.b);
  const line = points.map((p, i) => `${i ? "L" : "M"}${X(xs[i]).toFixed(1)},${Y(p.Equity).toFixed(1)}`).join("");
  const area = `${line}L${X(x1).toFixed(1)},${H - P.b}L${X(x0).toFixed(1)},${H - P.b}Z`;
  const up = ys[ys.length - 1] >= start;
  const col = up ? "#22c55e" : "#ef4444";
  const ticks = [lo + pad, (lo + hi) / 2, hi - pad].map((v) => `<text x="${P.l - 8}" y="${Y(v) + 4}" text-anchor="end">${usd(v)}</text><line x1="${P.l}" x2="${W - P.r}" y1="${Y(v)}" y2="${Y(v)}" stroke="rgba(148,163,184,.08)"/>`).join("");
  const fmt = (t) => new Date(t).toLocaleString("de-CH", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });
  return `<svg class="chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">
    <defs><linearGradient id="g" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${col}" stop-opacity=".28"/><stop offset="1" stop-color="${col}" stop-opacity="0"/></linearGradient></defs>
    ${ticks}
    <line x1="${P.l}" x2="${W - P.r}" y1="${Y(start)}" y2="${Y(start)}" stroke="#8b98ad" stroke-dasharray="4 4" stroke-opacity=".6"/>
    <path d="${area}" fill="url(#g)"/><path d="${line}" fill="none" stroke="${col}" stroke-width="2" vector-effect="non-scaling-stroke"/>
    <text x="${P.l}" y="${H - 6}">${fmt(x0)}</text><text x="${W - P.r}" y="${H - 6}" text-anchor="end">${fmt(x1)}</text>
  </svg>`;
}

function stageText(p) {
  return p.Stage === 0 ? '<span class="tag buy">Voll investiert</span>' : p.Stage === 1 ? '<span class="tag paper">½ verkauft · Trailing</span>' : '<span class="tag paper">¼ übrig · Trailing</span>';
}

function monitorText(p) {
  if (p.Manual) return '<span class="warn">Wird geschlossen …</span>';
  if (p.DevSignal) return `<span class="neg">Exit: ${esc(p.DevSignal)}</span>`;
  if (!p.MonitorOK) return '<span class="neg">Unterbrochen</span>';
  return `<span class="muted">${esc(p.MonitorNote || "–")}</span>`;
}

function posTable(list, full) {
  if (!list.length) return `<div class="empty">Keine offenen Paper-Positionen. Der Bot kauft, sobald ein Pool alle Regeln besteht.</div>`;
  const rows = list.map((p) => {
    const ch = p.Entry ? 100 * (p.Mark / p.Entry - 1) : 0;
    const val = p.Left * p.Mark;
    const stopDist = p.Mark ? 100 * (p.Stop / p.Mark - 1) : 0;
    return `<tr>
      <td><a href="${gt(p.Pool)}" target="_blank" rel="noopener">${esc(p.Name)}</a><div class="small muted">${ago(p.Opened)} · Score ${p.Score}</div></td>
      <td class="r">${price(p.Entry)}</td>
      <td class="r">${price(p.Mark)}<div class="small muted">${ago(p.MarkAt)}</div></td>
      <td class="r ${cls(ch)}"><b>${pct(ch)}</b></td>
      <td class="r">${usd(val)}${p.PNL ? `<div class="small ${cls(p.PNL)}">realisiert ${usd(p.PNL)}</div>` : ""}</td>
      <td class="r">${price(p.Stop)}<div class="small muted">${pct(stopDist)}</div></td>
      <td>${stageText(p)}${p.Note ? `<div class="small warn">${esc(p.Note)}</div>` : ""}</td>
      ${full ? `<td>${monitorText(p)}<div class="small muted">Liquidität ${big(p.Liq)} (Einstieg ${big(p.EntryLiq)})</div></td>` : ""}
      <td class="r"><button class="btn sm danger" data-close="${esc(p.Mint)}" data-name="${esc(p.Name)}" ${p.Manual ? "disabled" : ""}>Schliessen</button></td>
    </tr>`;
  }).join("");
  return `<div class="scroll"><table><thead><tr><th>Token</th><th class="r">Einstieg</th><th class="r">Kurs</th><th class="r">G/V</th><th class="r">Wert</th><th class="r">Stop</th><th>Stufe</th>${full ? "<th>Dev-Monitor</th>" : ""}<th></th></tr></thead><tbody>${rows}</tbody></table></div>`;
}

function fillTable(fills, n) {
  const list = [...(fills || [])].reverse().slice(0, n);
  if (!list.length) return `<div class="empty">Noch keine Paper-Ausführungen.</div>`;
  return `<div class="scroll"><table><thead><tr><th>Zeit</th><th>Token</th><th>Seite</th><th class="r">Kurs</th><th class="r">Betrag</th><th class="r">G/V netto</th><th>Grund</th></tr></thead><tbody>${list.map((f) => `<tr>
    <td class="small">${time(f.Time)}</td><td>${esc(f.Name)}</td>
    <td>${f.Side === "Kauf" ? '<span class="tag buy">Kauf</span>' : '<span class="tag paper">Verkauf</span>'}</td>
    <td class="r">${price(f.Price)}</td><td class="r">${usd(Math.abs(f.Net))}</td>
    <td class="r ${cls(f.PNL)}">${f.Side === "Verkauf" ? usd(f.PNL) : ""}</td>
    <td class="small muted">${esc(f.Reason)}</td></tr>`).join("")}</tbody></table></div>`;
}

function overview() {
  const b = S.Book;
  const warn = !S.Cfg.paper_modus ? `<div class="banner warn-bg">Paper-Modus ist ausgeschaltet: der Bot beobachtet nur. Einschalten unter <a href="#settings">Einstellungen</a>.</div>` : "";
  return `${warn}${kpis()}
  <div class="panel"><div class="panel-h"><h3>Kontowert</h3><span class="small muted">gestrichelt = Startkapital</span></div>${chart(b.Curve, b.Start)}</div>
  <div class="panel"><div class="panel-h"><h3>Offene Positionen</h3><a href="#positions" class="small">Details →</a></div>${posTable(b.Positions || [], false)}</div>
  <div class="panel"><div class="panel-h"><h3>Letzte Ausführungen</h3><a href="#trades" class="small">Alle Trades →</a></div>${fillTable(b.Fills, 6)}</div>`;
}

function positions() {
  const c = S.Cfg;
  return `<h2>Positionen</h2><p class="muted">Kurse etwa minütlich von GeckoTerminal. Ein Stop wird zum ersten danach beobachteten Kurs gebucht.</p>
  <div class="panel">${posTable(S.Book.Positions || [], true)}</div>
  <div class="panel"><h3>Ausstiegsregeln</h3><ul class="small muted">
    <li>Stop −${c.stop_loss_prozent} % vom Einstieg; nach einem Stop kein Wiedereinstieg in denselben Token.</li>
    <li>${c.teilverkauf1_anteil_prozent} % Verkauf bei +${c.teilverkauf1_ab_gewinn_prozent} %${c.stop_auf_einstieg_nach_teilverkauf1 ? ", Stop danach mindestens auf Einstand" : ""}; ${c.teilverkauf2_anteil_prozent} % bei +${c.teilverkauf2_ab_gewinn_prozent} %.</li>
    <li>Nach dem ersten Teilverkauf: Trailing-Stop ${c.trailing_stop_prozent} % unter dem Höchstkurs.</li>
    <li>Rug-Schutz: Ausstieg, wenn die Pool-Liquidität um ${c.ausstieg_bei_liquiditaetsverlust_prozent} % fällt.${c.zeitstopp_stunden_ohne_teilverkauf ? ` Zeitstopp nach ${c.zeitstopp_stunden_ohne_teilverkauf} h ohne Teilverkauf.` : ""}</li>
    <li>${S.Cfg.birdeye_gesetzt ? `Dev-Monitor: Ausstieg, wenn der Creator ${c.ausstieg_bei_dev_verkauf_prozent} % seines Bestands abgibt.` : "Dev-Monitor nur mit Birdeye-Key (System → Einstellungen)."}</li>
  </ul></div>`;
}

function statusTag(r) {
  if (r.Rule === "PAPER") return `<span class="tag paper">Gekauft</span>`;
  if (r.Ready && (r.Rule === "JUDGE" || r.Rule === "STAGER")) return `<span class="tag open">Wartet</span>`;
  if (r.Ready && r.Rule === "AUDIT") return `<span class="tag no">Audit</span>`;
  if (r.Ready) return `<span class="tag open">Bereit</span>`;
  return `<span class="tag no">R${esc(r.Rule)}</span>`;
}

function candidates() {
  const all = S.Results || [];
  const q = candSearch.toLowerCase();
  const list = all.filter((r) => {
    if (candFilter === "ready" && !r.Ready) return false;
    if (candFilter === "blocked" && r.Ready) return false;
    return !q || (r.Pool.Name + r.Pool.Mint + r.Pool.Address).toLowerCase().includes(q);
  });
  const nReady = all.filter((r) => r.Ready).length;
  const chip = (k, t) => `<button class="chip ${candFilter === k ? "on" : ""}" data-filter="${k}">${t}</button>`;
  const rows = list.map((r) => {
    const p = r.Pool, id = p.Address, ex = open.has(id);
    const ratio = p.SellsH1 ? (p.BuysH1 / p.SellsH1).toFixed(2) : p.BuysH1 ? "∞" : "–";
    return `<tr class="rowx" data-row="${esc(id)}">
      <td><a href="${gt(id)}" target="_blank" rel="noopener">${esc(p.Name)}</a><div class="small muted">${p.Mint ? `<a href="${sx(p.Mint)}" target="_blank" rel="noopener">${short(p.Mint)}</a>` : "Mint unbekannt"} · ${esc(p.Dex || "")}</div></td>
      <td class="r">${p.HasLiquidity ? big(p.Liquidity) : "–"}</td>
      <td class="r">${age(p.Created)}</td>
      <td class="r">${big(p.VolumeH1)}<div class="small muted">${p.BuysH1} K / ${p.SellsH1} V · ${ratio}</div></td>
      <td>${esc(p.MintStatus)}<div class="small muted">Freeze: ${esc(p.FreezeStatus)}</div></td>
      <td class="r">${r.Score ? `${r.Score}<div class="bar"><i style="width:${r.Score}%"></i></div>` : "–"}</td>
      <td>${statusTag(r)} <span class="small">${esc(r.Reason)}</span>
        ${ex ? `<ul class="gates">${(r.Gates || []).map((g) => `<li><b>R${esc(g.Rule)}</b><span class="tag ${g.Status === "Ja" ? "ok" : g.Status === "Nein" ? "no" : "open"}">${esc(g.Status)}</span><span>${esc(g.Detail)}</span></li>`).join("")}</ul>` : `<div class="small muted">▸ Details</div>`}
      </td></tr>`;
  }).join("");
  return `<h2>Kandidaten</h2><p class="muted">Neue Solana-Pools aus dem letzten Scan, nach Liquidität sortiert. Zeile anklicken für alle Prüfregeln.</p>
  <div class="panel"><div class="panel-h">
    <div class="chips">${chip("all", `Alle (${all.length})`)}${chip("ready", `Regeln bestanden (${nReady})`)}${chip("blocked", `Gesperrt (${all.length - nReady})`)}</div>
    <div style="min-width:240px"><input id="candSearch" placeholder="Name oder Adresse suchen" value="${esc(candSearch)}"></div>
  </div>
  ${list.length ? `<div class="scroll"><table><thead><tr><th>Pool</th><th class="r">Liquidität</th><th class="r">Alter</th><th class="r">Aktivität 1 h</th><th>Mint</th><th class="r">Score</th><th>Status</th></tr></thead><tbody>${rows}</tbody></table></div>` : `<div class="empty">Keine Pools für diesen Filter.</div>`}
  </div>
  <div class="panel small muted">R1 Liquidität · R2 Pool-Alter · R3 Top-10/Dev-Anteil (Audit) · R4 Mint-Autorität · R5 Handelsaktivität · R6 Freeze/Token-2022 · R7 Dev-Monitor · Score ab ${S.Cfg.min_score}</div>`;
}

function trades() {
  const b = S.Book;
  const sells = (b.Fills || []).filter((f) => f.Side === "Verkauf");
  const best = sells.reduce((m, f) => (f.PNL > (m?.PNL ?? -Infinity) ? f : m), null);
  const worst = sells.reduce((m, f) => (f.PNL < (m?.PNL ?? Infinity) ? f : m), null);
  const reports = [...(b.Reports || [])].reverse();
  return `<h2>Trades</h2><p class="muted">Alle simulierten Ausführungen inklusive 3 % Slippage und Gebühren.</p>
  <div class="cards">
    <div class="card"><div class="k">Ausführungen</div><div class="v">${(b.Fills || []).length}</div></div>
    <div class="card"><div class="k">Bester Verkauf</div><div class="v pos">${best ? usd(best.PNL) : "–"}</div><div class="s muted">${best ? esc(best.Name) : ""}</div></div>
    <div class="card"><div class="k">Schlechtester Verkauf</div><div class="v neg">${worst ? usd(worst.PNL) : "–"}</div><div class="s muted">${worst ? esc(worst.Name) : ""}</div></div>
  </div>
  <div class="panel"><div class="panel-h"><h3>Ausführungen</h3><div class="actions"><a class="btn sm" href="/export/Paper-Trades.csv">⇩ Trades als CSV</a><a class="btn sm" href="/export/Pruefjournal.csv">⇩ Prüfjournal als CSV</a></div></div>${fillTable(b.Fills, 500)}</div>
  <div class="panel"><h3>Berichte 08:00 / 20:00 UTC</h3>${reports.length ? `<table><thead><tr><th>Zeit</th><th class="r">Kontowert</th><th class="r">Ausführungen</th><th class="r">W/L</th><th>Häufigste Sperrgründe</th></tr></thead><tbody>${reports.map((r) => `<tr><td>${time(r.At)}</td><td class="r">${usd(r.Equity)}</td><td class="r">${r.Trades}</td><td class="r">${r.Wins}/${r.Losses}</td><td class="small muted">${esc((r.Top || []).join(" · "))}</td></tr>`).join("")}</tbody></table>` : `<div class="empty">Berichte entstehen, wenn der Bot um 08:00 oder 20:00 UTC läuft.</div>`}</div>`;
}

// ------------------------------------------------------------ settings
const FIELDS = [
  ["Konto", [
    ["startkapital_usd", "Startkapital", "USD", "Gilt nach «Konto zurücksetzen»."],
    ["positionsgroesse_prozent", "Grösse je Einstieg", "%", "Anteil vom aktuellen Kontowert."],
    ["max_offene_positionen", "Max. offene Positionen", ""],
    ["max_einstiege_pro_stunde", "Max. Einstiege pro Stunde", ""],
    ["tagesverlust_stopp_prozent", "Tagesverlust-Stopp", "%", "Keine neuen Käufe bis 00:00 UTC."],
  ]],
  ["Ausstieg", [
    ["stop_loss_prozent", "Stop-Loss", "%"],
    ["teilverkauf1_ab_gewinn_prozent", "1. Teilverkauf ab Gewinn", "%"],
    ["teilverkauf1_anteil_prozent", "1. Teilverkauf Anteil", "%"],
    ["teilverkauf2_ab_gewinn_prozent", "2. Teilverkauf ab Gewinn", "%"],
    ["teilverkauf2_anteil_prozent", "2. Teilverkauf Anteil", "%"],
    ["trailing_stop_prozent", "Trailing-Stop nach 1. Teilverkauf", "%", "Abstand zum Höchstkurs."],
    ["stop_auf_einstieg_nach_teilverkauf1", "Stop nach 1. Teilverkauf mindestens auf Einstand", "bool"],
    ["ausstieg_bei_liquiditaetsverlust_prozent", "Rug-Schutz: Ausstieg bei Liquiditätsverlust", "%", "0 = aus."],
    ["zeitstopp_stunden_ohne_teilverkauf", "Zeitstopp ohne Teilverkauf", "h", "0 = aus."],
    ["ausstieg_bei_dev_verkauf_prozent", "Ausstieg, wenn Dev Bestand abgibt", "%", "Nur mit Birdeye-Key."],
    ["wiedereinstieg_nach_gewinn_erlaubt", "Wiedereinstieg nach Gewinn-Trade erlauben", "bool"],
  ]],
  ["Filter (vor dem Audit)", [
    ["min_liquiditaet_usd", "Min. Pool-Liquidität", "USD"],
    ["min_pool_alter_minuten", "Min. Pool-Alter", "min"],
    ["max_pool_alter_stunden", "Max. Pool-Alter", "h"],
    ["min_volumen_1h_usd", "Min. Volumen 1 h", "USD"],
    ["min_kaeufe_1h", "Min. Käufe 1 h", ""],
    ["min_kauf_verkauf_verhaeltnis_1h", "Min. Käufe/Verkäufe 1 h", "×"],
    ["max_kursanstieg_1h_prozent", "Max. Kursanstieg 1 h", "%", "Überhitzte Pools auslassen. 0 = aus."],
  ]],
  ["Audit & Score", [
    ["max_top10_anteil_prozent", "Max. Anteil Top-10-Wallets", "%"],
    ["max_dev_anteil_prozent", "Max. Dev-Anteil", "%", "Nur mit Birdeye-Key."],
    ["min_score", "Mindest-Score", "/100"],
    ["max_audits_pro_scan", "Max. Audits pro Scan", "", "Schont die kostenlosen APIs."],
    ["birdeye_pflicht", "Nur mit Birdeye-Audit handeln", "bool"],
  ]],
  ["Simulation", [
    ["slippage_prozent_je_seite", "Slippage je Seite", "%"],
    ["gebuehr_prozent", "Gebühr", "%"],
    ["gebuehr_fix_usd", "Fixe Kosten je Ausführung", "USD"],
    ["min_liquiditaet_fuer_verkauf_usd", "Min. Liquidität für einen Verkauf", "USD"],
    ["preiseinfluss_simulieren", "Preiseinfluss nach Pool-Grösse simulieren", "bool"],
  ]],
  ["Technik", [
    ["paper_modus", "Paper-Modus (virtuelle Käufe)", "bool", "Aus = nur beobachten."],
    ["scan_intervall_sekunden", "Scan-Intervall", "s"],
    ["gecko_seiten", "GeckoTerminal-Seiten je Scan", ""],
    ["solana_rpc_url", "Solana-RPC-Adresse", "text", "Eigener RPC (z. B. Helius) falls der öffentliche oft ausfällt."],
    ["birdeye_api_key", "Birdeye-API-Key (optional)", "secret"],
    ["dashboard_port", "Dashboard-Port", "", "Gilt nach Neustart des Programms."],
  ]],
];

function field([k, label, unit, hint]) {
  const v = S.Cfg[k];
  const h = hint ? `<div class="hint">${esc(hint)}</div>` : "";
  if (unit === "bool") return `<div class="field check"><input type="checkbox" id="f_${k}" data-k="${k}" ${v ? "checked" : ""}><label for="f_${k}">${esc(label)}${h}</label></div>`;
  if (unit === "secret") {
    const set = S.Cfg.birdeye_gesetzt;
    return `<div class="field"><label for="f_${k}">${esc(label)}</label><input type="password" id="f_${k}" data-k="${k}" autocomplete="off" placeholder="${set ? "gesetzt · leer lassen = behalten" : "nicht gesetzt"}">
      <div class="hint">${set ? `Aktiv. <a href="#" id="delKey">Key entfernen</a>` : "Ohne Key: Top-10 per Solana-RPC, kein Dev-Monitor."} Lokal gespeichert, nie angezeigt. Kein Wallet-Schlüssel.</div></div>`;
  }
  const type = unit === "text" ? "text" : "number";
  return `<div class="field"><label for="f_${k}">${esc(label)}</label><div class="unit"><input type="${type}" step="any" id="f_${k}" data-k="${k}" value="${esc(v)}">${unit && unit !== "text" ? `<span>${esc(unit)}</span>` : ""}</div>${h}</div>`;
}

function settings() {
  return `<h2>Einstellungen</h2><p class="muted">Änderungen gelten ab dem nächsten Scan. Ungültige Werte werden auf den erlaubten Bereich begrenzt.</p>
  <form id="settingsForm">${FIELDS.map(([g, fs]) => `<div class="panel"><h3 style="margin-bottom:12px">${esc(g)}</h3><div class="form">${fs.map(field).join("")}</div></div>`).join("")}
  <div class="sticky-save"><button class="btn primary" type="submit">Speichern</button><button class="btn" type="button" id="undo">Verwerfen</button><span class="small muted" id="saveMsg"></span></div></form>`;
}

function bindSettings() {
  const form = $("#settingsForm");
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const out = {};
    form.querySelectorAll("[data-k]").forEach((el) => {
      const k = el.dataset.k;
      if (el.type === "checkbox") out[k] = el.checked;
      else if (el.type === "number") out[k] = Number(el.value);
      else out[k] = el.value.trim();
    });
    try {
      S.Cfg = await post("/api/settings", out);
      toast("Einstellungen gespeichert");
      render();
    } catch (err) { $("#saveMsg").textContent = err.message; }
  });
  $("#undo").addEventListener("click", () => render());
  const del = $("#delKey");
  if (del) del.addEventListener("click", async (e) => {
    e.preventDefault();
    S.Cfg = await post("/api/settings", { birdeye_loeschen: true });
    toast("Birdeye-Key entfernt");
    render();
  });
}

// ------------------------------------------------------------ system
function system() {
  const c = S.Cfg;
  return `<h2>System &amp; Logs</h2>
  <div class="grid2">
    <div class="panel"><h3>Status</h3><div class="kv" style="margin-top:10px">
      <span>Zustand</span><b>${S.Paused ? "Einstiege pausiert" : "Aktiv"}</b>
      <span>Letzter Scan</span><b>${time(S.At)}</b>
      <span>Meldung</span><b>${esc(S.Status)}</b>
      <span>Datenquellen</span><b>${esc(S.Source)}</b>
      <span>Marktdaten</span><b>GeckoTerminal (kostenlos, ohne Key)</b>
      <span>Solana-RPC</span><b class="mono">${esc(c.solana_rpc_url)}</b>
      <span>RPC-Slot</span><b>${S.Slot || "–"}</b>
      <span>Datenordner</span><b class="mono">${esc(S.DataDir)}</b>
    </div></div>
    <div class="panel"><h3>Programm</h3>
      <div style="display:grid;gap:10px;margin-top:12px">
        ${S.CanAuto ? `<label class="field check"><input type="checkbox" id="auto" ${S.Autostart ? "checked" : ""}><span>Mit Windows starten<div class="hint">Startet im Hintergrund ohne Browser. Keine Adminrechte nötig.</div></span></label>` : ""}
        <button class="btn" id="btnFolder">📁 Datenordner öffnen</button>
        <button class="btn danger" id="btnReset">Paper-Konto zurücksetzen</button>
        <div class="small muted">Beenden: Rechtsklick auf das Symbol unten rechts in der Taskleiste → Beenden.</div>
      </div>
    </div>
  </div>
  <div class="panel"><div class="panel-h"><h3>Protokoll</h3><span class="small muted">auch in bot.log im Datenordner</span></div>
    <div class="log mono">${[...(S.Logs || [])].reverse().map((l) => `<div><span class="muted">${time(l.At)}</span>  ${esc(l.Msg)}</div>`).join("") || '<div class="muted">Noch keine Einträge.</div>'}</div></div>`;
}

// ------------------------------------------------------------ events
document.addEventListener("click", async (e) => {
  const t = e.target.closest("button, [data-row], [data-filter]");
  if (!t) return;
  try {
    if (t.dataset.close) {
      if (!confirm(`${t.dataset.name} zum nächsten beobachteten Kurs virtuell verkaufen?`)) return;
      await post("/api/close/" + encodeURIComponent(t.dataset.close));
      toast("Position wird geschlossen …");
      setTimeout(refresh, 1500);
    } else if (t.dataset.filter) {
      candFilter = t.dataset.filter; render();
    } else if (t.dataset.row && !e.target.closest("a")) {
      const id = t.dataset.row;
      open.has(id) ? open.delete(id) : open.add(id);
      render();
    } else if (t.id === "btnScan") {
      await post("/api/scan"); toast("Scan gestartet"); setTimeout(refresh, 800);
    } else if (t.id === "btnPause") {
      await post(S.Paused ? "/api/resume" : "/api/pause");
      toast(S.Paused ? "Einstiege fortgesetzt" : "Neue Einstiege pausiert");
      setTimeout(refresh, 400);
    } else if (t.id === "btnFolder") {
      await post("/api/folder");
    } else if (t.id === "btnReset") {
      if (!confirm(`Paper-Konto auf ${usd(S.Cfg.startkapital_usd)} zurücksetzen? Alle Positionen und Trades werden gelöscht.`)) return;
      await post("/api/reset"); toast("Konto zurückgesetzt"); setTimeout(refresh, 600);
    }
  } catch (err) { toast("Fehler: " + err.message); }
});

document.addEventListener("change", async (e) => {
  if (e.target.id === "auto") {
    try { await post("/api/autostart?on=" + e.target.checked); toast(e.target.checked ? "Autostart aktiviert" : "Autostart deaktiviert"); }
    catch (err) { toast("Fehler: " + err.message); e.target.checked = !e.target.checked; }
  }
});

document.addEventListener("input", (e) => {
  if (e.target.id === "candSearch") {
    candSearch = e.target.value;
    render();
  }
});

function route() {
  page = (location.hash || "#overview").slice(1);
  render();
  window.scrollTo(0, 0);
}
window.addEventListener("hashchange", route);
route();
refresh();
setInterval(refresh, 4000);
setInterval(() => S && renderTop(), 1000);
