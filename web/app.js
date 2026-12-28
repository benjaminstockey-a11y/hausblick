'use strict';
const KEY = document.querySelector('meta[name=sitzung]').content;
const $ = s => document.querySelector(s);

// el('button.haupt', {onclick}, 'Text', kind, …) – Texte kommen nie als HTML in die Seite.
function el(tag, attr, ...kinder) {
  const [t, ...kl] = tag.split('.');
  const e = document.createElement(t);
  if (kl.length) e.className = kl.join(' ');
  if (t === 'button') e.type = 'button';
  for (const [k, v] of Object.entries(attr || {})) {
    if (k.startsWith('on')) e[k] = v;
    else if (v === true) e.setAttribute(k, '');
    else if (v !== false && v != null) e.setAttribute(k, v);
  }
  e.append(...kinder.flat().filter(x => x != null && x !== false));
  return e;
}

// Symbole: feste Zeichnungen aus dem Programm, keine fremden Daten.
const SYMBOLE = {
  start: '<path d="M7 4l13 8-13 8z"/>',
  neu: '<path d="M20 11a8 8 0 1 0-2.3 6.3"/><path d="M20 5v6h-6"/>',
  regler: '<path d="M4 7h9M19 7h1M4 17h1M11 17h9"/><circle cx="16" cy="7" r="2.6"/><circle cx="8" cy="17" r="2.6"/>',
  glocke: '<path d="M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 1.5h-15z"/><path d="M10 21h4"/>',
  schild: '<path d="M12 3.5l7 2.5v5.5c0 4.3-2.9 7.4-7 9-4.1-1.6-7-4.7-7-9V6z"/><path d="M9 12l2.2 2.2L15.3 10"/>',
  foto: '<path d="M4 8h3.5L9 5.5h6L16.5 8H20v11H4z"/><circle cx="12" cy="13.2" r="3.3"/>',
  ton: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5z"/><path d="M15.5 9.2a4 4 0 0 1 0 5.6M18 6.7a7.5 7.5 0 0 1 0 10.6"/>',
  stumm: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5z"/><path d="M16 9.5l5 5M21 9.5l-5 5"/>',
  telefon: '<path d="M6 4h3.2l1.6 4.2-2 1.5a11 11 0 0 0 5.5 5.5l1.5-2L20 14.8V18a2 2 0 0 1-2.2 2A16 16 0 0 1 4 6.2 2 2 0 0 1 6 4z"/>',
  voll: '<path d="M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5"/>',
  zu: '<path d="M6 6l12 12M18 6L6 18"/>',
};
function symbol(name) { const t = document.createElement('template'); t.innerHTML = '<svg class="i" viewBox="0 0 24 24" aria-hidden="true">' + SYMBOLE[name] + '</svg>'; return t.content.firstChild; }
function beschrifte(b, name, text) { b.replaceChildren(symbol(name)); b.title = text; b.setAttribute('aria-label', text); return b; }
const symbolKnopf = (name, text, onclick, hidden) => beschrifte(el('button.symbol', {onclick, hidden}), name, text);

async function ruf(weg, daten, methode, abbruch) {
  let r;
  try {
    r = await fetch('/api/' + weg, {method: methode || (daten ? 'POST' : 'GET'), headers: {'X-Key': KEY, 'Content-Type': 'application/json'}, body: daten ? JSON.stringify(daten) : undefined, signal: abbruch});
  } catch (f) {
    if (f.name === 'AbortError') throw f;
    throw new Error('HausBlick läuft nicht mehr. Schließe das Fenster und öffne das Programm neu.'); }
  if (r.status === 403) { location.reload(); return new Promise(() => {}); }
  const j = await r.json();
  if (!j.ok) { const f = new Error(j.fehler); f.abgemeldet = j.abgemeldet; throw f; }
  return j.daten;
}
const warte = ms => new Promise(r => setTimeout(r, ms));
let stand = {};

/* ---------- Kameras ---------- */
const kacheln = new Map();
const kBereich = $('#kameras');

class Kachel {
  constructor(k) {
    this.start = el('button.start', {onclick: () => this.live()}, el('span', null, symbol('start')));
    this.bild = el('img', {alt: '', hidden: true});
    this.kein = el('p.kein', null, 'Noch kein Standbild');
    this.bild.onload = () => { this.bild.hidden = false; this.kein.hidden = true; };
    this.bild.onerror = () => { this.bild.hidden = true; this.kein.hidden = false; };
    this.name = el('h2'); this.info = el('small');
    this.neu = symbolKnopf('foto', 'Neues Standbild aufnehmen', () => this.knips());
    this.ton = symbolKnopf('stumm', 'Ton einschalten', () => { this.behalten(); this.video.muted = !this.video.muted; this.tonText(); }, true);
    this.voll = symbolKnopf('voll', 'Vollbild', () => { this.behalten(); return document.fullscreenElement ? document.exitFullscreen() : this.e.requestFullscreen(); }, true);
    this.bleib = el('button.neben', {hidden: true, onclick: () => this.behalten()}, 'Weiter ansehen');
    this.halt = el('button.neben', {hidden: true, onclick: () => this.stopp()}, 'Beenden');
    this.sicht = el('div.sicht', null, this.bild, this.kein, this.start);
    this.e = el('article.kamera', null, this.sicht,
      el('div.fuss', null, el('div.titel', null, this.name, this.info), el('div.knoepfe', null, this.neu, this.bleib, this.ton, this.voll, this.halt)));
    this.lauf = 0;
    this.setze(k);
  }
  setze(k) {
    this.k = k;
    this.name.textContent = k.name;
    this.start.setAttribute('aria-label', 'Livebild ' + k.name + ' starten');
    this.info.textContent = !k.online ? 'Offline' : k.akku === 'low' ? 'Batterie schwach' : bildZeit(k.thumb);
    this.info.className = !k.online || k.akku === 'low' ? 'warn' : '';
    if (k.thumb && k.thumb !== this.thumb) {
      this.thumb = k.thumb;
      this.bild.src = '/api/kamera/standbild?id=' + encodeURIComponent(k.id) + '&key=' + KEY + '&v=' + encodeURIComponent(k.thumb);
    }
  }
  lage(...inhalt) { this.lageE?.remove(); this.lageE = null; if (inhalt.length) this.sicht.append(this.lageE = el('div.lage', {role: 'status'}, ...inhalt)); }
  tonText() { const an = this.video?.muted === false; beschrifte(this.ton, an ? 'ton' : 'stumm', an ? 'Ton ausschalten' : 'Ton einschalten'); }
  modus(an) {
    this.e.classList.toggle('live', an);
    document.querySelector('main').classList.toggle('mitLive', esLaeuftLive());
    this.start.hidden = an; this.neu.hidden = an; this.halt.hidden = !an;
    if (!an) this.ton.hidden = this.voll.hidden = true;
  }
  // Bewegung erkannt: Livebild oben zeigen, nach einer Minute von selbst beenden (schont die Batterie).
  // Tür geöffnet: nur 20 Sekunden, danach wieder das Standbild. Ein laufendes Livebild bleibt, wie es ist.
  bewegung(zeit, klingel, tuer) {
    if (tuer && (this.startet || this.player)) return;
    if (!tuer && !klingel && this.tuer && (this.player || this.startet)) return;
    this.klingel = !!klingel; this.tuer = !!tuer;
    this.zeit = new Date(zeit).toLocaleTimeString('de-DE', {hour: '2-digit', minute: '2-digit'});
    this.e.classList.add('vorn');
    if (this.startet) return;
    if (this.player) { this.markieren(); if (this.vonSelbst) this.frist(); if (this.klingel && this.video?.currentTime > 0) fingerBeimKlingeln(this); return; }
    this.live(false, true);
  }
  frist() {
    clearTimeout(this.schluss);
    this.bleib.hidden = false;
    if (this.tuer) { this.schluss = setTimeout(() => this.stopp(), 20000); return; }
    this.schluss = setTimeout(() => { this.lauf++; this.aus(); this.pause(!this.zeit ? 'Das Livebild wurde beendet, um die Batterie zu schonen.' : (this.klingel ? 'Es hat um ' + this.zeit + ' Uhr geklingelt' : 'Bewegung um ' + this.zeit + ' Uhr') + '. Das Livebild wurde beendet, um die Batterie zu schonen.'); tuerZurueck(); }, this.klingel ? 120000 : 60000);
  }
  // Schnellzugriff vom Handy: Livebild der Türklingel zeigen, sobald es da ist nach dem Finger fragen.
  blick() {
    this.klingel = true; this.e.classList.add('vorn');
    if (this.startet) return;
    if (this.player) { fingerBeimKlingeln(this); return; }
    this.live(false, true);
  }
  behalten() { clearTimeout(this.schluss); this.vonSelbst = false; this.bleib.hidden = true; }
  markieren() {
    this.marke?.remove();
    this.sicht.append(this.marke = el('span.zeichen' + (this.zeit ? '.bewegt' : ''), null, this.zeit ? 'Live, ' + (this.klingel ? 'geklingelt um ' : this.tuer ? 'Tür geöffnet um ' : 'Bewegung um ') + this.zeit : 'Live'));
  }
  erkannt(namen) { if (this.marke) this.marke.textContent = namen.join(' und ') + ' erkannt'; }
  pause(text, ohneTon) {
    this.lage(el('p', null, text), el('div', null, el('button.haupt', {onclick: () => this.live(ohneTon)}, 'Weiter ansehen'), el('button.neben', {onclick: () => this.stopp()}, 'Schließen')));
  }
  async live(ohneTon, vonSelbst) {
    this.vonSelbst = !!vonSelbst; this.startet = true;
    const lauf = ++this.lauf;
    this.modus(true);
    this.e.scrollIntoView({block: 'nearest'});
    this.lage(el('p', null, 'Kamera wird geweckt …'));
    let id;
    try { id = (await ruf('live/start?id=' + encodeURIComponent(this.k.id), {})).id; }
    catch (f) { if (lauf === this.lauf) { this.startet = false; this.fehler(f); } return; }
    if (lauf === this.lauf) this.startet = false;
    if (lauf !== this.lauf) return; // inzwischen beendet; der Server räumt nach 15 s auf
    this.video = el('video', {playsinline: true});
    this.video.muted = true;
    this.sicht.insertBefore(this.video, this.start);
    this.player = mpegts.createPlayer(
      {type: 'mpegts', isLive: true, url: location.origin + '/api/live/strom?id=' + id + '&key=' + KEY, ...(ohneTon ? {hasAudio: false} : {})},
      {enableWorker: false, enableStashBuffer: false, liveBufferLatencyChasing: true, liveBufferLatencyMaxLatency: 3, liveBufferLatencyMinRemain: .6});
    let lief = false;
    const ende = () => {
      if (lauf !== this.lauf) return;
      this.aus();
      if (!lief) return this.fehler(new Error('Von der Kamera kam kein Bild. Versuch es noch einmal.'));
      this.pause('Die Übertragung ist beendet. Blink begrenzt Livebilder auf etwa 5 Minuten.', ohneTon);
    };
    this.video.onplaying = () => { if (lauf !== this.lauf) return; lief = true; this.lage(); this.voll.hidden = false; this.ton.hidden = !!ohneTon; this.tonText(); if (!this.marke) { this.markieren(); if (this.vonSelbst) this.frist(); } if (this.klingel) fingerBeimKlingeln(this); if (!this.erkennt) { this.erkennt = true; erkenneAnTuer(this).finally(() => { this.erkennt = false; }); } };
    this.player.on(mpegts.Events.LOADING_COMPLETE, ende);
    this.player.on(mpegts.Events.ERROR, (art, was) => {
      if (lauf !== this.lauf) return;
      console.warn('Livebild', art, was);
      // Kann der Browser den Ton nicht abspielen, einmal nur mit Bild versuchen.
      if (!lief && !ohneTon && art === mpegts.ErrorTypes.MEDIA_ERROR) { this.aus(); this.live(true, this.vonSelbst); return; }
      ende();
    });
    this.player.attachMediaElement(this.video);
    this.player.load();
    this.player.play()?.catch?.(() => {});
    this.wache = setTimeout(() => { if (!lief) ende(); }, 30000);
  }
  fehler(f) {
    if (f.abgemeldet) return blinkAbgemeldet(f.message);
    this.lage(el('p', null, f.message), el('div', null, el('button.haupt', {onclick: () => this.live()}, 'Noch einmal'), el('button.neben', {onclick: () => this.stopp()}, 'Schließen')));
  }
  aus() {
    clearTimeout(this.wache); clearTimeout(this.schluss); this.bleib.hidden = true;
    if (fingerLauf?.kachel === this) fingerLauf.abbrechen(); // ohne Bild keine offene Fingerabfrage
    if (document.fullscreenElement === this.e) document.exitFullscreen();
    try { this.player?.destroy(); } catch {}
    this.player = null;
    this.video?.remove(); this.video = null;
    this.marke?.remove(); this.marke = null;
    this.ton.hidden = this.voll.hidden = true;
  }
  stopp() { if (this.zeit || this.klingel) tuerZurueck(); this.zeit = null; this.klingel = this.tuer = false; this.vonSelbst = this.startet = false; this.e.classList.remove('vorn'); this.lauf++; this.aus(); this.lage(); this.modus(false); }
  async knips() {
    this.neu.disabled = true; this.info.textContent = 'Nimmt neues Bild auf …'; this.info.className = '';
    try { await ruf('kamera/bild?id=' + encodeURIComponent(this.k.id), {}); this.thumb = null; await ladeKameras(true); }
    catch (f) { if (f.abgemeldet) return blinkAbgemeldet(f.message); this.lage(el('p', null, f.message), el('div', null, el('button.neben', {onclick: () => this.lage()}, 'Schließen'))); }
    finally { this.neu.disabled = false; this.setze(this.k); }
  }
}
// Blink nennt den Aufnahmezeitpunkt des Standbilds in der Bildadresse.
function bildZeit(thumb) {
  const m = /[?&]ts=(\d{9,11})\b/.exec(thumb || '');
  if (!m) return '';
  const d = new Date(m[1] * 1000), uhr = d.toLocaleTimeString('de-DE', {hour: '2-digit', minute: '2-digit'});
  return d.toDateString() === new Date().toDateString() ? 'Standbild von ' + uhr : 'Standbild vom ' + d.toLocaleDateString('de-DE', {day: 'numeric', month: 'numeric', year: 'numeric'}) + ', ' + uhr;
}
const esLaeuftLive = () => [...kacheln.values()].some(k => k.e.classList.contains('live'));

async function ladeKameras(frisch) {
  if (!stand.blink) return;
  let l;
  try { l = await ruf('kameras' + (frisch ? '?frisch=1' : '')); }
  catch (f) {
    if (f.abgemeldet) return blinkAbgemeldet(f.message);
    if (!kacheln.size) kBereich.replaceChildren(el('div.karte', null, el('h2', null, 'Kameras nicht erreichbar'), el('p', null, f.message), el('div', null, el('button.haupt', {onclick: () => ladeKameras(true)}, 'Noch einmal'))));
    else leiste(f.message);
    return;
  }
  if (!l.length) { kBereich.replaceChildren(el('p.leer', null, 'In diesem Blink-Konto ist keine Kamera eingerichtet.')); return; }
  kBereich.querySelectorAll(':scope > :not(.kamera)').forEach(e => e.remove());
  for (const [id, k] of kacheln) if (!l.some(x => x.id === id)) { k.stopp(); k.e.remove(); kacheln.delete(id); }
  l.sort((a, b) => !!b.haustuer - !!a.haustuer);
  for (const k of l) {
    if (kacheln.has(k.id)) kacheln.get(k.id).setze(k);
    else { const n = new Kachel(k); kacheln.set(k.id, n); kBereich.append(n.e); }
    kacheln.get(k.id).e.classList.toggle('haustuer', !!k.haustuer);
  }
  wachend = l.filter(k => k.wacht).length;
  const weg = l.filter(k => !k.online).length;
  $('#uebersicht').textContent = (l.length === 1 ? '1 Kamera' : l.length + ' Kameras') + (weg ? ', ' + weg + ' offline' : '');
  alarmKnopf();
  try { systeme = await ruf('systeme'); scharfKnopf(); } catch {}
}

/* ---------- Bewegungsalarm ---------- */
let wachend = 0;
const UNSCHARF = 'Blink meldet gerade keine Bewegungen: Schalte Blink oben scharf. Hilft das nicht, ist in der Blink-App die Bewegungserkennung der Kameras aus.';
function alarmKnopf() {
  const b = $('#alarm'), an = stand.einstellungen.bewegung;
  b.hidden = !stand.blink || stand.handy; // Meldungen überlässt das Handy der Blink-App
  b.setAttribute('aria-pressed', String(an));
  b.classList.toggle('unscharf', !wachend);
  b.replaceChildren(symbol('glocke'), 'Bewegungsalarm ' + (!an ? 'aus' : wachend ? 'an' : 'an, Blink unscharf'));
}
// Scharf/unscharf gilt für alle Blink-Systeme des Kontos.
let systeme = [];
function scharfKnopf(text) {
  const b = $('#scharf'), n = systeme.filter(s => s.scharf).length;
  b.hidden = !stand.blink || !systeme.length;
  b.className = 'still' + (n === systeme.length ? ' an' : n ? ' teils' : '');
  b.replaceChildren(symbol('schild'), text || 'Blink ' + (n === systeme.length ? 'scharf' : n ? 'teilweise scharf' : 'unscharf'));
}
async function schalte(scharf, pin) {
  await ruf('systeme/' + (scharf ? 'scharf' : 'unscharf'), {pin: pin || ''});
  await ladeKameras(true);
}
$('#scharf').onclick = async () => {
  const scharf = !systeme.every(s => s.scharf), b = $('#scharf');
  if (!scharf && stand.switchbot) {
    dialog.replaceChildren(el('div.kopf', null, el('h2', null, 'Blink unscharf schalten'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
      el('p.hinweis', null, 'Solange Blink unscharf ist, melden die Kameras keine Bewegung.'),
      stand.finger ? el('button.neben', {onclick: async e => { const k = e.currentTarget; k.disabled = true; try { await ruf('systeme/unscharf', {finger: true}); await ladeKameras(true); dialog.close(); } catch (f) { leiste(f.message); } k.disabled = false; }}, 'Mit Fingerabdruck unscharf schalten') : '',
      formular([{name: 'pin', text: 'PIN der Haustür', art: 'password', zahl: true, max: 8, klasse: 'pin'}], 'Unscharf schalten', async d => { await schalte(false, d.pin); dialog.close(); }, 'Schaltet um …'));
    dialog.showModal();
    return;
  }
  b.disabled = true; scharfKnopf('Schaltet um …');
  try { await schalte(scharf); } catch (f) { leiste(f.message); }
  b.disabled = false; scharfKnopf();
};
async function setzeEinstellung(name, wert) {
  const neu = {...stand.einstellungen, [name]: wert};
  await ruf('einstellungen', neu);
  stand.einstellungen = neu;
  alarmKnopf();
}
$('#alarm').onclick = async () => {
  try { await setzeEinstellung('bewegung', !stand.einstellungen.bewegung); } catch (f) { return leiste(f.message); }
  leiste(!stand.einstellungen.bewegung ? 'Bewegungsalarm ist aus.' : wachend ? 'Bei Bewegung öffnet sich das Livebild der Kamera.' : UNSCHARF);
};
async function bewegung(id, zeit, klingel, tuer) {
  if (!kacheln.has(id)) await ladeKameras(true);
  const k = kacheln.get(id);
  if (!k) return;
  if (klingel && dialog.open && ![...dialog.querySelectorAll('input:not([type=checkbox],[data-fest])')].some(i => i.value)) dialog.close();
  k.bewegung(zeit, klingel, tuer);
  kBereich.scrollTo({top: 0});
  if (tuer) { ladeTuer(true); return; }
  if (k.k.haustuer) tuerBereit(klingel ? 'Es klingelt. Sieh erst nach, wer da ist.' : 'Bewegung vor der Tür.');
}

function blinkAbgemeldet(text) {
  stand.blink = false; $('#uebersicht').textContent = '';
  kacheln.forEach(k => k.stopp()); kacheln.clear();
  alarmKnopf(); systeme = []; scharfKnopf();
  blinkFormular(text);
}

// formular baut Felder + Knopf; „senden“ bekommt die Werte, Fehler stehen unter den Feldern.
function formular(felder, knopf, senden, laeuft) {
  const f = el('p.fehler', {role: 'alert', hidden: true});
  const b = el('button.haupt', null, knopf); b.type = 'submit';
  const form = el('form', null, felder.map(x => el('label', null, x.text, el('input', {name: x.name, type: x.art || 'text', autocomplete: x.auto || 'off', inputmode: x.zahl && 'numeric', maxlength: x.max, class: x.klasse, value: x.wert, 'data-fest': !!x.wert, required: true, spellcheck: 'false'}))), f, b);
  form.onsubmit = async e => {
    e.preventDefault();
    b.disabled = true; b.textContent = laeuft; f.hidden = true;
    try { await senden(Object.fromEntries(new FormData(form))); }
    catch (x) { f.textContent = x.message; f.hidden = false; }
    b.disabled = false; b.textContent = knopf;
  };
  return form;
}

function blinkFormular(text) {
  kBereich.replaceChildren(el('div.karte', null, el('h2', null, 'Mit Blink anmelden'),
    text ? el('p.fehler', null, text) : '',
    el('p.hinweis', null, 'Nimm die Zugangsdaten aus deiner Blink-App. Das Passwort wird nur zum Anmelden benutzt und nicht gespeichert.'),
    formular([{name: 'email', text: 'E-Mail', art: 'email', auto: 'username'}, {name: 'passwort', text: 'Passwort', art: 'password', auto: 'current-password'}],
      'Anmelden', async d => { (await ruf('blink/login', d)).code ? codeFormular() : await blinkDa(); }, 'Meldet an …')));
}
function codeFormular() {
  kBereich.replaceChildren(el('div.karte', null, el('h2', null, 'Bestätigungscode eingeben'),
    el('p.hinweis', null, 'Blink hat dir einen Code geschickt, per SMS oder E-Mail.'),
    formular([{name: 'code', text: 'Code', zahl: true, max: 8, klasse: 'pin', auto: 'one-time-code'}], 'Bestätigen', async d => { await ruf('blink/code', d); await blinkDa(); }, 'Prüft …'),
    el('div', null, el('button.still', {onclick: () => blinkFormular()}, 'Zurück'))));
  kBereich.querySelector('input').focus();
}
async function blinkDa() { await ladeStand(); kBereich.replaceChildren(el('p.leer', null, 'Kameras werden geladen …')); await ladeKameras(true); }

/* ---------- Haustür ---------- */
const tBereich = $('#tuer');
const TEXT = {zu: 'Verriegelt', offen: 'Entriegelt', falle: 'Nur eingerastet', klemmt: 'Schloss klemmt', bewegt: 'Bewegt sich …', unbekannt: 'Zustand unbekannt'};
let schloesser = [], schloss = null, tuerLauf = 0, tuerArbeitet = false;

const RIEGEL = `<svg class="riegel" viewBox="0 0 292 104" aria-hidden="true">
<defs><linearGradient id="stahl" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#dfe5e8"/><stop offset=".5" stop-color="#a9b5bc"/><stop offset="1" stop-color="#7d8a92"/></linearGradient></defs>
<rect width="292" height="104" fill="#060c0f"/><rect width="180" height="104" fill="#1a313d"/><rect x="188" width="104" height="104" fill="#152935"/>
<rect x="188" y="33" width="60" height="38" rx="2" fill="#060c0f"/>
<g class="bolzen"><rect x="44" y="38" width="134" height="28" rx="3" fill="url(#stahl)"/></g>
<rect x="20" y="16" width="100" height="72" rx="8" fill="#2c5163"/><circle cx="70" cy="52" r="23" fill="#1a313d"/>
<g class="knauf"><rect x="64" y="32" width="12" height="40" rx="6" fill="url(#stahl)"/></g></svg>`;

function tuerAnsicht() {
  const bild = el('div'); bild.innerHTML = RIEGEL; // feste Zeichnung, keine fremden Daten
  tBereich.replaceChildren(
    el('h2', null, schloss.name),
    schloesser.length < 2 ? '' : el('div.wahl', null, schloesser.map(s => el('button.still', {'aria-pressed': String(s === schloss), onclick: () => { schloss = s; tuerAnsicht(); ladeTuer(); }}, s.name))),
    bild, el('p.zustand', {id: 'zustand', role: 'status'}, 'Wird abgefragt …'), el('p.warnung', {id: 'twarnung', role: 'alert', hidden: true}, 'Der Türsensor meldet „offen“. Sieh an der Tür nach. Ist sie zu, sitzt der Magnet am Rahmen falsch oder das Schloss muss neu kalibriert werden.'), el('dl', {id: 'angaben'}), el('div.tasten', {id: 'tasten'}), el('p.fehler', {id: 'tfehler', role: 'alert'}));
  tasten('unbekannt');
}
let zuletzt = 'unbekannt';
function zeigeTuer(s) {
  zuletzt = s.zustand;
  tBereich.className = s.zustand === 'bewegt' ? 'warten' : s.zustand;
  // Riegel ausgefahren, Tür aber offen: Dann ist nichts verschlossen – nicht grün anzeigen.
  const widerspruch = s.zustand === 'zu' && s.tuer === 'offen' && stand.einstellungen.tuersensor;
  tBereich.classList.toggle('widerspruch', widerspruch);
  $('#twarnung').hidden = !widerspruch;
  $('#zustand').textContent = TEXT[s.zustand];
  const zeile = (was, wert, warn) => [el('dt', null, was), el('dd', {class: warn && 'warn'}, wert)];
  $('#angaben').replaceChildren(...[
    s.tuer && stand.einstellungen.tuersensor ? zeile('Tür', s.tuer === 'offen' ? 'Steht offen' : 'Geschlossen', s.tuer === 'offen') : [],
    s.akku >= 0 ? zeile('Batterie', s.akku + ' %', s.akku <= 20) : [],
    s.zustand !== 'unbekannt' ? zeile('Zuletzt abgefragt', new Date().toLocaleTimeString('de-DE', {hour: '2-digit', minute: '2-digit'})) : []].flat());
  if (!$('#tasten form') && !fingerLauf) tasten(s.zustand);
}
function tasten(z) {
  const auf = el('button', {class: z === 'zu' ? 'haupt' : 'neben', onclick: () => stand.finger ? mitFinger() : pinFrage()}, 'Entriegeln');
  const zu = el('button', {class: z === 'zu' ? 'neben' : 'haupt', onclick: () => tuerBefehl('verriegeln')}, 'Verriegeln');
  $('#tasten').replaceChildren(...(z === 'zu' ? [auf] : z === 'offen' ? [zu] : [zu, auf]));
}
function pinFrage() {
  $('#tfehler').textContent = '';
  const form = formular([{name: 'pin', text: 'PIN zum Entriegeln', art: 'password', zahl: true, max: 8, klasse: 'pin'}], 'Jetzt entriegeln', d => tuerBefehl('entriegeln', d.pin), 'Prüft PIN …');
  $('#tasten').replaceChildren(form, stand.finger ? el('button.neben', {onclick: () => mitFinger()}, 'Mit Fingerabdruck') : '', el('button.still', {onclick: () => { tasten(zuletzt); }}, 'Abbrechen'));
  form.querySelector('input').focus();
}
// Fingerabdruck über Windows Hello: Das Fenster dazu zeigt Windows selbst.
let fingerLauf = null;
async function mitFinger(kachel) {
  if (fingerLauf || tuerArbeitet || !stand.finger || zuletzt === 'offen') return;
  const steuerung = new AbortController();
  const lauf = fingerLauf = {kachel, abbrechen: () => { lauf.bildWeg = true; steuerung.abort(); }};
  $('#tfehler').textContent = '';
  $('#tasten').replaceChildren(kachel ? el('p.ruf', {role: 'status'}, (kachel.zeit ? 'Es klingelt. ' : '') + 'Sieh nach, wer da ist, und leg den Finger auf, um zu entriegeln.') : el('p.hinweis', {role: 'status'}, 'Leg den Finger auf den Leser.'),
    el('button.neben', {onclick: () => { steuerung.abort(); pinFrage(); }}, 'Stattdessen PIN'), el('button.still', {onclick: () => { steuerung.abort(); tasten(zuletzt); }}, 'Abbrechen'));
  try { await tuerBefehl('entriegeln', null, steuerung.signal); }
  catch (f) { if (lauf.bildWeg) tasten(zuletzt); else if (f.name !== 'AbortError') { pinFrage(); $('#tfehler').textContent = f.message; } }
  finally { if (fingerLauf === lauf) fingerLauf = null; }
}
async function fingerBeimKlingeln(kachel) {
  if (!stand.switchbot || !stand.finger || !stand.einstellungen.fingerSofort || stand.fingerGesicht) return;
  for (let i = 0; i < 40 && (!$('#tasten') || zuletzt === 'unbekannt'); i++) await warte(250);
  // Nur solange das Livebild der Klingel zu sehen ist und niemand gerade die PIN tippt.
  if (!kachel.klingel || !kachel.video || !$('#tasten') || $('#tasten input')?.value) return;
  mitFinger(kachel);
}
// Wird von der Kachel und der Startbildschirm-Verknüpfung des Handys ausgelöst.
// Mehrere Türklingeln im Konto, etwa eine im Keller: Welche gehört zur Haustür?
function haustuerWahl() {
  const jetzt = stand.einstellungen.haustuer, fehler = el('p.fehler', {role: 'alert'});
  const wahl = el('select', {id: 'haustuerwahl', onchange: async () => {
    try { await setzeEinstellung('haustuer', wahl.value); await ladeKameras(true); fehler.textContent = ''; }
    catch (f) { wahl.value = stand.einstellungen.haustuer; fehler.textContent = f.message; } }},
    klingeln().some(k => k.k.haustuer) ? '' : el('option', {value: ''}, 'Bitte wählen'),
    klingeln().map(k => el('option', {value: k.k.id, selected: jetzt ? k.k.id === jetzt : k.k.haustuer}, k.k.name)));
  return el('label.klingelwahl', null, 'Türklingel an der Haustür', wahl, fehler);
}
const klingeln = () => [...kacheln.values()].filter(k => k.k.art === 'doorbell');
async function tuerBlick() {
  if (dialog.open) dialog.close();
  if (!stand.blink) return;
  if (!kacheln.size) await ladeKameras(true);
  const k = [...kacheln.values()].find(k => k.k.haustuer);
  if (!k) { leiste(klingeln().length ? 'Wähle in den Einstellungen, welche Türklingel an der Haustür hängt.' : 'In deinem Blink-Konto ist keine Türklingel eingerichtet.'); return; }
  kacheln.forEach(x => { if (x !== k && x.e.classList.contains('live')) x.stopp(); });
  k.blick();
  scrollTo(0, 0); $('main').scrollTo(0, 0);
  if (!stand.finger) tuerBereit('Sieh erst nach, wer da ist.');
}
// Jemand steht vor der Tür: PIN-Feld gleich neben dem Livebild anbieten. Entriegelt wird nur mit PIN.
let tuerRuf = false;
async function tuerBereit(text) {
  if (!stand.switchbot) return;
  for (let i = 0; i < 40 && (!$('#tasten') || zuletzt === 'unbekannt'); i++) await warte(250); // Zustand kommt evtl. noch
  if (!$('#tasten') || tuerArbeitet || fingerLauf || zuletzt === 'offen') return;
  if (!$('#tasten form')) { const vorher = document.activeElement; pinFrage(); if (vorher?.matches?.('input')) vorher.focus(); }
  tuerRuf = true;
  $('#tasten .ruf')?.remove();
  $('#tasten').prepend(el('p.ruf', {role: 'status'}, text));
}
function tuerZurueck() {
  const feld = $('#tasten input');
  if (tuerRuf && !tuerArbeitet && feld && !feld.value) tasten(zuletzt);
  tuerRuf = false;
}
async function tuerBefehl(was, pin, finger) {
  const lauf = ++tuerLauf, ziel = was === 'verriegeln' ? 'zu' : 'offen', s = schloss;
  $('#tfehler').textContent = '';
  tuerArbeitet = true;
  try {
    if (!pin && !finger) $('#tasten').querySelectorAll('button').forEach(b => b.disabled = true);
    await ruf('tuer/' + was, {id: s.id, pin: pin || '', finger: !!finger}, 'POST', finger);
    if (finger) fingerLauf = null; // ab hier nicht mehr abbrechen
    tBereich.className = 'warten';
    $('#zustand').textContent = ziel === 'zu' ? 'Verriegelt …' : 'Entriegelt …';
    $('#tasten').replaceChildren();
    let st = null;
    for (let i = 0; i < 8; i++) {
      await warte(i ? 2500 : 1500);
      if (lauf !== tuerLauf || s !== schloss) return;
      st = await ruf('tuer/status?id=' + encodeURIComponent(s.id));
      if (st.zustand === ziel || st.zustand === 'klemmt') break;
    }
    zeigeTuer(st);
    if (st.zustand !== ziel) $('#tfehler').textContent = 'Der Befehl ist raus, aber das Schloss meldet noch nicht „' + TEXT[ziel] + '“. Sieh an der Tür nach.';
  } catch (f) {
    if (pin || finger) throw f; // steht dann unter dem PIN-Feld
    if ($('#tasten')) { tasten(zuletzt); $('#tfehler').textContent = f.message; }
  } finally { if (lauf === tuerLauf) tuerArbeitet = false; }
}
async function ladeTuer(reicht) {
  if (!stand.switchbot || tuerArbeitet) return;
  try {
    if (!schloss) { schloesser = await ruf('tuer'); schloss = schloesser[0]; if (!schloss) throw new Error('Kein Türschloss gefunden.'); tuerAnsicht(); }
    const s = schloss, st = await ruf('tuer/status?id=' + encodeURIComponent(s.id) + (reicht === true ? '&reicht=1' : ''));
    if (s !== schloss || tuerArbeitet) return;
    $('#tfehler').textContent = '';
    zeigeTuer(st);
  } catch (f) {
    if (tuerArbeitet) return;
    if (!schloss) tBereich.replaceChildren(el('h2', null, 'Haustür'), el('p.fehler', null, f.message), el('button.haupt', {onclick: ladeTuer}, 'Noch einmal'));
    else { zeigeTuer({zustand: 'unbekannt', akku: -1}); $('#tfehler').textContent = f.message; }
  }
}
function tuerFormular() {
  schloss = null; tBereich.className = '';
  tBereich.replaceChildren(el('h2', null, 'Haustür verbinden'),
    el('p.hinweis', null, 'Token und Secret stehen in der SwitchBot-App unter Profil, Einstellungen, Info. Tippe dort etwa zehnmal auf die App-Version, dann erscheinen die Entwickleroptionen.'),
    formular([{name: 'token', text: 'Token', art: 'password'}, {name: 'secret', text: 'Secret', art: 'password'}, {name: 'pin', text: 'Eigene PIN zum Entriegeln (4 bis 8 Ziffern)', art: 'password', zahl: true, max: 8, klasse: 'pin', auto: 'new-password'}],
      'Verbinden', async d => { await ruf('tuer/verbinden', d); await ladeStand(); await ladeTuer(); }, 'Verbindet …'));
}

/* ---------- Heimnetz (Fritzbox) ---------- */
let netz = {geraete: [], meldungen: []}, meldungUhr, gezeigt;
async function ladeNetz() {
  if (!stand.fritz) { $('#netz').hidden = $('#meldung').hidden = true; return; }
  try { netz = await ruf('fritz'); } catch { return; }
  if (!netz.verbunden) { stand.fritz = false; return ladeNetz(); }
  zeigeNetz(); zeigeMeldung();
}
const uhr = z => new Date(z).toLocaleTimeString('de-DE', {hour: '2-digit', minute: '2-digit'});
function zeigeNetz() {
  const n = $('#netz'), an = netz.geraete.filter(g => g.online).length, neu = netz.geraete.filter(g => g.neu).length;
  const leute = netz.geraete.filter(g => g.rolle === 'person'), weg = netz.geraete.filter(g => g.rolle === 'wacht' && g.weg);
  n.hidden = false;
  n.replaceChildren(el('div.zeile', null, el('h2', null, 'Heimnetz'), el('button.still', {onclick: () => geraeteListe()}, 'Geräte')),
    ...(netz.fehler ? [el('p.warnung', null, netz.fehler)] : !netz.erreicht ? [el('p.hinweis', null, 'Die Fritzbox wird abgefragt …')] : [
      neu > 0 && el('button.neues', {onclick: () => geraeteListe()}, neu === 1 ? '1 neues Gerät ansehen' : neu + ' neue Geräte ansehen'),
      ...weg.map(g => el('p.punkt.weg', null, g.name + ' ist offline')),
      leute.length > 0 && el('div.leute', null, leute.map(g => el('span.punkt' + (g.online ? '.an' : ''), null, (g.person || g.name) + (g.online ? ' ist da' : ' ist nicht im WLAN')))),
      el('p.hinweis', null, (an === 1 ? '1 Gerät' : an + ' Geräte') + ' online' + (weg.length ? '' : ', kein Ausfall'))]).filter(Boolean));
}
// Anrufe zuerst, dann die neueste Meldung. Jede bleibt stehen, bis sie weggeklickt ist oder sich erledigt hat.
function zeigeMeldung() {
  const l = netz.meldungen, m = l.findLast(x => x.art === 'anruf') || l.at(-1), feld = $('#meldung');
  if (m?.id === gezeigt) return;
  clearTimeout(meldungUhr);
  gezeigt = m?.id; feld.hidden = !m;
  if (!m) return;
  const weg = async () => { try { await ruf('fritz/gesehen', {id: m.id}); } catch {} await ladeNetz(); };
  feld.className = m.art;
  feld.replaceChildren(...[m.art === 'anruf' && symbol('telefon'),
    el('p', null, m.art === 'anruf' ? [el('small', null, 'Anruf auf dem Festnetz'), el('b', null, m.text)] : [m.text, el('small', null, uhr(m.zeit) + ' Uhr')]),
    m.art === 'neu' && el('button', {onclick: () => { weg(); geraeteListe(); }}, 'Ansehen'),
    el('button', {onclick: weg}, 'Schließen')].filter(Boolean));
  if (m.art === 'da') meldungUhr = setTimeout(weg, 20000);
}
async function geraeteListe() {
  await ladeNetz();
  const fehler = el('p.fehler', {role: 'alert'});
  const zeile = g => {
    const wahl = el('select', {'aria-label': 'Was HausBlick bei ' + g.name + ' tun soll'},
      ...[['', 'Nur anzeigen'], ['wacht', 'Ausfall melden'], ['person', 'Zeigt, wer da ist']].map(([w, t]) => el('option', {value: w, selected: w === g.rolle || (!w && !g.rolle)}, t)));
    const name = el('input', {'data-fest': true, maxlength: 30, placeholder: 'Name, zum Beispiel Benjamin', 'aria-label': 'Name zu ' + g.name, value: g.person || '', hidden: g.rolle !== 'person'});
    const sichern = async kenne => {
      fehler.textContent = '';
      try { await ruf('fritz/geraet', {mac: g.mac, rolle: wahl.value, person: name.value, kenne: !!kenne}); } catch (f) { fehler.textContent = f.message; return; }
      g.rolle = wahl.value; g.person = name.value; name.hidden = wahl.value !== 'person';
      if (kenne) geraeteListe();
    };
    wahl.onchange = () => sichern().then(() => { if (!name.hidden) name.focus(); });
    name.onchange = () => sichern();
    return el('div.geraet', null, el('div.punkt' + (g.online ? '.an' : g.weg ? '.weg' : ''), null, el('div.titel', null, el('h4', {title: g.name}, g.name),
      el('small', null, [g.online ? 'Online' : 'Offline', g.art, g.ueber && 'an ' + g.ueber, g.gast && 'Gastnetz', g.gesperrt && 'Internet gesperrt', g.neu && g.zufall && 'wechselnde Adresse, meist ein Handy', g.neu && g.mac, g.entdeckt && 'zuerst gemeldet am ' + new Date(g.entdeckt * 1000).toLocaleDateString('de-DE') + ' um ' + uhr(g.entdeckt * 1000) + ' Uhr'].filter(Boolean).join(', ')))),
      g.neu ? el('button.haupt', {onclick: () => sichern(true)}, 'Kenne ich') : wahl,
      (g.neu || g.gesperrt) && el('button.neben', {onclick: () => sperren(g)}, g.gesperrt ? 'Freigeben' : 'Sperren'), !g.neu && name);
  };
  const teil = (titel, l) => l.length > 0 && el('section', null, el('h3', null, titel), ...l.map(zeile));
  const l = [...netz.geraete].sort((a, b) => a.name.localeCompare(b.name, 'de'));
  dialog.replaceChildren(...[el('div.kopf', null, el('h2', null, 'Geräte im Heimnetz'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
    netz.fehler && el('p.warnung', null, netz.fehler), fehler,
    teil('Neu', l.filter(g => g.neu)),
    l.some(g => g.neu) && el('p.hinweis', null, 'Kennst du ein Gerät nicht, sperre es und ändere danach den WLAN-Schlüssel. Die Sperre nimmt ihm nur das Internet, im WLAN bleibt es angemeldet.'),
    teil('Online', l.filter(g => !g.neu && g.online)), teil('Offline', l.filter(g => !g.neu && !g.online)),
    el('p.hinweis', null, '„Zeigt, wer da ist“ ist für Handys gedacht. HausBlick zeigt, ob das Handy gerade im WLAN ist, und verriegelt auf Wunsch die Haustür, wenn keins mehr da ist. Zeiten speichert es nicht. Sag den anderen im Haus vorher Bescheid.')].filter(Boolean));
  dialog.open || dialog.showModal();
}
function sperren(g) {
  const an = !g.gesperrt, tu = async d => { await ruf('fritz/sperre', {mac: g.mac, an, ...d}); await geraeteListe(); dialog.scrollTop = 0; }, fehler = el('p.fehler', {role: 'alert'});
  dialog.replaceChildren(...[el('div.kopf', null, el('h2', null, an ? 'Gerät sperren' : 'Gerät freigeben'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
    el('p', null, g.name),
    el('p.hinweis', null, an ? 'Das Gerät kommt nicht mehr ins Internet. Im WLAN bleibt es angemeldet, bis du den WLAN-Schlüssel änderst.' : 'Das Gerät kommt danach wieder ins Internet.'),
    stand.finger && el('button.neben', {onclick: async e => { const k = e.currentTarget; k.disabled = true; fehler.textContent = ''; try { await tu({finger: true}); } catch (f) { fehler.textContent = f.message; } k.disabled = false; }}, 'Mit Fingerabdruck ' + (an ? 'sperren' : 'freigeben')), fehler,
    stand.switchbot ? formular([{name: 'pin', text: 'PIN der Haustür', art: 'password', zahl: true, max: 8, klasse: 'pin'}], an ? 'Sperren' : 'Freigeben', tu, 'Fritzbox wird umgestellt …')
      : el('p.warnung', null, 'Dafür brauchst du die PIN der Haustür. Verbinde zuerst die Haustür oder sperre das Gerät direkt in der Fritzbox.'),
    el('button.still', {onclick: () => geraeteListe()}, 'Zurück')].filter(Boolean));
  dialog.scrollTop = 0;
}
function fritzEinrichten() {
  dialog.replaceChildren(el('div.kopf', null, el('h2', null, 'Fritzbox verbinden'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
    el('p.hinweis', null, 'HausBlick bekommt einen eigenen Benutzer in der Fritzbox. Es liest dort nur. Etwas ändern kann es allein, wenn du ein Gerät sperrst, und das nur mit PIN oder Fingerabdruck.'),
    el('ol', null, el('li', null, 'Öffne in der Fritzbox „System“, „FRITZ!Box-Benutzer“ und füge einen Benutzer hinzu, zum Beispiel hausblick, mit einem neuen, langen Kennwort.'),
      el('li', null, 'Schalte das Recht „FRITZ!Box-Einstellungen“ ein. Die Fritzbox schaltet dabei weitere Rechte selbst mit ein. Den Zugang aus dem Internet lässt du aus.'),
      el('li', null, 'Unter „Heimnetz“, „Netzwerk“, „Netzwerkeinstellungen“ muss „Zugriff für Apps erlauben“ eingeschaltet sein.'),
      el('li', null, 'Für die Anrufanzeige wählst du einmal am Festnetztelefon #96*5* und legst wieder auf.')),
    formular([{name: 'adresse', text: 'Adresse der Fritzbox', wert: 'fritz.box'}, {name: 'benutzer', text: 'Benutzername'}, {name: 'passwort', text: 'Kennwort', art: 'password'}],
      'Verbinden', async d => { await ruf('fritz/verbinden', d); await ladeStand(); await geraeteListe(); dialog.scrollTop = 0; }, 'Verbindet …'),
    el('p.hinweis', null, 'Alle Geräte, die jetzt in der Fritzbox stehen, gelten als bekannt. Gemeldet wird, was ab jetzt dazukommt.'),
    el('button.still', {onclick: einstellungen}, 'Zurück'));
  dialog.scrollTop = 0;
}

/* ---------- Einstellungen ---------- */
const dialog = $('#dialog');
function einstellungen() {
  const auto = el('input', {type: 'checkbox'}); auto.checked = stand.einstellungen.autoUpdate;
  const meld = el('p.hinweis', {role: 'status'}), meldB = el('p.fehler', {role: 'alert'});
  auto.onchange = async () => { try { await setzeEinstellung('autoUpdate', auto.checked); } catch (f) { auto.checked = !auto.checked; meld.textContent = f.message; } };
  const haken = (name, danach) => { const h = el('input', {type: 'checkbox'}); h.checked = stand.einstellungen[name]; h.onchange = async () => { h.disabled = true; meldB.textContent = ''; try { await setzeEinstellung(name, h.checked); danach?.(); } catch (f) { h.checked = !h.checked; meldB.textContent = f.message; } h.disabled = false; }; return h; };
  const zwei = (knopf, frage, tun) => { const b = el('button.neben', {onclick: async () => { if (b.textContent !== frage) { b.textContent = frage; return; } dialog.close(); await tun(); }}, knopf); return b; };
  dialog.replaceChildren(...[
    el('div.kopf', null, el('h2', null, 'Einstellungen'), symbolKnopf('zu', 'Einstellungen schließen', () => dialog.close())),
    el('section', null, el('h3', null, 'Blink'), el('div.zeile', null, el('span', null, stand.blink ? 'Angemeldet als ' + stand.email : 'Nicht angemeldet'),
      stand.blink && zwei('Abmelden', 'Wirklich abmelden', async () => { await ruf('blink/abmelden', {}); blinkAbgemeldet(); }))),
    el('section', null, el('h3', null, 'Haustür'), el('div.zeile', null, el('span', null, stand.switchbot ? 'SwitchBot ist verbunden' : 'Nicht verbunden'),
      stand.switchbot && el('div.reihe', null, el('button.neben', {onclick: pinAendern}, 'PIN ändern'),
        zwei('Trennen', 'Wirklich trennen', async () => { await ruf('tuer/trennen', {}); stand.switchbot = false; tuerFormular(); }))),
      stand.switchbot && el('div.zeile', null, el('span', null, stand.finger ? 'Fingerabdruck ist eingeschaltet' : 'Entriegeln mit Fingerabdruck'),
        stand.finger ? zwei('Ausschalten', 'Wirklich ausschalten', async () => { await ruf('finger', {an: false}); await ladeStand(); if (schloss) tasten(zuletzt); }) : el('button.neben', {onclick: fingerEinrichten}, 'Einrichten')),
      stand.switchbot && stand.finger && (stand.fingerGesicht
        ? el('p.hinweis', null, 'Dieser Laptop kann dich auch am Gesicht erkennen. Deshalb fragt HausBlick beim Klingeln erst nach einem Klick auf „Entriegeln“. Sonst könnte die Tür aufgehen, nur weil du davorsitzt.')
        : el('label.haken', null, haken('fingerSofort'), stand.handy ? 'Beim Schnellzugriff sofort nach dem Finger fragen' : 'Beim Klingeln sofort nach dem Finger fragen')),
      stand.switchbot && el('label.haken', null, haken('tuersensor', ladeTuer), 'Türsensor auswerten (braucht den Magneten am Rahmen)'),
      stand.switchbot && stand.blink && !stand.handy && el('label.haken', null, haken('tuerLive'), 'Wenn die Tür aufgeht, 20 Sekunden das Livebild der Klingel zeigen'),
      klingeln().length > 1 && haustuerWahl()),
    stand.handy && el('section', null, el('h3', null, 'Wache ohne Laptop'),
      el('label.haken', null, (() => { const h = el('input', {type: 'checkbox'}); h.checked = stand.einstellungen.hintergrund; h.onchange = async () => { try { await ruf('handy/wache', {an: h.checked}); stand.einstellungen.hintergrund = h.checked; } catch (f) { h.checked = !h.checked; meld.textContent = f.message; } }; return h; })(), 'Auch bei geschlossener App wachen'),
      el('p.hinweis', null, 'HausBlick verriegelt dann die Haustür, wenn das letzte ausgewählte Handy gegangen ist, und meldet zu Hause Neues im Heimnetz. Sind andere noch da, wenn du gehst, fragt es unterwegs weiter nach. Das geht nur mit einem VPN zu deiner Fritzbox. Dafür muss die Fritzbox verbunden und dieses Handy dort als „Zeigt, wer da ist“ ausgewählt sein. Erlaube Benachrichtigungen und nimm HausBlick vom Akkusparen aus.')),
    stand.handy && el('section', null, el('h3', null, 'Schnellzugriff zur Haustür'),
      el('p.hinweis', null, 'Klingelt es, tippst du auf die Kachel oder das Symbol. Dann erscheint sofort das Livebild der Türklingel.'),
      el('div.reihe', null, el('button.neben', {onclick: () => ruf('handy/kachel', {}).catch(f => { meld.textContent = f.message; })}, 'Kachel hinzufügen'),
        el('button.neben', {onclick: () => ruf('handy/startbildschirm', {}).catch(f => { meld.textContent = f.message; })}, 'Auf den Startbildschirm'))),
    !stand.handy && el('section', null, el('h3', null, 'Bewegungsalarm'),
      el('label.haken', null, haken('bewegung'), 'Bei Bewegung das Livebild der Kamera öffnen'),
      [...kacheln.values()].map(k => { const h = el('input', {type: 'checkbox'}); h.checked = !stand.einstellungen.stumm.includes(k.k.id);
        h.onchange = async () => { const rest = stand.einstellungen.stumm.filter(x => x !== k.k.id); try { await setzeEinstellung('stumm', h.checked ? rest : [...rest, k.k.id]); } catch (f) { h.checked = !h.checked; meldB.textContent = f.message; } };
        return el('label.haken.unterpunkt', null, h, k.k.name); }),
      el('label.haken', null, haken('klingel'), 'Beim Klingeln Livebild und PIN-Feld zum Entriegeln zeigen'),
      el('label.haken', null, haken('hintergrund'), 'Auch bei geschlossenem Fenster wachen und mit Windows starten'),
      stand.blink && !wachend && el('p.hinweis', null, UNSCHARF), meldB),
    stand.blink && !stand.handy && el('section', null, el('h3', null, 'Schnelles Klingeln'), el('div.zeile', null,
      el('p.hinweis', null, stand.push.verbunden ? 'Verbunden. Klingeln und Bewegung kommen sofort an.' : stand.push.fehler || (stand.push.an ? 'Verbindung wird aufgebaut …' : 'Noch nicht eingerichtet. Klingeln kommt verspätet an.')),
      stand.push.an ? zwei('Abschalten', 'Wirklich abschalten', async () => { await ruf('push/trennen', {}); leiste('Schnelles Klingeln ist aus.'); }) : el('button.neben', {onclick: pushEinrichten}, 'Einrichten'))),
    el('section', null, el('h3', null, 'Bekannte Gesichter'), el('div.zeile', null, el('span', null, stand.einstellungen.gesicht ? 'Eingeschaltet' : 'Ansagen, wer an der Haustür ist'), el('button.neben', {onclick: () => gesichterDialog()}, 'Einrichten'))),
    el('section', null, el('h3', null, 'Fritzbox'),
      el('div.zeile', null, stand.fritz && netz.fehler ? el('p.fehler', null, netz.fehler) : el('span', null, stand.fritz ? 'Verbunden' : 'Neue Geräte, Ausfälle, wer da ist und Anrufe anzeigen'),
        stand.fritz ? el('div.reihe', null, el('button.neben', {onclick: () => geraeteListe()}, 'Geräte'), zwei('Trennen', 'Wirklich trennen', async () => { await ruf('fritz/trennen', {}); stand.fritz = false; ladeNetz(); })) : el('button.neben', {onclick: fritzEinrichten}, 'Einrichten')),
      stand.fritz && [el('label.haken', null, haken('fritzNeu'), 'Neue Geräte im Heimnetz melden'),
        el('label.haken', null, haken('fritzWeg'), 'Ausfall wichtiger Geräte melden'),
        stand.switchbot && el('label.haken', null, haken('fritzRiegel'), stand.handy ? 'Haustür verriegeln, wenn dieses Handy das WLAN verlässt und kein anderes ausgewähltes mehr da ist' : 'Haustür verriegeln, wenn alle ausgewählten Handys 5 Minuten nicht im WLAN sind'),
        el('label.haken', null, haken('fritzGehen'), 'Erinnern, wenn das letzte Handy das WLAN verlässt und Blink unscharf oder die Haustür nicht verriegelt ist'),
        el('label.haken', null, haken('fritzAnruf'), 'Anrufe auf dem Festnetz anzeigen'),
        stand.einstellungen.fritzAnruf && !netz.anrufe && el('p.hinweis', null, 'Für Anrufe wählst du einmal am Festnetztelefon #96*5* und legst wieder auf. Danach dauert es bis zu einer Minute.')]),
    el('section', null, el('h3', null, 'Updates'), el('div.zeile', null, el('span', null, 'Version ' + stand.version),
      el('button.neben', {onclick: async e => { const b = e.target; b.disabled = true; meld.textContent = 'Sucht …'; try { const u = await ruf('update/pruefen'); meld.textContent = u.neu ? '' : 'Du hast die neueste Version.'; if (u.neu) { dialog.close(); updateLeiste(u); } } catch (f) { meld.textContent = f.message; } b.disabled = false; }}, 'Nach Updates suchen')),
      !stand.handy && el('label.haken', null, auto, 'Updates beim Start automatisch einspielen'), meld),
    el('section', null, el('h3', null, 'Hilfe bei Fehlern'), el('div.zeile', null, el('p.hinweis', null, 'Das Protokoll enthält keine Passwörter, Schlüssel oder Bilder.'),
      el('button.neben', {onclick: async e => { if (stand.handy) { await ruf('handy/protokoll', {}); e.target.textContent = 'Protokoll kopiert'; return; } const t = await (await fetch('/api/protokoll', {headers: {'X-Key': KEY}})).text(); await navigator.clipboard.writeText(t); e.target.textContent = 'Protokoll kopiert'; }}, 'Protokoll kopieren')))].filter(Boolean));
  dialog.open || dialog.showModal();
}
async function fingerEinrichten() {
  const kopf = el('div.kopf', null, el('h2', null, 'Fingerabdruck einrichten'), symbolKnopf('zu', 'Schließen', () => dialog.close()));
  const zurueck = el('button.still', {onclick: einstellungen}, 'Zurück');
  dialog.replaceChildren(kopf, el('p.hinweis', null, 'Der Fingerabdruckleser wird gesucht …'));
  let i; try { i = await ruf('finger'); } catch (f) { i = {grund: f.message}; }
  if (!i.bereit) { dialog.replaceChildren(kopf, el('p.hinweis', null, i.grund), zurueck); return; }
  dialog.replaceChildren(kopf,
    el('p.hinweis', null, 'Gib einmal deine PIN ein und leg dann den Finger auf. HausBlick erfährt von ' + (stand.handy ? 'Android' : 'Windows') + ' nur, ob der Finger stimmt.'),
    el('p.hinweis', null, stand.handy ? 'Jeder Finger, der auf diesem Handy eingerichtet ist, kann dann auch die Haustür entriegeln.' : 'Windows nimmt statt des Fingers auch die Windows-PIN an. Wer sie kennt oder einen Finger auf diesem Laptop eingerichtet hat, kann dann auch die Haustür entriegeln.'),
    formular([{name: 'pin', text: 'PIN der Haustür', art: 'password', zahl: true, max: 8, klasse: 'pin'}], 'Fingerabdruck einschalten',
      async d => { await ruf('finger', {an: true, pin: d.pin}); await ladeStand(); dialog.close(); if (schloss) tasten(zuletzt); leiste('Der Fingerabdruck ist eingeschaltet.'); }, 'Finger auflegen …'), zurueck);
}
function pushEinrichten() {
  const fehler = el('p.fehler', {role: 'alert'});
  dialog.replaceChildren(el('div.kopf', null, el('h2', null, 'Schnelles Klingeln einrichten'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
    el('p.hinweis', null, 'Dafür meldest du HausBlick einmal zusätzlich bei Blink an. Deine Blink-App bekommt ihre Meldungen weiterhin.'),
    el('ol', null, el('li', null, 'Öffne die Blink-Seite und melde dich dort an. Blink schickt dir einen Code.'),
      el('li', null, 'Am Ende steht dort „Nicht unterstützter Browser“. Das ist richtig so.'),
      el('li', null, 'Kopiere die ganze Adresse aus der Adresszeile und füge sie hier ein. Das muss innerhalb weniger Minuten passieren.')),
    el('div.reihe', null, el('button.neben', {onclick: async () => { fehler.textContent = ''; try { await ruf('push/seite', {}); } catch (f) { fehler.textContent = f.message; } }}, 'Blink-Seite öffnen')), fehler,
    formular([{name: 'adresse', text: 'Adresse aus dem Browser'}], 'Verbinden', async d => {
      await ruf('push/adresse', d);
      for (let i = 0; i < 40; i++) { stand.push = await ruf('push'); if (stand.push.verbunden) break; await warte(500); }
      if (!stand.push.verbunden) throw new Error('Die Anmeldung hat geklappt, nur die Verbindung steht noch nicht. Melde dich nicht noch einmal an: HausBlick versucht es von selbst weiter. Den Stand siehst du in den Einstellungen.');
      dialog.close(); leiste('Schnelles Klingeln ist eingerichtet. Drück zum Test einmal auf die Klingel.');
    }, 'Verbindet …'),
    el('button.still', {onclick: einstellungen}, 'Zurück'));
}
function pinAendern() {
  dialog.replaceChildren(el('div.kopf', null, el('h2', null, 'PIN ändern'), symbolKnopf('zu', 'Schließen', () => dialog.close())),
    formular([{name: 'alt', text: 'Bisherige PIN', art: 'password', zahl: true, max: 8, klasse: 'pin'}, {name: 'neu', text: 'Neue PIN (4 bis 8 Ziffern)', art: 'password', zahl: true, max: 8, klasse: 'pin', auto: 'new-password'}],
      'PIN ändern', async d => { await ruf('tuer/pin', d); dialog.close(); leiste('Die PIN ist geändert.'); }, 'Ändert …'),
    el('p.hinweis', null, 'PIN vergessen? Trenne die Haustür in den Einstellungen und verbinde sie mit Token und Secret neu.'),
    el('button.still', {onclick: einstellungen}, 'Zurück'));
}

/* ---------- Hinweisleiste und Updates ---------- */
let leisteUhr;
function leiste(text, ...knoepfe) {
  clearTimeout(leisteUhr);
  const l = $('#leiste'); l.hidden = !text;
  l.replaceChildren(text || '', ...knoepfe);
  if (text && !knoepfe.length) leisteUhr = setTimeout(() => l.hidden = true, 8000);
}
const updateLeiste = u => leiste('Version ' + u.version + ' ist da. ' + (u.text || ''), el('button', {onclick: () => einspielen(u)}, 'Jetzt aktualisieren'));
async function einspielen(u) {
  if (stand.handy) {
    leiste('Version ' + u.version + ' wird geladen …', el('span'));
    try { await ruf('update/einspielen', {}); leiste('Bestätige die Installation. Danach öffnest du HausBlick neu.'); }
    catch (f) { leiste(f.message, el('button', {onclick: () => leiste()}, 'Schließen')); }
    return;
  }
  leiste('Version ' + u.version + ' wird eingespielt. HausBlick startet gleich neu.', el('span'));
  try { await ruf('update/einspielen', {}); } catch (f) { leiste(f.message, el('button', {onclick: () => leiste()}, 'Schließen')); return; }
  for (let i = 0; i < 60; i++) { // die neue Version hat einen neuen Sitzungsschlüssel → 403 → neu laden
    await warte(1000);
    try { if ((await fetch('/api/stand', {headers: {'X-Key': KEY}})).status === 403) return location.reload(); } catch {}
  }
  leiste('Der Neustart dauert länger als erwartet. Schließe HausBlick und öffne es neu.', el('span'));
}
async function sucheUpdate(beimStart) {
  if (!stand.updates) return;
  let u; try { u = await ruf('update/pruefen'); } catch { return; }
  if (!u.neu) return;
  const marke = 'update-' + u.version;
  const beschaeftigt = esLaeuftLive() || tuerArbeitet || fingerLauf || dialog.open || $('#tasten form') || [...document.querySelectorAll('input:not([data-fest])')].some(i => i.value && i.type !== 'checkbox');
  if (beimStart && !stand.handy && stand.einstellungen.autoUpdate && !beschaeftigt && !sessionStorage.getItem(marke)) { sessionStorage.setItem(marke, '1'); einspielen(u); }
  else updateLeiste(u);
}

/* ---------- Start ---------- */
async function ladeStand() {
  const s = await ruf('stand');
  if (s.finger) { try { s.fingerGesicht = (await ruf('finger')).gesicht; } catch { s.fingerGesicht = true; } }
  stand = s;
  document.documentElement.classList.toggle('handy', !!s.handy);
}
beschrifte($('#einstellungen'), 'regler', 'Einstellungen');
beschrifte($('#aktualisieren'), 'neu', 'Aktualisieren');
$('#einstellungen').onclick = async () => { await ladeStand(); await ladeNetz(); einstellungen(); };
$('#aktualisieren').onclick = async e => { const b = e.currentTarget; b.disabled = true; b.classList.add('dreht'); await Promise.all([ladeKameras(true), ladeTuer(), ladeNetz()]); b.disabled = false; b.classList.remove('dreht'); };
(async () => {
  const ereignisse = new EventSource('/api/alive?key=' + KEY);
  ereignisse.addEventListener('bewegung', e => { const b = JSON.parse(e.data); bewegung(b.id, b.zeit, b.klingel, b.tuer); });
  ereignisse.addEventListener('netz', () => ladeNetz());
  try { await ladeStand(); } catch (f) { leiste(f.message, el('span')); return; }
  if (stand.blink) { kBereich.replaceChildren(el('p.leer', null, 'Kameras werden geladen …')); ladeKameras(true).then(() => { const q = new URLSearchParams(location.search); if (q.get('ziel') === 'klingel') { history.replaceState(null, '', '/'); tuerBlick(); } else if (q.has('bewegung')) { history.replaceState(null, '', '/'); bewegung(q.get('bewegung'), q.get('zeit'), q.has('klingel'), q.has('tuer')); } }); } else blinkFormular();
  if (stand.switchbot) { tBereich.replaceChildren(el('h2', null, 'Haustür'), el('p.hinweis', null, 'Wird abgefragt …')); ladeTuer(); } else tuerFormular();
  ladeNetz();
  sucheUpdate(true);
  setInterval(() => { if (!document.hidden) ladeKameras(); }, 60000);
  setInterval(() => { if (!document.hidden) ladeTuer(true); }, 30000);
  setInterval(() => sucheUpdate(false), 6 * 3600e3);
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) { ladeKameras(); ladeTuer(); ladeNetz(); }
    else if (stand.handy) kacheln.forEach(k => { if (k.e.classList.contains('live')) k.stopp(); }); // schont Akku und Datenvolumen
  });
})();
