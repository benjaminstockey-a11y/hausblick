package de.hausblick.app;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.TimeZone;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;
import org.json.JSONArray;
import org.json.JSONObject;

/** Startet den Programmkern (Go) als eigenen Prozess und tauscht JSON-Zeilen mit ihm aus. */
final class Kern {
    interface Hoerer {
        void bereit(int port);
        void bitte(JSONObject b);
        void beendet(String grund);
    }

    final String geheimnis;
    private static Kern laufend;
    private final Context app;
    private final Heimnetz heim;
    private volatile Hoerer hoerer; // die offene Oberfläche, sonst null
    private volatile int port;
    private final Process prozess;
    private final OutputStream hin;
    private final ExecutorService namen = Executors.newFixedThreadPool(4);
    private final ExecutorService ereignisse = Executors.newSingleThreadExecutor();
    private volatile boolean gewollt;

    /** Es gibt nur einen Kern; Oberfläche und Wache teilen ihn sich. */
    static synchronized Kern hole(Context c, Hoerer h) throws Exception {
        if (laufend == null || !laufend.lebt()) laufend = new Kern(c.getApplicationContext(), h);
        else if (h != null) laufend.verbinde(h);
        return laufend;
    }

    static synchronized Kern aktuell() { return laufend != null && laufend.lebt() ? laufend : null; }

    boolean hatHoerer() { return hoerer != null; }

    private synchronized void verbinde(Hoerer h) {
        hoerer = h;
        if (port > 0) h.bereit(port);
    }

    synchronized void loese(Hoerer h) { if (hoerer == h) hoerer = null; }

    private synchronized void bereit(int p) {
        port = p;
        if (hoerer != null) hoerer.bereit(p);
    }

    private Kern(Context c, Hoerer h) throws Exception {
        app = c;
        hoerer = h; // vor dem Start: Der Kern fragt sofort nach dem Finger
        byte[] z = new byte[32];
        new SecureRandom().nextBytes(z);
        geheimnis = Base64.encodeToString(z, Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
        File ordner = new File(c.getFilesDir(), "daten");
        if (!ordner.isDirectory() && !ordner.mkdirs()) throw new IOException("Datenordner fehlt");
        ProcessBuilder pb = new ProcessBuilder(c.getApplicationInfo().nativeLibraryDir + "/libhausblick.so");
        pb.directory(ordner);
        pb.environment().put("SSL_CERT_DIR", "/apex/com.android.conscrypt/cacerts:/system/etc/security/cacerts");
        prozess = pb.start();
        hin = prozess.getOutputStream();
        JSONObject s = new JSONObject();
        s.put("Ordner", ordner.getPath());
        s.put("Zone", TimeZone.getDefault().getID());
        s.put("Geheimnis", geheimnis);
        s.put("Schluessel", Base64.encodeToString(schluessel(c), Base64.NO_WRAP));
        schreibe(s);
        new Thread(this::lies, "kern-lesen").start();
        new Thread(() -> {
            try (BufferedReader r = new BufferedReader(new InputStreamReader(prozess.getErrorStream(), StandardCharsets.UTF_8))) {
                for (String l; (l = r.readLine()) != null; ) android.util.Log.w("HausBlick", l);
            } catch (IOException ignored) { }
        }, "kern-fehler").start();
        heim = new Heimnetz(c, this);
    }

    boolean lebt() { return prozess.isAlive(); }

    void ende() {
        gewollt = true;
        synchronized (Kern.class) { if (laufend == this) laufend = null; }
        heim.ende();
        prozess.destroy();
        namen.shutdownNow();
        ereignisse.shutdownNow();
    }

    private void lies() {
        String grund = "";
        try (BufferedReader r = new BufferedReader(new InputStreamReader(prozess.getInputStream(), StandardCharsets.UTF_8))) {
            for (String l; (l = r.readLine()) != null; ) {
                if (!l.startsWith("{")) continue;
                JSONObject b = new JSONObject(l);
                switch (b.optString("art")) {
                    case "bereit": bereit(b.getInt("zahl")); break;
                    case "meldung": {
                        JSONArray z = b.getJSONArray("liste");
                        Meldungen.zeige(app, z.getString(0), b.getString("text"), z.length() > 1);
                        break;
                    }
                    case "meldungweg": Meldungen.weg(app, b.getString("text")); break;
                    case "sprich": Meldungen.sprich(app, b.getString("text")); break;
                    case "name": namen.execute(() -> name(b)); break;
                    default: {
                        Hoerer h = hoerer;
                        if (h != null) h.bitte(b); else antworte(b, "Öffne zuerst HausBlick.", null);
                    }
                }
            }
        } catch (Exception e) {
            grund = String.valueOf(e.getMessage());
        }
        if (gewollt) return;
        if (heim != null) heim.ende();
        Hoerer h = hoerer;
        if (h != null) h.beendet(grund);
        WachDienst.kernWeg();
    }

    private void name(JSONObject b) {
        try {
            JSONArray l = new JSONArray();
            for (InetAddress a : InetAddress.getAllByName(b.getString("text"))) l.put(a.getHostAddress());
            antworte(b, null, l);
        } catch (Exception e) {
            antworte(b, "nicht gefunden", null);
        }
    }

    /** fehler == null heißt: in Ordnung. */
    void antworte(JSONObject bitte, String fehler, JSONArray liste) {
        try {
            JSONObject a = new JSONObject();
            a.put("id", bitte.getLong("id"));
            a.put("ok", fehler == null);
            if (fehler != null) a.put("fehler", fehler);
            if (liste != null) a.put("liste", liste);
            schreibe(a);
        } catch (Exception e) {
            android.util.Log.w("HausBlick", "Antwort: " + e.getMessage());
        }
    }

    void auffrischen() { heim.auffrischen(); }

    void ereignis(String art, String text, boolean ok) {
        if (gewollt) return;
        ereignisse.execute(() -> { // der Reihe nach und nicht im Hauptfaden schreiben
            try {
                schreibe(new JSONObject().put("art", art).put("text", text).put("ok", ok));
            } catch (Exception e) {
                android.util.Log.w("HausBlick", "Ereignis: " + e.getMessage());
            }
        });
    }

    private void schreibe(JSONObject o) throws IOException {
        synchronized (hin) {
            hin.write((o + "\n").getBytes(StandardCharsets.UTF_8));
            hin.flush();
        }
    }

    /** Der Datenschlüssel liegt verschlüsselt im App-Speicher; öffnen kann ihn nur der Schlüsselspeicher dieses Handys. */
    private static byte[] schluessel(Context c) throws Exception {
        KeyStore ks = KeyStore.getInstance("AndroidKeyStore");
        ks.load(null);
        File f = new File(c.getFilesDir(), "schluessel");
        if (ks.containsAlias("hausblick") && f.isFile()) {
            try {
                byte[] b = Files.readAllBytes(f.toPath());
                Cipher ci = Cipher.getInstance("AES/GCM/NoPadding");
                ci.init(Cipher.DECRYPT_MODE, (SecretKey) ks.getKey("hausblick", null), new GCMParameterSpec(128, b, 0, 12));
                return ci.doFinal(b, 12, b.length - 12);
            } catch (Exception e) {
                android.util.Log.w("HausBlick", "Schlüssel unlesbar, Neuanmeldung nötig");
            }
        }
        KeyGenerator g = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        g.init(new KeyGenParameterSpec.Builder("hausblick", KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).setKeySize(256).build());
        SecretKey k = g.generateKey();
        byte[] d = new byte[32];
        new SecureRandom().nextBytes(d);
        Cipher ci = Cipher.getInstance("AES/GCM/NoPadding");
        ci.init(Cipher.ENCRYPT_MODE, k);
        byte[] iv = ci.getIV(), v = ci.doFinal(d);
        byte[] alles = Arrays.copyOf(iv, iv.length + v.length);
        System.arraycopy(v, 0, alles, iv.length, v.length);
        Files.write(f.toPath(), alles);
        return d;
    }
}
