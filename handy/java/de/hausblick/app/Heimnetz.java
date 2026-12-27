package de.hausblick.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.os.PowerManager;
import java.net.Inet4Address;

/** Sagt dem Kern, ob das Handy in einem WLAN ist. Ob es das eigene ist, erkennt der Kern an der Fritzbox; ein Standort ist nicht nötig. */
final class Heimnetz extends ConnectivityManager.NetworkCallback {
    private final Context c;
    private final Kern kern;
    private final PowerManager.WakeLock wach;
    private Network netz;
    private final BroadcastReceiver schirm = new BroadcastReceiver() {
        @Override public void onReceive(Context x, Intent i) { kern.ereignis("wach", "", true); }
    };

    Heimnetz(Context c, Kern k) {
        this.c = c;
        kern = k;
        wach = c.getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "hausblick:weggehen");
        wach.setReferenceCounted(false);
        c.getSystemService(ConnectivityManager.class).registerNetworkCallback(
            new NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build(), this);
        c.registerReceiver(schirm, new IntentFilter(Intent.ACTION_SCREEN_ON));
    }

    /** Nur im WLAN nötig; unterwegs ist die Fritzbox ohnehin nicht erreichbar. */
    synchronized void auffrischen() {
        if (netz == null) return;
        if (!wach.isHeld()) wach.acquire(20000);
        kern.ereignis("wach", "", true);
    }

    void ende() {
        try { c.getSystemService(ConnectivityManager.class).unregisterNetworkCallback(this); } catch (RuntimeException ignored) { }
        try { c.unregisterReceiver(schirm); } catch (RuntimeException ignored) { }
        if (wach.isHeld()) wach.release();
    }

    @Override public synchronized void onLinkPropertiesChanged(Network n, LinkProperties p) {
        netz = n;
        for (LinkAddress a : p.getLinkAddresses())
            if (a.getAddress() instanceof Inet4Address) { kern.ereignis("wlan", a.getAddress().getHostAddress(), true); return; }
    }

    @Override public synchronized void onLost(Network n) {
        if (!n.equals(netz)) return; // schon mit einem anderen WLAN verbunden
        netz = null;
        wach.acquire(12 * 60000); // drei Minuten abwarten, dann Tür prüfen, bei Funkloch weiter versuchen
        kern.ereignis("wlan", "", false);
    }
}
