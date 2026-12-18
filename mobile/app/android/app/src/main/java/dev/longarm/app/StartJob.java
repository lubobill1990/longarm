package dev.longarm.app;

import android.app.job.JobParameters;
import android.app.job.JobService;
import android.content.Context;

import org.json.JSONObject;

import java.net.InetSocketAddress;
import java.net.Socket;

/**
 * Starts this phone's worker after a restart (BootReceiver schedules it; the
 * phone is on Wi-Fi when it runs): the core, then PhoneWorker's start, as
 * the app's Start does. A start that did not get longarmd running is tried
 * again later (the job's backoff).
 */
public class StartJob extends JobService {
    @Override
    public boolean onStartJob(JobParameters params) {
        Context app = getApplicationContext();
        new Thread(() -> {
            boolean again = false;
            try {
                core.Core.start(app.getFilesDir().getAbsolutePath());
                PhoneWorker.describe(app);
                JSONObject conf = new JSONObject(core.Core.phoneConf());
                if (conf.optBoolean("startAtBoot") && !conf.optString("name").isEmpty() && !running()) {
                    java.util.concurrent.CountDownLatch done = new java.util.concurrent.CountDownLatch(1);
                    if (PhoneWorker.run(app, "start", done::countDown)) done.await();
                    again = !running();
                }
            } catch (Exception e) {
                again = true;
            }
            jobFinished(params, again);
        }).start();
        return true; // under way on its thread
    }

    @Override
    public boolean onStopJob(JobParameters params) {
        return !running(); // stopped early (Wi-Fi went): again later unless longarmd runs
    }

    /** longarmd answers on its port. */
    static boolean running() {
        try (Socket s = new Socket()) {
            s.connect(new InetSocketAddress("127.0.0.1", 7701), 500);
            return true;
        } catch (Exception e) {
            return false;
        }
    }
}
