package de.hausblick.app;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.graphics.drawable.Icon;
import android.speech.tts.TextToSpeech;
import java.util.Locale;

/** Benachrichtigungen und Sprachansagen; funktioniert auch ohne offene App. */
final class Meldungen {
    private static TextToSpeech stimme;
    private static boolean bereit;
    private static String offen;

    private Meldungen() { }

    static void zeige(Context c, String id, String text, boolean riegeln) {
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel("hinweise", "Hinweise", NotificationManager.IMPORTANCE_HIGH));
        Notification.Builder b = new Notification.Builder(c, "hinweise").setSmallIcon(R.drawable.tuer).setContentTitle("HausBlick")
            .setContentText(text).setStyle(new Notification.BigTextStyle().bigText(text)).setAutoCancel(true)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setContentIntent(PendingIntent.getActivity(c, 2, new Intent(c, MainActivity.class), PendingIntent.FLAG_IMMUTABLE));
        if (riegeln) b.addAction(new Notification.Action.Builder(Icon.createWithResource(c, R.drawable.tuer), "Verriegeln",
            PendingIntent.getForegroundService(c, 3, new Intent(c, WachDienst.class).setAction(WachDienst.RIEGELN), PendingIntent.FLAG_IMMUTABLE)).build());
        nm.notify(id, 2, b.build());
    }

    static void weg(Context c, String id) { c.getSystemService(NotificationManager.class).cancel(id, 2); }

    static synchronized void sprich(Context c, String text) {
        if (bereit) { stimme.speak(text, TextToSpeech.QUEUE_ADD, null, "hausblick"); return; }
        offen = text;
        if (stimme != null) return;
        stimme = new TextToSpeech(c.getApplicationContext(), s -> {
            synchronized (Meldungen.class) {
                if (s != TextToSpeech.SUCCESS) { stimme = null; return; }
                stimme.setLanguage(Locale.GERMANY);
                bereit = true;
                if (offen != null) stimme.speak(offen, TextToSpeech.QUEUE_ADD, null, "hausblick");
                offen = null;
            }
        });
    }
}
