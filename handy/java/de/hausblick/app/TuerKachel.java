package de.hausblick.app;

import android.app.PendingIntent;
import android.os.Build;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;

/** Kachel „Haustür“ in den Schnelleinstellungen. Bei gesperrtem Handy muss es zuerst entsperrt werden. */
public final class TuerKachel extends TileService {
    @Override public void onStartListening() {
        Tile t = getQsTile();
        if (t == null) return;
        t.setLabel("Haustür");
        t.setState(Tile.STATE_INACTIVE);
        t.updateTile();
    }

    @Override public void onClick() {
        if (isLocked()) unlockAndRun(this::oeffne);
        else oeffne();
    }

    @SuppressWarnings("deprecation")
    private void oeffne() {
        if (Build.VERSION.SDK_INT >= 34)
            startActivityAndCollapse(PendingIntent.getActivity(this, 1, MainActivity.tuerIntent(this), PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT));
        else
            startActivityAndCollapse(MainActivity.tuerIntent(this));
    }
}
