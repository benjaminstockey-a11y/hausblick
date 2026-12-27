'use strict';
/* Bekannte Gesichter an der Haustür. Alles läuft in diesem Fenster; Bilder verlassen es nicht und werden nicht gespeichert.
   NAH ist streng gewählt: Bei Probebildern lagen verschiedene Menschen bis auf 0,49 beieinander. */
const NAH = .45, ABSTAND = .07, TREFFER = 2;
let gesichtLader;
const ladeGesicht = () => gesichtLader ||= (async () => {
  await new Promise((gut, schlecht) => { const s = el('script', {src: '/gesicht/face-api.js'}); s.onload = gut; s.onerror = () => schlecht(new Error('Die Gesichtserkennung lässt sich nicht laden.')); document.head.append(s); });
  const f = window.faceapi;
  f.tf.setWasmPaths('/gesicht/');
  await f.tf.setBackend('wasm'); await f.tf.ready();
  await Promise.all([f.nets.ssdMobilenetv1, f.nets.faceLandmark68Net, f.nets.faceRecognitionNet].map(n => n.loadFromUri('/gesicht')));
  return f;
})().catch(e => { gesichtLader = null; throw e; });
async function findeGesichter(quelle, breite, hoehe) {
  const f = await ladeGesicht(), k = Math.min(1, 1280 / Math.max(breite, hoehe)), c = el('canvas');
  c.width = Math.round(breite * k); c.height = Math.round(hoehe * k);
  c.getContext('2d', {willReadFrequently: true}).drawImage(quelle, 0, 0, c.width, c.height);
  return (await f.detectAllFaces(c, new f.SsdMobilenetv1Options({minConfidence: .5})).withFaceLandmarks().withFaceDescriptors()).filter(g => g.detection.box.width >= 40);
}
function wer(merkmal, personen) {
  const l = personen.map(p => [Math.min(...p.merkmale.map(m => Math.hypot(...m.map((x, i) => x - merkmal[i])))), p.name]).sort((a, b) => a[0] - b[0]);
  return l.length && l[0][0] < NAH && (l.length < 2 || l[1][0] - l[0][0] >= ABSTAND) ? l[0][1] : null;
}
// Sieht im laufenden Livebild der Türklingel nach, bis es endet. Ein Name gilt erst nach zwei passenden Bildern.
async function erkenneAnTuer(kachel) {
  if (!stand.einstellungen.gesicht || kachel.k.art !== 'doorbell') return;
  const video = kachel.video, zahl = {}, fertig = new Set();
  try {
    const {personen} = await ruf('gesichter');
    if (!personen.length) return;
    while (kachel.video === video && fertig.size < personen.length) {
      if (video.videoWidth && !video.paused) {
        const namen = new Set((await findeGesichter(video, video.videoWidth, video.videoHeight)).map(g => wer(g.descriptor, personen)).filter(Boolean));
        for (const n of namen) {
          zahl[n] = (zahl[n] || 0) + 1;
          if (zahl[n] < TREFFER || fertig.has(n) || kachel.video !== video) continue;
          fertig.add(n);
          kachel.erkannt([...fertig]);
          const a = await ruf('gesichter/erkannt', {name: n});
          if (a.neu && stand.einstellungen.gesichtTon) sprich(n + ' ist an der Haustür.');
          if (a.fehler) leiste(a.fehler);
        }
      }
      await warte(500);
    }
  } catch (f) { console.warn('Gesichter', f); }
}
function sprich(text) {
  if (stand.handy) { ruf('handy/sprich', {text}).catch(() => {}); return; }
  const s = new SpeechSynthesisUtterance(text); s.lang = 'de-DE';
  s.voice = speechSynthesis.getVoices().find(v => v.lang.startsWith('de') && v.localService) || null;
  speechSynthesis.speak(s);
}
async function gesichterDialog(meldung) {
  const kopf = el('div.kopf', null, el('h2', null, 'Bekannte Gesichter'), symbolKnopf('zu', 'Schließen', () => dialog.close()));
  let d; try { d = await ruf('gesichter'); } catch (f) { d = {personen: [], echo: false}; meldung = f.message; }
  const info = el('p.hinweis', {role: 'status'}, meldung || ''), fehler = el('p.fehler', {role: 'alert'});
  const haken = (name, text) => { const h = el('input', {type: 'checkbox'}); h.checked = stand.einstellungen[name]; h.onchange = async () => { fehler.textContent = ''; try { await setzeEinstellung(name, h.checked); } catch (f) { h.checked = !h.checked; fehler.textContent = f.message; } }; return el('label.haken', null, h, text); };
  const sicher = (knopf, frage, tun) => { const b = el('button.neben', {onclick: async () => { if (b.textContent !== frage) { b.textContent = frage; return; } try { await tun(); } catch (f) { fehler.textContent = f.message; } }}, knopf); return b; };
  const name = el('input', {maxlength: 30, placeholder: 'Name', 'aria-label': 'Name der Person', autocomplete: 'off'});
  const fotos = el('input', {type: 'file', accept: 'image/*', multiple: true, hidden: true});
  const wahl = el('button.neben', {onclick: () => { fehler.textContent = ''; if (!name.value.trim()) { fehler.textContent = 'Gib zuerst einen Namen ein.'; name.focus(); return; } fotos.value = ''; fotos.click(); }}, 'Fotos auswählen');
  fotos.onchange = async () => {
    const dateien = [...fotos.files], merkmale = [], nicht = []; if (!dateien.length) return;
    wahl.disabled = name.disabled = true; info.textContent = 'Fotos werden geprüft …';
    try {
      await ladeGesicht();
      for (const datei of dateien) {
        try {
          const bild = await createImageBitmap(datei), g = await findeGesichter(bild, bild.width, bild.height); bild.close();
          if (g.length === 1) merkmale.push([...g[0].descriptor].map(x => +x.toFixed(5)));
          else nicht.push(datei.name + (g.length ? ' (mehrere Gesichter)' : ' (kein Gesicht gefunden)'));
        } catch { nicht.push(datei.name + ' (nicht lesbar)'); }
      }
      if (!merkmale.length) throw new Error('Kein Foto war brauchbar: ' + nicht.join(', '));
      await ruf('gesichter', {name: name.value, merkmale});
      return gesichterDialog(name.value.trim() + ': ' + merkmale.length + (merkmale.length === 1 ? ' Foto' : ' Fotos') + ' übernommen.' + (nicht.length ? ' Nicht brauchbar: ' + nicht.join(', ') : ''));
    } catch (f) { info.textContent = ''; fehler.textContent = f.message; }
    wahl.disabled = name.disabled = false;
  };
  dialog.replaceChildren(...[kopf,
    el('p.hinweis', null, 'Zeigt die Türklingel ein Livebild, sagt HausBlick, wen es erkennt. Das geschieht nur auf diesem Gerät. Gespeichert werden Gesichtsmerkmale, keine Fotos. Trag nur Personen ein, die einverstanden sind.'),
    el('section', null, haken('gesicht', 'Gesichter an der Haustür erkennen'), haken('gesichtTon', stand.handy ? 'Namen über das Handy ansagen' : 'Namen über den Laptop ansagen')),
    el('section', null, el('h3', null, 'Personen'),
      ...d.personen.map(p => el('div.zeile', null, el('span', null, p.name + ', ' + p.merkmale.length + (p.merkmale.length === 1 ? ' Foto' : ' Fotos')), sicher('Löschen', 'Wirklich löschen', async () => { await ruf('gesichter/loeschen', {name: p.name}); gesichterDialog(); }))),
      el('div.zeile', null, name, wahl, fotos),
      el('p.hinweis', null, 'Am besten 5 bis 10 Fotos je Person, auf denen nur sie zu sehen ist: von vorn, leicht seitlich, mit und ohne Brille oder Mütze. Mehr Fotos fügst du unter demselben Namen hinzu.'), info, fehler),
    el('section', null, el('h3', null, 'Ansage über Alexa'), d.echo
      ? el('div.zeile', null, el('span', null, 'Voice Monkey ist verbunden'), sicher('Trennen', 'Wirklich trennen', async () => { await ruf('echo/trennen', {}); gesichterDialog(); }))
      : el('div', null, el('p.hinweis', null, 'Dafür brauchst du den Alexa-Skill Voice Monkey. Richte dort ein Lautsprecher-Gerät ein und trag Token und Geräte-ID ein. Bei jeder Ansage geht der Satz mit dem Namen an diesen Anbieter.'),
        formular([{name: 'token', text: 'Token', art: 'password'}, {name: 'geraet', text: 'Geräte-ID'}], 'Verbinden und Probe ansagen', async x => { await ruf('echo/verbinden', x); await gesichterDialog(); }, 'Verbindet …'))),
    el('p.hinweis', null, 'Die Erkennung kann sich irren, vor allem bei Dunkelheit und bei ähnlichen Gesichtern. Die Tür entriegelt sie nie.'),
    el('button.still', {onclick: einstellungen}, 'Zurück')]);
  dialog.scrollTop = 0; dialog.open || dialog.showModal();
}
