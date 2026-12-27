package de.hausblick.app;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;

/** Hält den Programmkern am Laufen, wenn die App zu ist. Android verlangt dafür eine ständige Benachrichtigung. */
public final class WachDienst extends Service {
    static final String RIEGELN = "riegeln";
    private static volatile WachDienst laeuft;
    private final Handler takt = new Handler(Looper.getMainLooper());
    private long warten = 5000;

    static boolean an(Context c) { return c.getSharedPreferences("wache", 0).getBoolean("an", false); }

    static void schalte(Context c, boolean an) {
        c.getSharedPreferences("wache", 0).edit().putBoolean("an", an).apply();
        Intent i = new Intent(c, WachDienst.class);
        if (an) c.startForegroundService(i); else c.stopService(i);
    }

    /** Android hat den Kern beendet: mit wachsender Pause neu starten. */
    static void kernWeg() {
        WachDienst d = laeuft;
        if (d == null) return;
        d.takt.postDelayed(d::starte, d.warten);
        d.warten = Math.min(d.warten * 2, 15 * 60000);
    }

    @Override public void onCreate() {
        super.onCreate();
        laeuft = this;
        NotificationManager nm = getSystemService(NotificationManager.class);
        NotificationChannel k = new NotificationChannel("wache", "Wache im Hintergrund", NotificationManager.IMPORTANCE_LOW);
        k.setShowBadge(false);
        nm.createNotificationChannel(k);
        Notification n = new Notification.Builder(this, "wache").setSmallIcon(R.drawable.tuer).setContentTitle("HausBlick wacht")
            .setContentText("Meldet Offenes beim Weggehen und Neues im Heimnetz.").setOngoing(true)
            .setContentIntent(PendingIntent.getActivity(this, 2, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE)).build();
        if (Build.VERSION.SDK_INT >= 34) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        else startForeground(1, n);
        WachStart.takt(this, true);
    }

    @Override public int onStartCommand(Intent i, int flags, int id) {
        starte();
        if (i != null && RIEGELN.equals(i.getAction())) {
            Meldungen.zeige(this, "gehen", "Die Haustür wird verriegelt …", false);
            Kern k = Kern.aktuell();
            if (k != null) k.ereignis("riegeln", "", true);
        }
        return START_STICKY;
    }

    private void starte() {
        if (laeuft != this) return;
        try {
            Kern.hole(this, null);
        } catch (Exception e) {
            android.util.Log.w("HausBlick", "Wache: " + e.getMessage());
            kernWeg();
        }
    }

    @Override public void onDestroy() {
        laeuft = null;
        WachStart.takt(this, false);
        takt.removeCallbacksAndMessages(null);
        Kern k = Kern.aktuell();
        if (k != null && !k.hatHoerer()) k.ende();
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent i) { return null; }
}
