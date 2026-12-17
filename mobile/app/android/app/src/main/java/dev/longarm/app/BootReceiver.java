package dev.longarm.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

import org.json.JSONObject;

/**
 * "Start when the phone starts" (docs/android.md): after a restart longarmd
 * is gone with the shell user's processes, and wireless debugging is off.
 * With the setting on - and the permission to turn wireless debugging on,
 * which the first start granted - this starts the core and the worker
 * (PhoneWorker), as the app's Start does. Wi-Fi may come a little after
 * the boot: a failed start is tried again a few times.
 */
public class BootReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context ctx, Intent intent) {
        if (!Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction())) return;
        Context app = ctx.getApplicationContext();
        if (!PhoneWorker.canSwitchWifiDebugging(app)) return;
        PendingResult pending = goAsync();
        new Thread(() -> {
            try {
                core.Core.start(app.getFilesDir().getAbsolutePath());
                PhoneWorker.describe(app);
                JSONObject conf = new JSONObject(core.Core.phoneConf());
                if (!conf.optBoolean("startAtBoot") || conf.optString("name").isEmpty()) return;
                for (int i = 0; i < 4; i++) {
                    if (startOnce(app)) return;
                    Thread.sleep(10_000);
                }
            } catch (Exception ignored) {
                // the next time the app opens, it says what is wrong
            } finally {
                pending.finish();
            }
        }).start();
    }

    /** One start, waited for; whether longarmd runs. */
    private static boolean startOnce(Context app) throws InterruptedException {
        java.util.concurrent.CountDownLatch done = new java.util.concurrent.CountDownLatch(1);
        if (!PhoneWorker.run(app, "start", done::countDown)) return false; // another operation is under way
        done.await();
        return running();
    }

    /** longarmd answers on its port. */
    private static boolean running() {
        try (java.net.Socket s = new java.net.Socket()) {
            s.connect(new java.net.InetSocketAddress("127.0.0.1", 7701), 500);
            return true;
        } catch (Exception e) {
            return false;
        }
    }
}
