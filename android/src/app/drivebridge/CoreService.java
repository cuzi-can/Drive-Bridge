package app.drivebridge;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.media.MediaScannerConnection;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Environment;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.os.storage.StorageManager;
import android.os.storage.StorageVolume;
import android.provider.Settings;
import android.util.Log;
import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.Inet4Address;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** Runs the DriveBridge core and keeps it alive while the other device is using this phone. */
public class CoreService extends Service {
    static final String STOP = "app.drivebridge.STOP";
    /** Address of the interface, or null until the core is ready. */
    static volatile String url;
    static volatile String error;

    private final Handler main = new Handler(Looper.getMainLooper());
    private Process core;
    private OutputStream control;
    private String lastInfo = "";
    private PowerManager.WakeLock wake;
    private WifiManager.WifiLock wifi;
    private WifiManager.MulticastLock multicast;

    private final Runnable tick = new Runnable() {
        @Override public void run() {
            sendInfo();
            main.postDelayed(this, 5000);
        }
    };

    @Override public IBinder onBind(Intent i) { return null; }

    @Override public int onStartCommand(Intent intent, int flags, int id) {
        if (intent != null && STOP.equals(intent.getAction())) {
            stopSelf();
            MainActivity.closeAll();
            return START_NOT_STICKY;
        }
        startForeground(1, notification());
        if (core == null) startCore();
        return START_NOT_STICKY;
    }

    private Notification notification() {
        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        nm.createNotificationChannel(new NotificationChannel("run", "Sharing status", NotificationManager.IMPORTANCE_LOW));
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1, new Intent(this, CoreService.class).setAction(STOP), PendingIntent.FLAG_IMMUTABLE);
        return new Notification.Builder(this, "run")
                .setSmallIcon(R.drawable.icon_fg)
                .setContentTitle("DriveBridge is on")
                .setContentText("Your paired device can reach this phone's files.")
                .setContentIntent(open)
                .setOngoing(true)
                .addAction(new Notification.Action.Builder(null, "Stop sharing", stop).build())
                .build();
    }

    private void startCore() {
        url = null;
        error = null;
        lastInfo = "";
        PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
        wake = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "drivebridge:core");
        wake.acquire();
        WifiManager wm = (WifiManager) getApplicationContext().getSystemService(WIFI_SERVICE);
        wifi = wm.createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "drivebridge");
        wifi.acquire();
        multicast = wm.createMulticastLock("drivebridge");
        multicast.acquire();
        String name = Settings.Global.getString(getContentResolver(), Settings.Global.DEVICE_NAME);
        if (name == null || name.isEmpty()) name = Build.MODEL;
        try {
            final Process p = new ProcessBuilder(
                    getApplicationInfo().nativeLibraryDir + "/libcore.so", "-android", "-name", name,
                    "-data", new File(getFilesDir(), "core").getPath(), "-temp", getCacheDir().getPath())
                    .redirectErrorStream(true).start();
            core = p;
            control = p.getOutputStream();
            new Thread(new Runnable() {
                @Override public void run() { readOutput(p); }
            }, "core-output").start();
            main.post(tick);
        } catch (IOException e) {
            Log.e("DriveBridge", "core", e);
            error = "The sharing engine could not start on this phone. " + e.getMessage();
        }
    }

    private void readOutput(final Process p) {
        String last = "";
        try (BufferedReader r = new BufferedReader(new InputStreamReader(p.getInputStream(), StandardCharsets.UTF_8))) {
            String line;
            while ((line = r.readLine()) != null) {
                if (line.startsWith("UI ")) url = line.substring(3);
                else if (line.startsWith("SCAN ")) MediaScannerConnection.scanFile(this, new String[] {line.substring(5)}, null, null);
                else { Log.w("DriveBridge", line); last = line; }
            }
        } catch (IOException ignored) { }
        final String why = last;
        main.post(new Runnable() {
            @Override public void run() {
                if (core != p) return; // stopped on purpose
                url = null;
                error = "The sharing engine stopped. " + why;
                stopSelf();
            }
        });
    }

    /** Tells the core about addresses and storage, which native code may not look up itself. */
    private void sendInfo() {
        try {
            JSONArray nets = new JSONArray(), ifs = new JSONArray();
            String def = "";
            ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
            LinkProperties lp = cm.getLinkProperties(cm.getActiveNetwork());
            if (lp != null && lp.getInterfaceName() != null) def = lp.getInterfaceName();
            for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                String nm = n.getName();
                if (n.isUp() && !n.isLoopback()) {
                    JSONArray as = new JSONArray();
                    for (InterfaceAddress a : n.getInterfaceAddresses()) {
                        String ip = a.getAddress().getHostAddress();
                        as.put((ip.indexOf('%') < 0 ? ip : ip.substring(0, ip.indexOf('%'))) + "/" + a.getNetworkPrefixLength());
                    }
                    ifs.put(new JSONObject().put("name", nm).put("index", n.getIndex()).put("mtu", n.getMTU()).put("addrs", as));
                }
                if (!n.isUp() || n.isLoopback() || nm.startsWith("rmnet") || nm.startsWith("ccmni") || nm.startsWith("dummy")) continue;
                for (InterfaceAddress a : n.getInterfaceAddresses())
                    if (a.getAddress() instanceof Inet4Address)
                        nets.put(a.getAddress().getHostAddress() + "/" + a.getNetworkPrefixLength());
            }
            JSONArray roots = new JSONArray();
            StorageManager sm = (StorageManager) getSystemService(STORAGE_SERVICE);
            for (StorageVolume v : sm.getStorageVolumes()) {
                if (!Environment.MEDIA_MOUNTED.equals(v.getState())) continue;
                File dir = null;
                if (Build.VERSION.SDK_INT >= 30) dir = v.getDirectory();
                else if (v.isPrimary()) dir = Environment.getExternalStorageDirectory();
                else if (v.getUuid() != null) dir = new File("/storage/" + v.getUuid());
                if (dir == null) continue;
                roots.put(new JSONObject().put("name", v.isPrimary() ? "Internal storage" : v.getDescription(this)).put("path", dir.getPath()));
            }
            String info = new JSONObject().put("nets", nets).put("roots", roots).put("ifs", ifs).put("def", def).toString();
            if (info.equals(lastInfo) || control == null) return;
            control.write((info + "\n").getBytes(StandardCharsets.UTF_8));
            control.flush();
            lastInfo = info;
        } catch (IOException | JSONException | RuntimeException e) {
            Log.w("DriveBridge", "info", e);
        }
    }

    @Override public void onTaskRemoved(Intent i) { stopSelf(); }

    @Override public void onDestroy() {
        main.removeCallbacks(tick);
        Process p = core;
        core = null;
        url = null;
        if (p != null) {
            try { control.close(); } catch (IOException ignored) { }
            p.destroy();
        }
        if (wake != null) { wake.release(); wifi.release(); multicast.release(); }
        super.onDestroy();
    }
}
