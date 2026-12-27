package de.hausblick.app;

import android.app.AlarmManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.os.SystemClock;

/** Startet die Wache nach dem Einschalten des Handys und nach einem Update wieder. */
public final class WachStart extends BroadcastReceiver {
    static final String TAKT = "takt";

    /** Weckt das Handy etwa alle zehn Minuten kurz, damit der Stand der Fritzbox beim Weggehen frisch ist. */
    static void takt(Context c, boolean an) {
        PendingIntent p = PendingIntent.getBroadcast(c, 4, new Intent(c, WachStart.class).setAction(TAKT), PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        AlarmManager m = c.getSystemService(AlarmManager.class);
        if (an) m.setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + 10 * 60000, p);
        else m.cancel(p);
    }

    @Override public void onReceive(Context c, Intent i) {
        String a = i.getAction();
        if (TAKT.equals(a)) {
            Kern k = Kern.aktuell();
            if (k != null) k.auffrischen();
            if (WachDienst.an(c)) takt(c, true);
            return;
        }
        if ((Intent.ACTION_BOOT_COMPLETED.equals(a) || Intent.ACTION_MY_PACKAGE_REPLACED.equals(a)) && WachDienst.an(c)) WachDienst.schalte(c, true);
    }
}
