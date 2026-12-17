package dev.longarm.app;

import android.Manifest;
import android.app.Activity;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;

import androidx.core.app.NotificationCompat;
import androidx.core.app.NotificationManagerCompat;
import androidx.core.app.RemoteInput;

import com.trinadhthatakula.wadb.Wadb;
import com.trinadhthatakula.wadb.WadbSession;
import com.trinadhthatakula.wadb.WadbShellResult;

import org.json.JSONObject;

import java.io.Closeable;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import kotlin.Unit;

/**
 * This phone as a Longarm worker (docs/android.md "The app"): longarmd -
 * liblongarmd.so in the app's library dir - runs as the shell user, which
 * the app reaches through the phone's own wireless debugging (WADB). Pairing
 * once: Android's "Pair device with pairing code" dialog is in Settings, so
 * a notification takes the code (an inline reply). Then each operation
 * (start, stop, leave) connects to the local adbd and runs the core's script
 * (core.Core.phoneScript); its progress goes to the core
 * (core.Core.phoneEvent), which the page asks (GET /mapi/phone).
 *
 * The first start grants the app WRITE_SECURE_SETTINGS (the shell user may):
 * from then on it turns wireless debugging on for an operation itself - at
 * boot too (BootReceiver) - and off after when the user wants it off.
 */
final class PhoneWorker {
    static final String IDENTITY = "longarm"; // the app's adb key (Android Keystore)
    static final String CHANNEL = "pairing";
    static final int NOTIFICATION = 7701;
    static final String KEY_CODE = "code";
    private static final String ADB_WIFI = "adb_wifi_enabled";

    private static final Handler main = new Handler(Looper.getMainLooper());
    private static Closeable pairing; // the pairing dialog's discovery (main thread)
    private static volatile int pairingPort;
    private static volatile boolean busy;

    private PhoneWorker() {}

    /** The core learns where longarmd is and what the phone is. */
    static void describe(Context ctx) {
        try {
            core.Core.setPhone(ctx.getApplicationInfo().nativeLibraryDir, ctx.getPackageName(), Build.MODEL, Build.VERSION.SDK_INT);
        } catch (Exception e) {
            // the core isn't running: the next start says it again
        }
    }

    private static void event(String op, String phase) {
        core.Core.phoneEvent(op, phase, "", "", false);
    }

    private static void done(String op, String error, String output) {
        core.Core.phoneEvent(op, "", error == null ? "" : error, output == null ? "" : output, true);
    }

    // ------------------------------------------------------------ pairing

    /** Pairing: wait for the pairing dialog (Developer options open), then a notification asks for its code. */
    static void pair(Activity a) {
        if (!Wadb.isSupported()) {
            done("pair", "Wireless debugging needs Android 12 or later: start longarmd from a computer (adb).", null);
            return;
        }
        Context ctx = a.getApplicationContext();
        if (Build.VERSION.SDK_INT >= 33 && ctx.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            a.requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, 1);
        }
        channel(ctx);
        event("pair", "Turn on Wireless debugging, tap \"Pair device with pairing code\" and keep the code showing");
        main.post(() -> {
            closePairing();
            try {
                pairing = Wadb.discoverPairingPort(ctx, port -> {
                    if (port != null) {
                        pairingPort = port;
                        askCode(ctx, null);
                        event("pair", "Enter the code in Longarm's notification");
                    }
                    return Unit.INSTANCE;
                }, err -> {
                    done("pair", "Looking for the pairing dialog: " + err.getMessage(), null);
                    return Unit.INSTANCE;
                });
            } catch (Exception e) {
                done("pair", e.getMessage(), null);
            }
        });
        // Developer options, at Wireless debugging where the phone supports it
        Intent i = new Intent(Settings.ACTION_APPLICATION_DEVELOPMENT_SETTINGS);
        i.putExtra(":settings:fragment_args_key", "toggle_adb_wireless");
        i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        try {
            a.startActivity(i);
        } catch (Exception e) {
            a.startActivity(new Intent(Settings.ACTION_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        }
    }

    private static void closePairing() {
        if (pairing != null) {
            try {
                pairing.close();
            } catch (Exception ignored) {
            }
            pairing = null;
        }
    }

    private static void channel(Context ctx) {
        NotificationChannel ch = new NotificationChannel(CHANNEL, "Pairing", NotificationManager.IMPORTANCE_HIGH);
        ch.setDescription("The wireless debugging code, to make this phone a worker");
        ctx.getSystemService(NotificationManager.class).createNotificationChannel(ch);
    }

    /** The notification with a reply field for the code; note: why the last one failed. */
    private static void askCode(Context ctx, String note) {
        RemoteInput input = new RemoteInput.Builder(KEY_CODE).setLabel("Pairing code").build();
        Intent reply = new Intent(ctx, PairingCodeReceiver.class);
        PendingIntent pi = PendingIntent.getBroadcast(ctx, 0, reply, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_MUTABLE);
        NotificationCompat.Action act = new NotificationCompat.Action.Builder(0, "Enter pairing code", pi).addRemoteInput(input).build();
        NotificationCompat.Builder n = new NotificationCompat.Builder(ctx, CHANNEL)
                .setSmallIcon(R.mipmap.ic_launcher)
                .setContentTitle("Pair Longarm with wireless debugging")
                .setContentText(note != null ? note : "Enter the six-digit code Android shows")
                .setPriority(NotificationCompat.PRIORITY_HIGH)
                .setOngoing(true)
                .addAction(act);
        try {
            NotificationManagerCompat.from(ctx).notify(NOTIFICATION, n.build());
        } catch (SecurityException e) {
            done("pair", "Longarm may not show notifications: allow them in the app's settings, then pair again", null);
        }
    }

    /** The code from the notification (PairingCodeReceiver). */
    static void code(Context ctx, String code) {
        new Thread(() -> {
            event("pair", "Pairing…");
            try {
                Wadb.pair(pairingPort, code.trim(), IDENTITY, "Longarm");
                main.post(PhoneWorker::closePairing);
                NotificationManagerCompat.from(ctx).cancel(NOTIFICATION);
                done("pair", null, null);
            } catch (Exception e) {
                String why = e.getMessage() == null ? e.toString() : e.getMessage();
                askCode(ctx, "Did not pair (" + why + "): try the code again");
                event("pair", "Did not pair: " + why + ". Enter the code again in the notification");
            }
        }).start();
    }

    // ------------------------------------------------------------ operations

    static boolean canSwitchWifiDebugging(Context ctx) {
        return ctx.checkSelfPermission(Manifest.permission.WRITE_SECURE_SETTINGS) == PackageManager.PERMISSION_GRANTED;
    }

    /**
     * Runs op's script (start, stop, leave) as the shell user, then after (if
     * any); false: another operation is under way (after does not run).
     */
    static synchronized boolean run(Context ctx, String op, Runnable after) {
        if (busy) return false;
        busy = true;
        new Thread(() -> {
            try {
                done(op, runNow(ctx.getApplicationContext(), op), null);
            } catch (Failure f) {
                done(op, f.getMessage(), f.output);
            } finally {
                busy = false;
                if (after != null) after.run();
            }
        }).start();
        return true;
    }

    static final class Failure extends Exception {
        final String output;

        Failure(String msg, String output) {
            super(msg);
            this.output = output;
        }
    }

    /** null: it went well (blocking). */
    private static String runNow(Context ctx, String op) throws Failure {
        if (!Wadb.isSupported()) throw new Failure("Wireless debugging needs Android 12 or later: use the adb command instead", null);
        String script;
        try {
            script = core.Core.phoneScript(op);
        } catch (Exception e) {
            throw new Failure(e.getMessage(), null);
        }
        ContentResolver cr = ctx.getContentResolver();
        boolean mine = canSwitchWifiDebugging(ctx);
        boolean wasOn = Settings.Global.getInt(cr, ADB_WIFI, 0) == 1;
        if (!wasOn && mine) {
            event(op, "Turning wireless debugging on");
            Settings.Global.putInt(cr, ADB_WIFI, 1);
        }
        try {
            event(op, "Looking for wireless debugging");
            int port = connectionPort(ctx, 15);
            if (port <= 0) {
                throw new Failure(wasOn || mine
                        ? "Wireless debugging did not answer: is the phone on Wi-Fi?"
                        : "Turn on Wireless debugging (Developer options) and try again: the phone must be on Wi-Fi", null);
            }
            event(op, "Running as the shell user");
            WadbShellResult r;
            try (WadbSession s = Wadb.connect(port, IDENTITY)) {
                r = s.shell(script, 60_000);
            } catch (Exception e) {
                String why = e.getMessage() == null ? e.toString() : e.getMessage();
                throw new Failure("Could not connect to wireless debugging (" + why + "): pair again if it was forgotten", null);
            }
            if (r.getExitCode() != 0) {
                String err = r.getStderr().trim();
                throw new Failure(err.isEmpty() ? op + " failed (exit " + r.getExitCode() + ")" : err, r.getStdout());
            }
            return null;
        } finally {
            // off again: as it was, or because the user wants it off once longarmd runs
            if (canSwitchWifiDebugging(ctx) && (!wasOn || wifiOffWanted())) {
                Settings.Global.putInt(cr, ADB_WIFI, 0);
            }
        }
    }

    private static boolean wifiOffWanted() {
        try {
            return new JSONObject(core.Core.phoneConf()).optBoolean("wifiOff");
        } catch (Exception e) {
            return false;
        }
    }

    /** The local adbd's TLS port, discovered within secs (0: none). */
    private static int connectionPort(Context ctx, int secs) {
        CountDownLatch found = new CountDownLatch(1);
        AtomicInteger port = new AtomicInteger();
        Closeable[] d = new Closeable[1];
        main.post(() -> {
            try {
                d[0] = Wadb.discoverConnectionPort(ctx, p -> {
                    if (p != null && p > 0) {
                        port.set(p);
                        found.countDown();
                    }
                    return Unit.INSTANCE;
                }, err -> {
                    found.countDown();
                    return Unit.INSTANCE;
                });
            } catch (Exception e) {
                found.countDown();
            }
        });
        try {
            found.await(secs, TimeUnit.SECONDS);
        } catch (InterruptedException ignored) {
        }
        main.post(() -> {
            if (d[0] != null) {
                try {
                    d[0].close();
                } catch (Exception ignored) {
                }
            }
        });
        return port.get();
    }
}
