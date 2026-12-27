package de.hausblick.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.PendingIntent;
import android.app.StatusBarManager;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ComponentName;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.ShortcutInfo;
import android.content.pm.ShortcutManager;
import android.graphics.Insets;
import android.graphics.drawable.Icon;
import android.hardware.biometrics.BiometricManager;
import android.hardware.biometrics.BiometricPrompt;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.CancellationSignal;
import android.os.PowerManager;
import android.provider.Settings;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.ValueCallback;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.Toast;
import java.io.File;
import java.io.OutputStream;
import java.nio.file.Files;
import java.util.Collections;
import org.json.JSONObject;

public final class MainActivity extends Activity implements Kern.Hoerer {
    static final String ZIEL = "ziel";

    private FrameLayout rahmen;
    private WebView web;
    private View vollbild;
    private WebChromeClient.CustomViewCallback vollbildEnde;
    private Kern kern;
    private int port;
    private String ziel;
    private boolean geladen;
    private long letzterStart;
    private CancellationSignal finger;
    private long fingerId;
    private ValueCallback<Uri[]> dateien;

    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        rahmen = new FrameLayout(this);
        rahmen.setBackgroundColor(getColor(R.color.grund));
        setContentView(rahmen);
        rahmen.setOnApplyWindowInsetsListener((v, i) -> {
            Insets r = vollbild != null ? Insets.NONE : i.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
            v.setPadding(r.left, r.top, r.right, r.bottom);
            return WindowInsets.CONSUMED;
        });
        if (b == null) ziel = getIntent().getStringExtra(ZIEL);
        neuesWeb();
        verknuepfungen();
        if (Build.VERSION.SDK_INT >= 33) getOnBackInvokedDispatcher().registerOnBackInvokedCallback(0, this::zurueck);
    }

    @Override protected void onNewIntent(Intent i) {
        super.onNewIntent(i);
        String z = i.getStringExtra(ZIEL);
        if (z == null) return;
        if (geladen && kern != null && kern.lebt()) web.evaluateJavascript("tuerBlick()", null);
        else ziel = z;
    }

    @Override protected void onStart() {
        super.onStart();
        web.onResume();
        if (kern == null || !kern.lebt()) starteKern();
    }

    @Override protected void onStop() {
        super.onStop();
        web.onPause();
    }

    @Override protected void onDestroy() {
        if (finger != null) finger.cancel();
        if (kern != null) {
            kern.loese(this);
            if (!WachDienst.an(this) && !kern.hatHoerer()) kern.ende();
        }
        web.destroy();
        super.onDestroy();
    }

    @Override public void onBackPressed() { zurueck(); }

    /** Zurück schließt erst Vollbild und Einstellungen, dann geht die App in den Hintergrund. */
    private void zurueck() {
        if (vollbild != null) { vollbildEnde.onCustomViewHidden(); return; }
        web.evaluateJavascript("dialog.open ? (dialog.close(), true) : false", w -> { if (!"true".equals(w)) moveTaskToBack(true); });
    }

    private void neuesWeb() {
        web = new WebView(this);
        web.setBackgroundColor(getColor(R.color.grund));
        if ((getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0) WebView.setWebContentsDebuggingEnabled(true);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setTextZoom(100);
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri u = r.getUrl();
                return !("http".equals(u.getScheme()) && "127.0.0.1".equals(u.getHost()) && u.getPort() == port); // nichts Fremdes laden
            }
            @Override public void onPageFinished(WebView v, String u) { geladen = u.startsWith("http://127.0.0.1:"); }
            @Override public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail d) {
                rahmen.removeView(v);
                v.destroy();
                neuesWeb();
                lade();
                return true;
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override public void onShowCustomView(View v, CustomViewCallback c) {
                vollbild = v;
                vollbildEnde = c;
                rahmen.addView(v);
                getWindow().getInsetsController().hide(WindowInsets.Type.systemBars());
                getWindow().getInsetsController().setSystemBarsBehavior(WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
                setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE);
                rahmen.requestApplyInsets();
            }
            @Override public boolean onShowFileChooser(WebView v, ValueCallback<Uri[]> r, FileChooserParams p) {
                if (dateien != null) dateien.onReceiveValue(null);
                dateien = r;
                try {
                    startActivityForResult(p.createIntent().putExtra(Intent.EXTRA_ALLOW_MULTIPLE, p.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE), 7);
                } catch (RuntimeException e) {
                    dateien = null;
                    return false;
                }
                return true;
            }
            @Override public void onHideCustomView() {
                if (vollbild == null) return;
                rahmen.removeView(vollbild);
                vollbild = null;
                getWindow().getInsetsController().show(WindowInsets.Type.systemBars());
                setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
                rahmen.requestApplyInsets();
            }
        });
        rahmen.addView(web, 0, new FrameLayout.LayoutParams(-1, -1));
    }

    private void starteKern() {
        geladen = false;
        letzterStart = System.currentTimeMillis();
        try {
            kern = Kern.hole(this, this);
        } catch (Exception e) {
            meldung("HausBlick konnte nicht starten: " + e.getMessage());
        }
    }

    private void lade() {
        CookieManager.getInstance().setAcceptCookie(true);
        String basis = "http://127.0.0.1:" + port;
        CookieManager.getInstance().setCookie(basis, "start=" + kern.geheimnis + "; Path=/; HttpOnly; SameSite=Strict", ok -> {
            web.loadUrl(basis + "/" + (ziel != null ? "?ziel=klingel" : ""));
            ziel = null;
        });
    }

    /* ---------- Bitten des Programmkerns ---------- */

    @Override public void bereit(int p) { rahmen.post(() -> { port = p; if (kern != null) lade(); }); }

    @Override public void beendet(String grund) {
        runOnUiThread(() -> {
            if (isDestroyed()) return;
            geladen = false;
            kern = null;
            // Im Hintergrund beendet Android den Kern manchmal; dann startet ihn onStart neu.
            if (!hasWindowFocus()) return;
            if (System.currentTimeMillis() - letzterStart > 10000) starteKern();
            else meldung("HausBlick wurde unerwartet beendet. Öffne die App neu.");
        });
    }

    @Override public void bitte(JSONObject b) {
        runOnUiThread(() -> {
            if (isDestroyed() || kern == null) return;
            switch (b.optString("art")) {
                case "fingerstand": kern.antworte(b, fingerFehlt(), null); break;
                case "finger": fingerFrage(b); break;
                case "ende": if (finger != null && b.optLong("zahl") == fingerId) finger.cancel(); break;
                case "wache": wache(b.optBoolean("ok")); break;
                case "kachel": kachel(); break;
                case "startbildschirm": startbildschirm(); break;
                case "kopieren":
                    getSystemService(ClipboardManager.class).setPrimaryClip(ClipData.newPlainText("HausBlick Protokoll", b.optString("text")));
                    break;
                case "installieren": installiere(new File(b.optString("text"))); break;
                default: kern.antworte(b, "unbekannt", null);
            }
        });
    }

    private void meldung(String t) { Toast.makeText(this, t, Toast.LENGTH_LONG).show(); }

    /* ---------- Fingerabdruck ---------- */

    private String fingerFehlt() {
        switch (getSystemService(BiometricManager.class).canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG)) {
            case BiometricManager.BIOMETRIC_SUCCESS: return null;
            case BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED: return "Auf diesem Handy ist noch kein Finger eingerichtet. Das geht in den Android-Einstellungen unter Sicherheit.";
            case BiometricManager.BIOMETRIC_ERROR_NO_HARDWARE: return "Dieses Handy hat keinen geeigneten Fingerabdruckleser.";
            default: return "Der Fingerabdruck ist gerade nicht verfügbar.";
        }
    }

    private void fingerFrage(JSONObject b) {
        String fehlt = fingerFehlt();
        if (fehlt != null) { kern.antworte(b, fehlt, null); return; }
        final Kern k = kern;
        final CancellationSignal signal = new CancellationSignal();
        finger = signal;
        fingerId = b.optLong("id");
        new BiometricPrompt.Builder(this)
            .setTitle(b.optString("text").replace("HausBlick: ", ""))
            .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
            .setConfirmationRequired(false)
            .setNegativeButton("Abbrechen", getMainExecutor(), (d, w) -> k.antworte(b, "Abgebrochen. Du kannst auch die PIN nehmen.", null))
            .build()
            .authenticate(signal, getMainExecutor(), new BiometricPrompt.AuthenticationCallback() {
                @Override public void onAuthenticationSucceeded(BiometricPrompt.AuthenticationResult r) {
                    k.antworte(b, signal.isCanceled() ? "Abgebrochen." : null, null);
                }
                @Override public void onAuthenticationError(int code, CharSequence text) {
                    boolean ab = code == BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED || code == BiometricPrompt.BIOMETRIC_ERROR_CANCELED;
                    k.antworte(b, ab ? "Abgebrochen. Du kannst auch die PIN nehmen." : text + " Nimm die PIN.", null);
                }
            });
    }

    /* ---------- Fotos auswählen ---------- */

    @Override protected void onActivityResult(int anfrage, int erg, Intent d) {
        super.onActivityResult(anfrage, erg, d);
        if (anfrage != 7 || dateien == null) return;
        Uri[] l = null;
        if (erg == RESULT_OK && d != null && d.getClipData() != null) {
            l = new Uri[d.getClipData().getItemCount()];
            for (int i = 0; i < l.length; i++) l[i] = d.getClipData().getItemAt(i).getUri();
        } else if (erg == RESULT_OK && d != null && d.getData() != null) l = new Uri[] {d.getData()};
        dateien.onReceiveValue(l);
        dateien = null;
    }

    /* ---------- Wache im Hintergrund ---------- */

    private void wache(boolean an) {
        if (!an) { WachDienst.schalte(this, false); return; }
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission("android.permission.POST_NOTIFICATIONS") != PackageManager.PERMISSION_GRANTED)
            requestPermissions(new String[] {"android.permission.POST_NOTIFICATIONS"}, 8);
        else wacheAn();
    }

    @Override public void onRequestPermissionsResult(int anfrage, String[] rechte, int[] erg) {
        super.onRequestPermissionsResult(anfrage, rechte, erg);
        if (anfrage != 8) return;
        if (erg.length == 0 || erg[0] != PackageManager.PERMISSION_GRANTED)
            meldung("Ohne Benachrichtigungen kann HausBlick nichts melden. Erlaube sie in den Android-Einstellungen.");
        wacheAn();
    }

    @SuppressLint("BatteryLife")
    private void wacheAn() {
        WachDienst.schalte(this, true);
        if (getSystemService(PowerManager.class).isIgnoringBatteryOptimizations(getPackageName())) return;
        try {
            startActivity(new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:" + getPackageName())));
        } catch (RuntimeException e) {
            meldung("Nimm HausBlick in den Android-Einstellungen vom Akkusparen aus.");
        }
    }

    /* ---------- Schnellzugriff ---------- */

    static Intent tuerIntent(android.content.Context c) {
        return new Intent(c, MainActivity.class).setAction(Intent.ACTION_VIEW).putExtra(ZIEL, "klingel").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
    }

    private ShortcutInfo verknuepfung() {
        return new ShortcutInfo.Builder(this, "haustuer").setShortLabel("Haustür").setLongLabel("Haustür ansehen und entriegeln")
            .setIcon(Icon.createWithResource(this, R.mipmap.app)).setIntent(tuerIntent(this)).build();
    }

    private void verknuepfungen() {
        try { getSystemService(ShortcutManager.class).setDynamicShortcuts(Collections.singletonList(verknuepfung())); } catch (RuntimeException ignored) { }
    }

    private void startbildschirm() {
        ShortcutManager m = getSystemService(ShortcutManager.class);
        if (!m.isRequestPinShortcutSupported() || !m.requestPinShortcut(verknuepfung(), null))
            meldung("Halte das HausBlick-Symbol gedrückt und zieh „Haustür“ auf den Startbildschirm.");
    }

    private void kachel() {
        if (Build.VERSION.SDK_INT < 33) { meldung("Zieh die Schnelleinstellungen auf, bearbeite sie und füge „Haustür“ hinzu."); return; }
        getSystemService(StatusBarManager.class).requestAddTileService(new ComponentName(this, TuerKachel.class), "Haustür",
            Icon.createWithResource(this, R.drawable.tuer), getMainExecutor(), erg -> {
                if (erg == StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ALREADY_ADDED) meldung("Die Kachel ist schon da.");
                else if (erg == StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ADDED) meldung("Die Kachel „Haustür“ ist hinzugefügt.");
            });
    }

    /* ---------- Update ---------- */

    private void installiere(File f) {
        new Thread(() -> {
            try {
                PackageInstaller pi = getPackageManager().getPackageInstaller();
                PackageInstaller.SessionParams p = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
                p.setAppPackageName(getPackageName());
                int id = pi.createSession(p);
                try (PackageInstaller.Session s = pi.openSession(id)) {
                    try (OutputStream o = s.openWrite("app", 0, f.length())) {
                        Files.copy(f.toPath(), o);
                        s.fsync(o);
                    }
                    Intent i = new Intent(this, Installation.class).setPackage(getPackageName());
                    int flags = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
                    s.commit(PendingIntent.getBroadcast(this, id, i, flags).getIntentSender());
                }
            } catch (Exception e) {
                runOnUiThread(() -> meldung("Das Update ließ sich nicht starten: " + e.getMessage()));
            } finally {
                f.delete();
            }
        }, "update").start();
    }
}
