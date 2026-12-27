package de.hausblick.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Startet die Wache nach dem Einschalten des Handys und nach einem Update wieder. */
public final class WachStart extends BroadcastReceiver {
    @Override public void onReceive(Context c, Intent i) {
        String a = i.getAction();
        if ((Intent.ACTION_BOOT_COMPLETED.equals(a) || Intent.ACTION_MY_PACKAGE_REPLACED.equals(a)) && WachDienst.an(c)) WachDienst.schalte(c, true);
    }
}
