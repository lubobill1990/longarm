package dev.longarm.app;

import android.os.Bundle;
import android.webkit.WebView;

import androidx.activity.OnBackPressedCallback;

import com.getcapacitor.BridgeActivity;

public class MainActivity extends BridgeActivity {
    @Override
    public void onCreate(Bundle savedInstanceState) {
        registerPlugin(LongarmCorePlugin.class); // the Go core (docs/mobile.md)
        super.onCreate(savedInstanceState);
        // the system's Back: the page before (a machine, a terminal: back to
        // the list) - the app goes only from the first page
        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override public void handleOnBackPressed() {
                WebView w = getBridge() != null ? getBridge().getWebView() : null;
                if (w == null) {
                    leave();
                    return;
                }
                // the list is the first page (#/ or none): from there the app goes
                w.evaluateJavascript("(function(){var h=location.hash;if(h&&h!=='#'&&h!=='#/'){history.back();return true}return false})()", (r) -> {
                    if (!"true".equals(r)) leave();
                });
            }

            private void leave() {
                setEnabled(false);
                getOnBackPressedDispatcher().onBackPressed();
                setEnabled(true);
            }
        });
    }
}
