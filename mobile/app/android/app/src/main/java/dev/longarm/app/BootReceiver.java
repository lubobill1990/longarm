package dev.longarm.app;

import android.app.job.JobInfo;
import android.app.job.JobScheduler;
import android.content.BroadcastReceiver;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.os.Build;

/**
 * "Start when the phone starts" (docs/android.md): after a restart longarmd
 * is gone with the shell user's processes, and wireless debugging is off.
 * With the permission to turn wireless debugging on (the first start
 * granted it) this schedules StartJob: it runs once the phone is on Wi-Fi
 * (wireless debugging needs it), which may be a while after the boot, and
 * has the minutes a receiver does not (Android ends one after 60 s).
 * StartJob checks the setting itself.
 */
public class BootReceiver extends BroadcastReceiver {
    static final int JOB = 7701;

    @Override
    public void onReceive(Context ctx, Intent intent) {
        if (!Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction())) return;
        Context app = ctx.getApplicationContext();
        // (the permission comes only from a start through wireless debugging: Android 12+)
        if (Build.VERSION.SDK_INT < 31 || !PhoneWorker.canSwitchWifiDebugging(app)) return;
        // Wi-Fi, which wireless debugging needs - not an internet connection the
        // phone validated (NETWORK_TYPE_UNMETERED would wait for that)
        NetworkRequest wifi = new NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .build();
        JobInfo job = new JobInfo.Builder(JOB, new ComponentName(app, StartJob.class))
                .setRequiredNetwork(wifi)
                .setBackoffCriteria(30_000, JobInfo.BACKOFF_POLICY_EXPONENTIAL)
                .build();
        app.getSystemService(JobScheduler.class).schedule(job);
    }
}
