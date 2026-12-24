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

async function ruf(weg, daten, methode) {
  let r;
  try {
    r = await fetch('/api/' + weg, {method: methode || (daten ? 'POST' : 'GET'), headers: {'X-Key': KEY, 'Content-Type': 'application/json'}, body: daten ? JSON.stringify(daten) : undefined});
  } catch { throw new Error('HausBlick läuft nicht mehr. Schließe das Fenster und öffne das Programm neu.'); }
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
const PFEIL = () => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); s.setAttribute('viewBox', '0 0 24 24'); s.setAttribute('aria-hidden', 'true'); const p = document.createElementNS(s.namespaceURI, 'path'); p.setAttribute('d', 'M5 3l15 9-15 9z'); s.append(p); return s; };

class Kachel {
  constructor(k) {
    this.start = el('button.start', {onclick: () => this.live()}, el('span', null, PFEIL()));
    this.bild = el('img', {alt: '', hidden: true});
    this.kein = el('p.kein', null, 'Noch kein Standbild');
    this.bild.onload = () => { this.bild.hidden = false; this.kein.hidden = true; };
    this.bild.onerror = () => { this.bild.hidden = true; this.kein.hidden = false; };
    this.name = el('h2'); this.info = el('small');
    this.neu = el('button', {onclick: () => this.knips()}, 'Neues Bild');
    this.ton = el('button', {hidden: true, onclick: () => { this.behalten(); this.video.muted = !this.video.muted; this.tonText(); }}, 'Ton an');
    this.voll = el('button', {hidden: true, onclick: () => { this.behalten(); return document.fullscreenElement ? document.exitFullscreen() : this.e.requestFullscreen(); }}, 'Vollbild');
    this.bleib = el('button', {hidden: true, onclick: () => this.behalten()}, 'Weiter ansehen');
    this.halt = el('button', {hidden: true, onclick: () => this.stopp()}, 'Beenden');
    this.e = el('article.kamera', null, this.bild, this.kein, this.start,
      el('div.fuss', null, this.name, this.info, el('div.knoepfe', null, this.neu, this.bleib, this.ton, this.voll, this.halt)));
    this.lauf = 0;
    this.setze(k);
  }
  setze(k) {
    this.k = k;
    this.name.textContent = k.name;
    this.start.setAttribute('aria-label', 'Livebild ' + k.name + ' starten');
    this.info.textContent = !k.online ? 'Offline' : k.akku === 'low' ? 'Batterie schwach' : '';
    this.info.className = !k.online || k.akku === 'low' ? 'warn' : '';
    if (k.thumb && k.thumb !== this.thumb) {
      this.thumb = k.thumb;
      this.bild.src = '/api/kamera/standbild?id=' + encodeURIComponent(k.id) + '&key=' + KEY + '&v=' + encodeURIComponent(k.thumb);
    }
  }
  lage(...inhalt) { this.lageE?.remove(); this.lageE = null; if (inhalt.length) this.e.append(this.lageE = el('div.lage', {role: 'status'}, ...inhalt)); }
  tonText() { this.ton.textContent = this.video?.muted === false ? 'Ton aus' : 'Ton an'; }
  modus(an) {
    this.e.classList.toggle('live', an);
    this.start.hidden = an; this.neu.hidden = an; this.halt.hidden = !an;
    if (!an) this.ton.hidden = this.voll.hidden = true;
  }
  // Bewegung erkannt: Livebild oben zeigen, nach einer Minute von selbst beenden (schont die Batterie).
  bewegung(zeit, klingel) {
    this.klingel = !!klingel;
    this.zeit = new Date(zeit).toLocaleTimeString('de-DE', {hour: '2-digit', minute: '2-digit'});
    this.e.classList.add('vorn');
    if (this.startet) return;
    if (this.player) { this.markieren(); if (this.vonSelbst) this.frist(); return; }
    this.live(false, true);
  }
  frist() {
    clearTimeout(this.schluss);
    this.bleib.hidden = false;
    this.schluss = setTimeout(() => { this.lauf++; this.aus(); this.pause((this.klingel ? 'Es hat um ' + this.zeit + ' Uhr geklingelt' : 'Bewegung um ' + this.zeit + ' Uhr') + '. Das Livebild wurde beendet, um die Batterie zu schonen.'); tuerZurueck(); }, this.klingel ? 120000 : 60000);
  }
  behalten() { clearTimeout(this.schluss); this.vonSelbst = false; this.bleib.hidden = true; }
  markieren() {
    this.marke?.remove();
    this.e.append(this.marke = el('span.zeichen' + (this.zeit ? '.bewegt' : ''), null, this.zeit ? 'Live, ' + (this.klingel ? 'geklingelt um ' : 'Bewegung um ') + this.zeit : 'Live'));
  }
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
    this.e.insertBefore(this.video, this.start);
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
    this.video.onplaying = () => { if (lauf !== this.lauf) return; lief = true; this.lage(); this.voll.hidden = false; this.ton.hidden = !!ohneTon; this.tonText(); if (!this.marke) { this.markieren(); if (this.vonSelbst) this.frist(); } };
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
    if (document.fullscreenElement === this.e) document.exitFullscreen();
    try { this.player?.destroy(); } catch {}
    this.player = null;
    this.video?.remove(); this.video = null;
    this.marke?.remove(); this.marke = null;
    this.ton.hidden = this.voll.hidden = true;
  }
  stopp() { if (this.zeit) tuerZurueck(); this.zeit = null; this.klingel = false; this.vonSelbst = this.startet = false; this.e.classList.remove('vorn'); this.lauf++; this.aus(); this.lage(); this.modus(false); }
  async knips() {
    this.neu.disabled = true; this.neu.textContent = 'Nimmt auf …';
    try { await ruf('kamera/bild?id=' + encodeURIComponent(this.k.id), {}); this.thumb = null; await ladeKameras(true); }
    catch (f) { if (f.abgemeldet) return blinkAbgemeldet(f.message); this.lage(el('p', null, f.message), el('div', null, el('button.neben', {onclick: () => this.lage()}, 'Schließen'))); }
    finally { this.neu.disabled = false; this.neu.textContent = 'Neues Bild'; }
  }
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
  for (const k of l) {
    if (kacheln.has(k.id)) kacheln.get(k.id).setze(k);
    else { const n = new Kachel(k); kacheln.set(k.id, n); kBereich.append(n.e); }
  }
  wachend = l.filter(k => k.wacht).length;
  alarmKnopf();
}

/* ---------- Bewegungsalarm ---------- */
let wachend = 0;
const UNSCHARF = 'Blink meldet gerade keine Bewegungen: Schalte in der Blink-App das System scharf und die Bewegungserkennung der Kameras ein.';
function alarmKnopf() {
  const b = $('#alarm'), an = stand.einstellungen.bewegung;
  b.hidden = !stand.blink;
  b.setAttribute('aria-pressed', String(an));
  b.classList.toggle('unscharf', !wachend);
  b.textContent = 'Bewegungsalarm ' + (!an ? 'aus' : wachend ? 'an' : 'an, Blink unscharf');
}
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
async function bewegung(id, zeit, klingel) {
  if (!kacheln.has(id)) await ladeKameras(true);
  const k = kacheln.get(id);
  if (!k) return;
  if (klingel && dialog.open && ![...dialog.querySelectorAll('input:not([type=checkbox])')].some(i => i.value)) dialog.close();
  k.bewegung(zeit, klingel);
  kBereich.scrollTo({top: 0});
  if (k.k.art === 'doorbell') tuerBereit(klingel ? 'Es klingelt. Sieh erst nach, wer da ist.' : 'Bewegung vor der Tür.');
}

function blinkAbgemeldet(text) {
  stand.blink = false;
  kacheln.forEach(k => k.stopp()); kacheln.clear();
  alarmKnopf();
  blinkFormular(text);
}

// formular baut Felder + Knopf; „senden“ bekommt die Werte, Fehler stehen unter den Feldern.
function formular(felder, knopf, senden, laeuft) {
  const f = el('p.fehler', {role: 'alert', hidden: true});
  const b = el('button.haupt', null, knopf); b.type = 'submit';
  const form = el('form', null, felder.map(x => el('label', null, x.text, el('input', {name: x.name, type: x.art || 'text', autocomplete: x.auto || 'off', inputmode: x.zahl && 'numeric', maxlength: x.max, class: x.klasse, required: true, spellcheck: 'false'}))), f, b);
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

const RIEGEL = `<svg class="riegel" viewBox="0 0 292 150" aria-hidden="true">
<rect x="0" y="0" width="190" height="150" fill="#2b5364"/><rect x="198" y="0" width="94" height="150" fill="#122a35"/>
<rect x="198" y="46" width="66" height="58" fill="#0a1a22"/>
<g class="bolzen"><rect x="58" y="53" width="126" height="44" rx="4" fill="#e0ad4c"/><rect x="58" y="86" width="126" height="11" rx="4" fill="#a87a26"/></g>
<rect x="24" y="36" width="112" height="78" rx="6" fill="#1b3a48"/><circle cx="80" cy="75" r="23" fill="#e9f0ef"/><rect x="76" y="56" width="8" height="38" rx="4" fill="#1b3a48"/></svg>`;

function tuerAnsicht() {
  const bild = el('div'); bild.innerHTML = RIEGEL; // feste Zeichnung, keine fremden Daten
  tBereich.replaceChildren(
    el('h2', null, schloss.name),
    schloesser.length < 2 ? '' : el('div.wahl', null, schloesser.map(s => el('button.still', {'aria-pressed': String(s === schloss), onclick: () => { schloss = s; tuerAnsicht(); ladeTuer(); }}, s.name))),
    bild, el('p.zustand', {id: 'zustand', role: 'status'}, 'Wird abgefragt …'), el('p.angaben', {id: 'angaben'}), el('div.tasten', {id: 'tasten'}), el('p.fehler', {id: 'tfehler', role: 'alert'}));
  tasten('unbekannt');
}
let zuletzt = 'unbekannt';
function zeigeTuer(s) {
  zuletzt = s.zustand;
  tBereich.className = s.zustand === 'bewegt' ? 'warten' : s.zustand;
  $('#zustand').textContent = TEXT[s.zustand];
  $('#angaben').replaceChildren(...[
    s.tuer && el('span', null, s.tuer === 'offen' ? 'Tür steht offen. ' : 'Tür ist geschlossen. '),
    s.akku >= 0 && el('span', {class: s.akku <= 20 && 'warn'}, 'Batterie ' + s.akku + ' %')].filter(Boolean));
  if (!$('#tasten form')) tasten(s.zustand);
}
function tasten(z) {
  const auf = el('button', {class: z === 'zu' ? 'haupt' : 'neben', onclick: pinFrage}, 'Entriegeln');
  const zu = el('button', {class: z === 'zu' ? 'neben' : 'haupt', onclick: () => tuerBefehl('verriegeln')}, 'Verriegeln');
  $('#tasten').replaceChildren(...(z === 'zu' ? [auf] : z === 'offen' ? [zu] : [zu, auf]));
}
function pinFrage() {
  $('#tfehler').textContent = '';
  const form = formular([{name: 'pin', text: 'PIN zum Entriegeln', art: 'password', zahl: true, max: 8, klasse: 'pin'}], 'Jetzt entriegeln', d => tuerBefehl('entriegeln', d.pin), 'Prüft PIN …');
  $('#tasten').replaceChildren(form, el('button.still', {onclick: () => { tasten(zuletzt); }}, 'Abbrechen'));
  form.querySelector('input').focus();
}
// Jemand steht vor der Tür: PIN-Feld gleich neben dem Livebild anbieten. Entriegelt wird nur mit PIN.
let tuerRuf = false;
async function tuerBereit(text) {
  if (!stand.switchbot) return;
  for (let i = 0; i < 40 && (!$('#tasten') || zuletzt === 'unbekannt'); i++) await warte(250); // Zustand kommt evtl. noch
  if (!$('#tasten') || tuerArbeitet || zuletzt === 'offen') return;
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
async function tuerBefehl(was, pin) {
  const lauf = ++tuerLauf, ziel = was === 'verriegeln' ? 'zu' : 'offen', s = schloss;
  $('#tfehler').textContent = '';
  tuerArbeitet = true;
  try {
    if (!pin) $('#tasten').querySelectorAll('button').forEach(b => b.disabled = true);
    await ruf('tuer/' + was, {id: s.id, pin});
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
    if (pin) throw f; // steht dann unter dem PIN-Feld
    if ($('#tasten')) { tasten(zuletzt); $('#tfehler').textContent = f.message; }
  } finally { if (lauf === tuerLauf) tuerArbeitet = false; }
}
async function ladeTuer() {
  if (!stand.switchbot || tuerArbeitet) return;
  try {
    if (!schloss) { schloesser = await ruf('tuer'); schloss = schloesser[0]; if (!schloss) throw new Error('Kein Türschloss gefunden.'); tuerAnsicht(); }
    const s = schloss, st = await ruf('tuer/status?id=' + encodeURIComponent(s.id));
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

/* ---------- Einstellungen ---------- */
const dialog = $('#dialog');
function einstellungen() {
  const auto = el('input', {type: 'checkbox'}); auto.checked = stand.einstellungen.autoUpdate;
  const meld = el('p.hinweis', {role: 'status'}), meldB = el('p.fehler', {role: 'alert'});
  auto.onchange = async () => { try { await setzeEinstellung('autoUpdate', auto.checked); } catch (f) { auto.checked = !auto.checked; meld.textContent = f.message; } };
  const haken = name => { const h = el('input', {type: 'checkbox'}); h.checked = stand.einstellungen[name]; h.onchange = async () => { h.disabled = true; meldB.textContent = ''; try { await setzeEinstellung(name, h.checked); } catch (f) { h.checked = !h.checked; meldB.textContent = f.message; } h.disabled = false; }; return h; };
  const zwei = (knopf, frage, tun) => { const b = el('button.neben', {onclick: async () => { if (b.textContent !== frage) { b.textContent = frage; return; } dialog.close(); await tun(); }}, knopf); return b; };
  dialog.replaceChildren(
    el('div.zeile', null, el('h2', null, 'Einstellungen'), el('button.still', {onclick: () => dialog.close()}, 'Schließen')),
    el('section', null, el('h3', null, 'Blink'), el('div.zeile', null, el('span', null, stand.blink ? 'Angemeldet als ' + stand.email : 'Nicht angemeldet'),
      stand.blink && zwei('Abmelden', 'Wirklich abmelden', async () => { await ruf('blink/abmelden', {}); blinkAbgemeldet(); }))),
    el('section', null, el('h3', null, 'Haustür'), el('div.zeile', null, el('span', null, stand.switchbot ? 'SwitchBot ist verbunden' : 'Nicht verbunden'),
      stand.switchbot && el('div.reihe', null, el('button.neben', {onclick: pinAendern}, 'PIN ändern'),
        zwei('Trennen', 'Wirklich trennen', async () => { await ruf('tuer/trennen', {}); stand.switchbot = false; tuerFormular(); })))),
    el('section', null, el('h3', null, 'Bewegungsalarm'),
      el('label.haken', null, haken('bewegung'), 'Bei Bewegung das Livebild der Kamera öffnen'),
      el('label.haken', null, haken('klingel'), 'Beim Klingeln Livebild und PIN-Feld zum Entriegeln zeigen'),
      el('label.haken', null, haken('hintergrund'), 'Auch bei geschlossenem Fenster wachen und mit Windows starten'),
      stand.blink && !wachend && el('p.hinweis', null, UNSCHARF), meldB),
    el('section', null, el('h3', null, 'Updates'), el('div.zeile', null, el('span', null, 'Version ' + stand.version),
      el('button.neben', {onclick: async e => { const b = e.target; b.disabled = true; meld.textContent = 'Sucht …'; try { const u = await ruf('update/pruefen'); meld.textContent = u.neu ? '' : 'Du hast die neueste Version.'; if (u.neu) { dialog.close(); updateLeiste(u); } } catch (f) { meld.textContent = f.message; } b.disabled = false; }}, 'Nach Updates suchen')),
      el('label.haken', null, auto, 'Updates beim Start automatisch einspielen'), meld),
    el('section', null, el('h3', null, 'Hilfe bei Fehlern'), el('p.hinweis', null, 'Das Protokoll enthält keine Passwörter, Schlüssel oder Bilder.'),
      el('button.neben', {onclick: async e => { const t = await (await fetch('/api/protokoll', {headers: {'X-Key': KEY}})).text(); await navigator.clipboard.writeText(t); e.target.textContent = 'Protokoll kopiert'; }}, 'Protokoll kopieren')));
  dialog.open || dialog.showModal();
}
function pinAendern() {
  dialog.replaceChildren(el('h2', null, 'PIN ändern'),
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
  const beschaeftigt = esLaeuftLive() || tuerArbeitet || dialog.open || $('#tasten form') || [...document.querySelectorAll('input')].some(i => i.value && i.type !== 'checkbox');
  if (beimStart && stand.einstellungen.autoUpdate && !beschaeftigt && !sessionStorage.getItem(marke)) { sessionStorage.setItem(marke, '1'); einspielen(u); }
  else updateLeiste(u);
}

/* ---------- Start ---------- */
async function ladeStand() { stand = await ruf('stand'); }
$('#einstellungen').onclick = async () => { await ladeStand(); einstellungen(); };
$('#aktualisieren').onclick = async e => { const b = e.target; b.disabled = true; await Promise.all([ladeKameras(true), ladeTuer()]); b.disabled = false; };
(async () => {
  new EventSource('/api/alive?key=' + KEY).addEventListener('bewegung', e => { const b = JSON.parse(e.data); bewegung(b.id, b.zeit, b.klingel); });
  try { await ladeStand(); } catch (f) { leiste(f.message, el('span')); return; }
  if (stand.blink) { kBereich.replaceChildren(el('p.leer', null, 'Kameras werden geladen …')); ladeKameras(true).then(() => { const q = new URLSearchParams(location.search); if (q.has('bewegung')) { history.replaceState(null, '', '/'); bewegung(q.get('bewegung'), q.get('zeit'), q.has('klingel')); } }); } else blinkFormular();
  if (stand.switchbot) { tBereich.replaceChildren(el('h2', null, 'Haustür'), el('p.angaben', null, 'Wird abgefragt …')); ladeTuer(); } else tuerFormular();
  sucheUpdate(true);
  setInterval(() => { if (!document.hidden) ladeKameras(); }, 60000);
  setInterval(() => { if (!document.hidden) ladeTuer(); }, 30000);
  setInterval(() => sucheUpdate(false), 6 * 3600e3);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) { ladeKameras(); ladeTuer(); } });
})();
