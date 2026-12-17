package dev.longarm.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;

import androidx.core.app.RemoteInput;

/** The pairing code typed into PhoneWorker's notification. */
public class PairingCodeReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context ctx, Intent intent) {
        Bundle in = RemoteInput.getResultsFromIntent(intent);
        CharSequence code = in == null ? null : in.getCharSequence(PhoneWorker.KEY_CODE);
        if (code != null) PhoneWorker.code(ctx.getApplicationContext(), code.toString());
    }
}
