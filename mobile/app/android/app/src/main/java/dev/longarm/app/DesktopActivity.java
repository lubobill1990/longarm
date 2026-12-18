package dev.longarm.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.res.ColorStateList;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.graphics.Matrix;
import android.graphics.SurfaceTexture;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.media.MediaCodec;
import android.media.MediaFormat;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.GestureDetector;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.Surface;
import android.view.TextureView;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebView;
import android.widget.FrameLayout;
import android.widget.ImageButton;
import android.widget.ImageView;
import android.widget.TextView;

import org.json.JSONObject;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;

/**
 * Longarm's remote desktop on Android (docs/mobile.md): the Go core's stream
 * (core.Core.openDesktop) decoded by MediaCodec into a TextureView. Two touch
 * modes: the trackpad - drag moves the pointer, tap clicks, two-finger tap
 * right-clicks, long press then drag drags - and direct touch - tap clicks
 * where you touch, drag drags (selects), hold right-clicks; both: pinch zooms
 * (around the fingers), three fingers (or two side by side) scroll, two
 * fingers move a zoomed view; four fingers swipe screens / workspaces, all
 * windows, the desktop.
 *
 * The bar along the bottom is a web page of the core's (#/desk/<worker>,
 * web/src/mobile/DeskBar.tsx) in a WebView of its own: the tab bar (the
 * touch mode, all windows, the keyboard, settings), the terminal's keyboard,
 * the settings sheet. It posts messages (the LongarmDesk interface); this
 * sends it the touch mode and the desktop's settings (window.longarmDesk).
 */
public class DesktopActivity extends Activity implements core.DesktopListener {
    public static final String EXTRA_WORKER = "worker";

    // PC/AT set-1 scan codes (DesktopKey): a hardware keyboard's keys
    static final int SC_ESC = 0x01, SC_BACKSPACE = 0x0E, SC_TAB = 0x0F, SC_ENTER = 0x1C,
            SC_UP = 0xE048, SC_DOWN = 0xE050, SC_LEFT = 0xE04B, SC_RIGHT = 0xE04D, SC_DELETE = 0xE053;

    private final Handler ui = new Handler(Looper.getMainLooper());
    private core.Desktop desktop;
    private TextureView view;
    private Surface surface;
    private MediaCodec codec;
    private Thread drain;
    private int width, height; // the remote display
    private float zoom = 1f, panX = 0f, panY = 0f;
    private float cx, cy; // the remote pointer, display pixels
    private boolean dragging;
    private ImageView cursor;
    private int hotX, hotY;
    private TextView note;
    private WebView bar;
    private static final int FILE_CHOOSER = 7;
    private android.webkit.ValueCallback<Uri[]> fileCallback; // the bar's file picker, waiting
    private int barHeight; // px, as the page says (its CSS px are dp)
    private int sideWidth; // px: the bar as a column on the right (sideways), else 0 - along the bottom
    private int over; // px of the bar's height or column's width over the picture (the actions panel): the picture stays put
    private boolean inPiP; // the floating window: the picture alone
    private volatile boolean pictureSeen; // "Connecting…" stays until the first frame
    private int navBottom; // px: the gesture bar / navigation buttons (sideways the picture keeps above them)
    private TextView stats; // top right: the stream's rate, total, time (tap: more)
    private boolean statsMore;
    private volatile String level = ""; // auto's quality level now, for the stats' details
    private long[] lastStats = new long[4]; // bytes/s, total, seconds, fps
    private String worker;
    private String preset; // the quality asked for (internal/rdesk/quality): saved for next time
    private boolean direct; // direct touch (tap where you touch) rather than the trackpad: saved too
    private volatile long lastLocal; // when the pointer last moved here (uptime ms)
    private volatile String info = "null"; // the desktop's settings (the core's Info JSON)

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON | WindowManager.LayoutParams.FLAG_FULLSCREEN);
        worker = getIntent().getStringExtra(EXTRA_WORKER);
        preset = getSharedPreferences("desktop", MODE_PRIVATE).getString("quality", "auto");
        direct = "direct".equals(getSharedPreferences("desktop", MODE_PRIVATE).getString("touch", "trackpad"));
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);
        view = new TextureView(this);
        root.addView(view, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        cursor = new ImageView(this);
        root.addView(cursor, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        note = new TextView(this);
        note.setTextColor(Color.WHITE);
        note.setBackgroundColor(0xAA000000);
        note.setPadding(24, 12, 24, 12);
        note.setElevation(dp(16)); // over the bar's web view (its panel), whatever the order
        note.setText("Connecting to " + worker + "…");
        root.addView(note, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.CENTER));
        stats = statsView();
        root.addView(stats, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.TOP | Gravity.END));
        barHeight = dp(64);
        bar = makeBar();
        root.addView(bar, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, barHeight, Gravity.BOTTOM));
        setContentView(root);
        // the gesture bar / navigation buttons: the bar stays above them
        // and above the keyboard: a full-screen window isn't resized for it
        // (adjustResize), so from Android 11 the IME's inset places the bar
        if (android.os.Build.VERSION.SDK_INT >= 30) getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_NOTHING);
        root.setOnApplyWindowInsetsListener((v, insets) -> {
            int under;
            if (android.os.Build.VERSION.SDK_INT >= 30) {
                under = Math.max(insets.getInsets(android.view.WindowInsets.Type.ime()).bottom,
                        insets.getInsets(android.view.WindowInsets.Type.navigationBars()).bottom);
            } else {
                int b = insets.getSystemWindowInsetBottom();
                under = b > dp(80) ? 0 : b; // the keyboard: adjustResize has it
            }
            int nav = android.os.Build.VERSION.SDK_INT >= 30 ? insets.getInsets(android.view.WindowInsets.Type.navigationBars()).bottom : 0;
            if (nav != navBottom) {
                navBottom = nav;
                ui.post(this::layout);
            }
            FrameLayout.LayoutParams p = (FrameLayout.LayoutParams) bar.getLayoutParams();
            if (sideWidth > 0) under = 0; // a column on the right: the whole height
            if (p.bottomMargin != under) {
                p.bottomMargin = under;
                bar.setLayoutParams(p);
            }
            return insets;
        });
        // the keyboard (adjustResize) or the bar changed the picture's room
        root.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> layout());

        view.setSurfaceTextureListener(new TextureView.SurfaceTextureListener() {
            @Override public void onSurfaceTextureAvailable(SurfaceTexture st, int w, int h) {
                surface = new Surface(st);
                open();
            }
            @Override public void onSurfaceTextureSizeChanged(SurfaceTexture st, int w, int h) { layout(); }
            @Override public boolean onSurfaceTextureDestroyed(SurfaceTexture st) { return true; }
            @Override public void onSurfaceTextureUpdated(SurfaceTexture st) { }
        });
        gestures(root);
        // Android 13+: Back comes this way (predictive back: onBackPressed isn't called from targetSdk 36)
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, this::back);
        }
    }

    // ---------------------------------------------------------------- the bar (a WebView)

    @SuppressLint({"SetJavaScriptEnabled", "AddJavascriptInterface"})
    private WebView makeBar() {
        WebView w = new WebView(this);
        w.setBackgroundColor(Color.TRANSPARENT);
        w.getSettings().setJavaScriptEnabled(true);
        w.getSettings().setDomStorageEnabled(true);
        w.setVerticalScrollBarEnabled(false);
        w.setHorizontalScrollBarEnabled(false);
        w.setOverScrollMode(View.OVER_SCROLL_NEVER);
        // the bar's "Send file" (<input type=file>): the system's picker
        w.setWebChromeClient(new android.webkit.WebChromeClient() {
            @Override public boolean onShowFileChooser(WebView v, android.webkit.ValueCallback<Uri[]> cb, FileChooserParams p) {
                if (fileCallback != null) fileCallback.onReceiveValue(null);
                fileCallback = cb;
                android.content.Intent i = p.createIntent();
                i.putExtra(android.content.Intent.EXTRA_ALLOW_MULTIPLE, p.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE);
                try {
                    startActivityForResult(i, FILE_CHOOSER);
                } catch (Exception e) {
                    fileCallback = null;
                    return false;
                }
                return true;
            }
        });        w.addJavascriptInterface(new Object() {
            @JavascriptInterface public void post(String json) { ui.post(() -> received(json)); }
        }, "LongarmDesk");
        String page = LongarmCorePlugin.pageURL;
        if (page != null) w.loadUrl(page.split("#")[0] + "#/desk/" + Uri.encode(worker));
        return w;
    }

    /** a message from the bar (DeskBar.tsx post) */
    private void received(String json) {
        try {
            JSONObject m = new JSONObject(json);
            core.Desktop d = desktop;
            switch (m.optString("t")) {
                case "ready": tell(); break;
                case "height": {
                    int h = dp((int) Math.ceil(m.optDouble("h", 64)));
                    int o = dp((int) Math.ceil(m.optDouble("over", 0)));
                    if (h != barHeight || sideWidth != 0 || o != over) {
                        barHeight = h;
                        sideWidth = 0;
                        over = o;
                        stats.setAlpha(1);
                        FrameLayout.LayoutParams lp = (FrameLayout.LayoutParams) bar.getLayoutParams();
                        lp.width = ViewGroup.LayoutParams.MATCH_PARENT;
                        lp.height = h;
                        lp.gravity = Gravity.BOTTOM;
                        bar.setLayoutParams(lp);
                        layout();
                    }
                    break;
                }
                case "side": { // sideways: the bar a column on the right, the picture the height
                    int w = dp((int) Math.ceil(m.optDouble("w", 72)));
                    int o = dp((int) Math.ceil(m.optDouble("over", 0)));
                    if (w != sideWidth || o != over) {
                        sideWidth = w;
                        over = o;
                        stats.setAlpha(o > 0 ? 0 : 1); // the drawer open: it would sit on it
                        FrameLayout.LayoutParams lp = (FrameLayout.LayoutParams) bar.getLayoutParams();
                        lp.width = w;
                        lp.height = ViewGroup.LayoutParams.MATCH_PARENT;
                        lp.gravity = Gravity.END | Gravity.TOP;
                        lp.bottomMargin = 0;
                        bar.setLayoutParams(lp);
                        layout();
                    }
                    break;
                }
                case "pip": // the floating window: the picture over other apps
                    if (android.os.Build.VERSION.SDK_INT >= 26 && width > 0) {
                        float r = Math.max(1 / 2.39f, Math.min(2.39f, width / (float) height)); // what the system takes
                        enterPictureInPictureMode(new android.app.PictureInPictureParams.Builder()
                                .setAspectRatio(new android.util.Rational(Math.round(r * 1000), 1000)).build());
                    } else {
                        note("No floating window on this device");
                    }
                    break;
                case "rotate": // the other orientation, held
                    setRequestedOrientation(landscape() ? android.content.pm.ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                            : android.content.pm.ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE);
                    break;
                case "text": type(m.optString("s")); break;
                case "key": if (d != null) d.press(m.optString("key"), m.optString("mods")); break;
                case "mode": toggleMode(); break;
                case "quality":
                    preset = m.optString("preset");
                    getSharedPreferences("desktop", MODE_PRIVATE).edit().putString("quality", preset).apply();
                    String p = preset;
                    if (d != null) new Thread(() -> { try { d.setQuality(p); } catch (Exception ignored) { } }).start();
                    break;
                case "option": if (d != null) d.setOption(m.optString("name"), m.optBoolean("on")); break;
                case "display": if (d != null) d.switchDisplay(m.optInt("index")); break;
                case "cad": if (d != null) d.secureAttention(); break;
                case "note": note(m.optString("text")); break;
                case "keyboard": // the bar's input has the focus: the keyboard up
                    bar.requestFocus();
                    ((android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).showSoftInput(bar, 0);
                    break;
                case "close": finish(); break;
            }
        } catch (Exception ignored) {
            // a key the core doesn't know, a broken message: nothing to do
        }
    }

    /** the panel open: a tap on the picture closes it (UU's way), it doesn't click */
    private boolean closePanel() {
        if (over <= 0) return false;
        bar.evaluateJavascript("window.longarmDesk && window.longarmDesk({closePanel: true})", null);
        return true;
    }

    /** Back: the bar's panel or keyboard first, then - asked - out of the desktop (a swipe from the edge mid-drag doesn't end it) */
    @Override public void onBackPressed() { back(); }

    private void back() {
        bar.evaluateJavascript("window.longarmDeskBack ? window.longarmDeskBack() : false", (r) -> {
            if ("true".equals(r)) return;
            new android.app.AlertDialog.Builder(this)
                    .setMessage("Leave the desktop of " + worker + "?")
                    .setPositiveButton("Leave", (d, w) -> finish())
                    .setNegativeButton("Stay", null)
                    .show();
        });
    }

    /** the bar's state: the touch mode, the desktop's settings */
    private void tell() {
        bar.evaluateJavascript("window.longarmDesk && window.longarmDesk({mode: '" + (direct ? "touch" : "trackpad") + "', landscape: " + landscape() + ", info: " + info + "})", null);
    }

    private boolean landscape() {
        return getResources().getConfiguration().orientation == android.content.res.Configuration.ORIENTATION_LANDSCAPE;
    }

    /** the floating window: the picture alone - no bar, no stats; back: as before */
    @Override public void onPictureInPictureModeChanged(boolean pip, android.content.res.Configuration c) {
        super.onPictureInPictureModeChanged(pip, c);
        inPiP = pip;
        bar.setVisibility(pip ? View.GONE : View.VISIBLE);
        stats.setVisibility(pip ? View.GONE : View.VISIBLE);
        note.setVisibility(View.GONE);
        ui.post(this::layout);
    }

    @Override public void onConfigurationChanged(android.content.res.Configuration c) {
        super.onConfigurationChanged(c);
        tell(); // the bar: a column sideways
    }

    /** top right, small: the stream's rate, its total and the time; a tap adds the frame rate and quality (stats) */
    private TextView statsView() {
        TextView t = new TextView(this);
        t.setTextColor(0xE6FFFFFF);
        t.setTextSize(11);
        t.setTypeface(android.graphics.Typeface.MONOSPACE);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(0x66000000);
        bg.setCornerRadius(dp(8));
        t.setBackground(bg);
        t.setPadding(dp(6), dp(3), dp(6), dp(3));
        t.setVisibility(View.GONE);
        t.setOnClickListener(v -> { statsMore = !statsMore; showStats(); });
        return t;
    }

    private void showStats() {
        if (inPiP) return;
        long[] s = lastStats;
        String text = "↓ " + bytes(s[0]) + "/s · " + bytes(s[1]) + " · " + duration((int) s[2]);
        if (statsMore) text += "\n" + s[3] + " fps" + (level.isEmpty() ? "" : " · " + level);
        stats.setText(text);
        stats.setVisibility(View.VISIBLE);
        FrameLayout.LayoutParams lp = (FrameLayout.LayoutParams) stats.getLayoutParams();
        lp.setMargins(0, dp(8), sideWidth + dp(8), 0);
        stats.setLayoutParams(lp);
    }

    static String bytes(long n) {
        if (n >= 1L << 30) return String.format(java.util.Locale.ROOT, "%.1f GB", n / (double) (1L << 30));
        if (n >= 1L << 20) return String.format(java.util.Locale.ROOT, "%.1f MB", n / (double) (1L << 20));
        if (n >= 1L << 10) return String.format(java.util.Locale.ROOT, "%.0f KB", n / (double) (1L << 10));
        return n + " B";
    }

    static String duration(int s) {
        return s >= 3600 ? String.format(java.util.Locale.ROOT, "%d:%02d:%02d", s / 3600, s / 60 % 60, s % 60)
                : String.format(java.util.Locale.ROOT, "%d:%02d", s / 60, s % 60);
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    private void open() {
        new Thread(() -> {
            try {
                desktop = core.Core.openDesktop(worker, 0, 30, 0, preset, this);
            } catch (Exception e) {
                String msg = e.getMessage() == null ? e.toString() : e.getMessage();
                ui.post(() -> note.setText("Can't open the desktop of " + worker + ": " + msg));
            }
        }).start();
    }

    // ---------------------------------------------------------------- the stream (a core thread)

    @Override public void started(long w, long h, String codecName, long displays) {
        int oldW = width, oldH = height;
        width = (int) w;
        height = (int) h;
        // the same desktop in other pixels (auto quality's level, a
        // reconnect): it fills the same room, so the zoom and where it was
        // moved stay - the pointer at the same spot of it; another display
        // (or turned): fitted again
        boolean same = oldW > 0 && oldH > 0 && width > 0 && height > 0
                && Math.abs((float) oldW / oldH - (float) width / height) < 0.01f;
        if (same) {
            cx = cx * width / oldW;
            cy = cy * height / oldH;
        } else {
            cx = width / 2f;
            cy = height / 2f;
        }
        stopCodec();
        try {
            MediaFormat f = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height);
            codec = MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_VIDEO_AVC);
            codec.configure(f, surface, null, 0);
            codec.start();
            MediaCodec c = codec;
            drain = new Thread(() -> drain(c));
            drain.start();
        } catch (Exception e) {
            ui.post(() -> note.setText("No H.264 decoder: " + e));
            return;
        }
        boolean first = !shownHint;
        shownHint = true;
        ui.post(() -> {
            if (!same) zoom = 1f;
            if (pictureSeen) note.setVisibility(View.GONE); // the first picture: when its frame shows
            layout();
            if (first) hint();
        });
    }

    private boolean shownHint;

    @Override public void frame(byte[] data, boolean key, long seq) {
        MediaCodec c = codec;
        if (c == null) return;
        try {
            int i = c.dequeueInputBuffer(50_000);
            if (i < 0) { // the decoder is behind: drop this one, start again from a key frame
                desktop.keyframe();
                desktop.ack(seq);
                return;
            }
            ByteBuffer in = c.getInputBuffer(i);
            in.clear();
            in.put(data);
            c.queueInputBuffer(i, 0, data.length, System.nanoTime() / 1000, 0);
            if (!pictureSeen) {
                pictureSeen = true;
                ui.post(() -> { if (note.getText().toString().startsWith("Connecting")) note.setVisibility(View.GONE); });
            }
        } catch (Exception e) {
            desktop.keyframe();
        }
        desktop.ack(seq);
    }

    private void drain(MediaCodec c) {
        MediaCodec.BufferInfo bi = new MediaCodec.BufferInfo();
        while (codec == c) {
            try {
                int o = c.dequeueOutputBuffer(bi, 100_000);
                if (o >= 0) c.releaseOutputBuffer(o, true);
            } catch (Exception e) {
                return;
            }
        }
    }

    private void stopCodec() {
        MediaCodec c = codec;
        codec = null;
        if (c != null) {
            try { c.stop(); } catch (Exception ignored) { }
            c.release();
        }
    }

    @Override public void cursor(long x, long y, boolean visible, long shapeID, long w, long h, long hx, long hy, byte[] bgra) {
        // The worker's position, unless the pointer moved here a moment ago:
        // its reports lag behind ours, and taking them made it jump back.
        if (!dragging && android.os.SystemClock.uptimeMillis() - lastLocal > 1000) { cx = x; cy = y; }
        Bitmap bmp = null;
        if (bgra != null && w > 0 && h > 0 && bgra.length >= w * h * 4) {
            int[] px = new int[(int) (w * h)];
            ByteBuffer.wrap(bgra).order(ByteOrder.LITTLE_ENDIAN).asIntBuffer().get(px); // BGRA bytes = ARGB ints
            bmp = Bitmap.createBitmap(px, (int) w, (int) h, Bitmap.Config.ARGB_8888);
            hotX = (int) hx;
            hotY = (int) hy;
        }
        Bitmap shape = bmp;
        ui.post(() -> {
            if (shape != null) cursor.setImageBitmap(shape);
            cursor.setVisibility(visible ? View.VISIBLE : View.INVISIBLE);
            placeCursor();
        });
    }

    // the quality in force reaches the bar with the settings (info)
    @Override public void quality(String asked, String lvl, long fps, long kbps) { level = lvl == null ? "" : lvl; }

    @Override public void stats(long bps, long total, long secs, long fps) {
        lastStats = new long[] {bps, total, secs, fps};
        ui.post(this::showStats);
    }

    @Override public void info(String json) {
        if (json == null || json.isEmpty()) return;
        info = json;
        ui.post(this::tell);
    }

    @Override public void note(String text) {
        ui.post(() -> { note.setText(text); placeNote(); note.setVisibility(View.VISIBLE); ui.postDelayed(() -> note.setVisibility(View.GONE), 4000); });
    }

    /** a note: over everything (the panel's view too), in the middle of the picture that shows */
    private void placeNote() {
        View root = (View) note.getParent();
        int rw = root.getWidth(), rh = root.getHeight();
        if (rw == 0) return;
        // the part of the picture that shows: left of the column, above the bar and its panel
        int vw = sideWidth > 0 ? rw - sideWidth : rw;
        int vh = sideWidth > 0 ? rh - navBottom : rh - barHeight - ((FrameLayout.LayoutParams) bar.getLayoutParams()).bottomMargin;
        note.setMaxWidth(Math.max(dp(120), vw - dp(32)));
        note.measure(View.MeasureSpec.makeMeasureSpec(vw - dp(32), View.MeasureSpec.AT_MOST), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.TOP | Gravity.START);
        lp.leftMargin = Math.max(0, (vw - note.getMeasuredWidth()) / 2);
        lp.topMargin = Math.max(dp(8), (vh - note.getMeasuredHeight()) / 2);
        note.setLayoutParams(lp);
        note.bringToFront();
    }

    @Override public void ended(String err) {
        if (err == null || err.isEmpty()) return;
        ui.post(() -> { note.setText("Disconnected: " + err); note.setVisibility(View.VISIBLE); });
    }

    // ---------------------------------------------------------------- picture and pointer

    /** the room for the picture: above the bar (the keyboard: adjustResize took its part) */
    /** the room for the picture's width: left of the bar's column (sideways) */
    private float areaW() {
        if (inPiP) return Math.max(1, view.getWidth());
        return Math.max(1, view.getWidth() - sideWidth + (sideWidth > 0 ? over : 0));
    }

    private float areaH() {
        if (inPiP) return Math.max(1, view.getHeight());
        if (sideWidth > 0) return Math.max(1, view.getHeight() - navBottom);
        return Math.max(1, view.getHeight() - barHeight + over - ((FrameLayout.LayoutParams) bar.getLayoutParams()).bottomMargin);
    }

    /** fit: the remote display letterboxed in the area, then zoom and pan */
    private float fit() {
        if (width == 0 || view.getWidth() == 0) return 1f;
        return Math.min(areaW() / width, areaH() / height);
    }

    /** Places the picture: centred at zoom 1; zoomed, where two fingers moved it (panX, panY), kept on the area. */
    private void layout() {
        if (width == 0 || view.getWidth() == 0) return;
        float s = fit() * zoom;
        float w = width * s, h = height * s;
        float aw = areaW(), ah = areaH();
        if (zoom <= 1) {
            panX = (aw - w) / 2;
            panY = (ah - h) / 2;
        } else {
            panX = w <= aw ? (aw - w) / 2 : clamp(panX, aw - w, 0);
            panY = h <= ah ? (ah - h) / 2 : clamp(panY, ah - h, 0);
        }
        Matrix m = new Matrix();
        m.setScale(w / view.getWidth(), h / view.getHeight());
        m.postTranslate(panX, panY);
        view.setTransform(m);
        view.invalidate();
        placeCursor();
    }

    private void placeCursor() {
        float s = fit() * zoom;
        // the trackpad's pointer is what one follows: never smaller than a finger can track
        float k = Math.max(1f, zoom * 0.75f);
        if (!direct && cursor.getHeight() > 0) k = Math.max(k, dp(22) / (float) cursor.getHeight());
        cursor.setScaleX(k);
        cursor.setScaleY(k);
        cursor.setPivotX(0);
        cursor.setPivotY(0);
        cursor.setTranslationX(panX + cx * s - hotX * k); // scaled from its top left: the hotspot too
        cursor.setTranslationY(panY + cy * s - hotY * k);
    }

    private static float clamp(float v, float lo, float hi) { return Math.max(lo, Math.min(hi, v)); }

    /** the pointer moved here: the worker's cursor reports lag behind it, so they're ignored a moment (cursor) */
    private void movedLocally() {
        lastLocal = android.os.SystemClock.uptimeMillis();
        if (desktop != null) desktop.mouse((long) cx, (long) cy, 0, false);
    }

    /** trackpad: the pointer moves by the finger's way, a little faster; zoomed, the view follows it near the edges */
    private void moveBy(float dx, float dy) {
        float s = fit() * zoom;
        cx = clamp(cx + dx / s * 1.4f, 0, width - 1);
        cy = clamp(cy + dy / s * 1.4f, 0, height - 1);
        movedLocally();
        if (zoom > 1) {
            float m = dp(40), px = panX + cx * s, py = panY + cy * s;
            if (px < m) panX += m - px; else if (px > areaW() - m) panX -= px - (areaW() - m);
            if (py < m) panY += m - py; else if (py > areaH() - m) panY -= py - (areaH() - m);
            layout();
        } else {
            placeCursor();
        }
    }

    /** direct touch: the pointer goes under the finger */
    private void moveTo(float vx, float vy) {
        float s = fit() * zoom;
        cx = clamp((vx - panX) / s, 0, width - 1);
        cy = clamp((vy - panY) / s, 0, height - 1);
        movedLocally();
        placeCursor();
    }

    private void button(int button, boolean down) {
        lastLocal = android.os.SystemClock.uptimeMillis();
        if (desktop != null) desktop.mouse((long) cx, (long) cy, button, down);
    }

    private void click(int button) {
        button(button, true);
        button(button, false);
    }

    /** the bar's mode tab: trackpad (the pointer moves by the finger) or direct touch (it goes where you touch) */
    private void toggleMode() {
        direct = !direct;
        getSharedPreferences("desktop", MODE_PRIVATE).edit().putString("touch", direct ? "direct" : "trackpad").apply();
        tell();
        hint();
    }

    /** the mode, in a line (the gestures: Actions → Gestures, when wanted) */
    private void hint() {
        note(direct ? "Touch: a tap clicks there · Actions → Gestures for the rest" : "Mouse pointer: drag moves it, a tap clicks · Actions → Gestures for the rest");
    }

    private void gestures(View root) {
        final float slop = android.view.ViewConfiguration.get(this).getScaledTouchSlop();
        GestureDetector g = new GestureDetector(this, new GestureDetector.SimpleOnGestureListener() {
            @Override public boolean onSingleTapConfirmed(MotionEvent e) {
                if (closePanel()) return true;
                if (direct) moveTo(e.getX(), e.getY());
                click(1);
                return true;
            }
            @Override public boolean onDoubleTap(MotionEvent e) {
                if (closePanel()) return true;
                if (direct) moveTo(e.getX(), e.getY());
                click(1);
                click(1);
                return true;
            }
            @Override public void onLongPress(MotionEvent e) {
                if (desktop == null) return;
                view.performHapticFeedback(android.view.HapticFeedbackConstants.LONG_PRESS);
                if (direct) { // hold: a right-click there
                    moveTo(e.getX(), e.getY());
                    click(3);
                    return;
                }
                dragging = true; // trackpad: hold, then drag
                button(1, true);
            }
        });
        root.setOnTouchListener(new View.OnTouchListener() {
            float lx, ly, downX, downY; // one finger: the last and first positions
            boolean moved;              // past the touch slop
            int fingers;                // the most down in this gesture
            boolean lifted;             // one of several went up: no more moves until all are
            long twoDown;
            float span0, ty, tx;        // two or three fingers: the first span, the last centre
            boolean twoMoved;
            // what two fingers do: 3 put down side by side (within 30° of
            // level), undecided until they move - up or down together 4
            // (scroll), apart or together 2; else 0 not yet known, 1 scroll /
            // move the view (zoomed in), 2 zoom (and move)
            int two;
            float wheelX, wheelY;       // 1/120ths of a notch not sent yet
            float x4, y4, x4s, y4s;     // four fingers: the centre now and where it started

            @Override public boolean onTouch(View v, MotionEvent e) {
                if (fingers < 2) g.onTouchEvent(e);
                switch (e.getActionMasked()) {
                    case MotionEvent.ACTION_DOWN:
                        fingers = 1;
                        lifted = false;
                        lx = downX = e.getX();
                        ly = downY = e.getY();
                        moved = false;
                        break;
                    case MotionEvent.ACTION_POINTER_DOWN:
                        if (lifted) break;
                        fingers = Math.max(fingers, e.getPointerCount());
                        if (dragging) { button(1, false); dragging = false; }
                        tx = avg(e, true);
                        ty = avg(e, false);
                        if (fingers == 2) {
                            twoDown = e.getEventTime();
                            twoMoved = false;
                            span0 = span(e);
                            two = Math.abs(e.getY(0) - e.getY(1)) <= Math.abs(e.getX(0) - e.getX(1)) * 0.58f ? 3 : 0; // tan 30°
                            g.onTouchEvent(MotionEvent.obtain(e.getDownTime(), e.getEventTime(), MotionEvent.ACTION_CANCEL, 0, 0, 0));
                        } else if (fingers == 3) {
                            scrollStart(tx, ty);
                        } else if (fingers == 4) {
                            x4 = x4s = tx;
                            y4 = y4s = ty;
                        }
                        break;
                    case MotionEvent.ACTION_MOVE:
                        if (lifted) break;
                        if (fingers >= 4) { // four fingers: a swipe, told when they go
                            if (e.getPointerCount() >= 4) {
                                x4 = avg(e, true);
                                y4 = avg(e, false);
                            }
                        } else if (fingers == 3 && e.getPointerCount() >= 3) {
                            float x = avg(e, true), y = avg(e, false); // three fingers: scroll, whatever the zoom and mode
                            scrollBy(x - tx, y - ty);
                            tx = x;
                            ty = y;
                        } else if (fingers == 2 && e.getPointerCount() >= 2) {
                            twoFingers(e);
                        } else if (fingers == 1) {
                            float x = e.getX(), y = e.getY();
                            if (!moved && Math.hypot(x - downX, y - downY) < slop) break;
                            if (direct) {
                                if (!moved) { // drag: press where it began, follow the finger
                                    moveTo(downX, downY);
                                    button(1, true);
                                    dragging = true;
                                }
                                moveTo(x, y);
                            } else {
                                moveBy(x - lx, y - ly);
                            }
                            moved = true;
                            lx = x;
                            ly = y;
                        }
                        break;
                    case MotionEvent.ACTION_POINTER_UP:
                        if (fingers == 2 && !twoMoved && !lifted && e.getEventTime() - twoDown < 300) click(3); // two-finger tap
                        if (fingers >= 4 && !lifted) swipe4(x4 - x4s, y4 - y4s);
                        lifted = true;
                        break;
                    case MotionEvent.ACTION_UP:
                    case MotionEvent.ACTION_CANCEL:
                        if (dragging) button(1, false);
                        dragging = false;
                        fingers = 0;
                        lifted = false;
                        break;
                }
                return true;
            }

            /** four fingers went: sideways switch screens or workspaces, up all windows, down the desktop - the bar decides (DeskBar.tsx) */
            void swipe4(float dx, float dy) {
                float min = 60 * getResources().getDisplayMetrics().density;
                String js;
                if (Math.abs(dx) >= Math.abs(dy) && Math.abs(dx) > min) js = "{swipe: " + (dx < 0 ? 1 : -1) + "}";
                else if (Math.abs(dy) > min) js = "{swipeUp: " + (dy < 0 ? 1 : -1) + "}";
                else return;
                bar.evaluateJavascript("window.longarmDesk && window.longarmDesk(" + js + ")", null);
            }

            /** scrolling: the pointer stays where it is (the last tap: what one works in), Windows scrolls what is under it */
            void scrollStart(float x, float y) {
                wheelX = wheelY = 0;
            }

            /** scroll by the fingers' way, both axes, as content follows a finger on a phone (a notch every 24 dp) */
            void scrollBy(float dx, float dy) {
                float k = 5f / getResources().getDisplayMetrics().density;
                wheelX -= dx * k;
                wheelY += dy * k;
                int sx = (int) (wheelX / 15) * 15, sy = (int) (wheelY / 15) * 15; // in steps of 15: smooth, not every pixel
                if (sx == 0 && sy == 0) return;
                wheelX -= sx;
                wheelY -= sy;
                if (desktop != null) desktop.wheel(sx, sy);
            }

            /** two fingers: side by side they scroll; else a pinch zooms around them (and moves with them), they move a zoomed view, or scroll */
            void twoFingers(MotionEvent e) {
                float sp = span(e), x = avg(e, true), y = avg(e, false);
                if (two == 0) {
                    if (Math.abs(sp - span0) > 3 * slop) two = 2;
                    else if (Math.hypot(x - tx, y - ty) > slop) two = 1;
                    else return;
                    if (two == 1 && zoom <= 1) scrollStart(x, y);
                }
                if (two == 3) { // side by side: whichever comes first - a pinch zooms, up or down scrolls
                    if (Math.abs(sp - span0) > 3 * slop) two = 2;
                    else if (Math.abs(y - ty) > slop) {
                        two = 4;
                        scrollStart(tx, ty);
                    } else return;
                }
                if (two == 4 && Math.hypot(x - tx, y - ty) < 1) return;
                twoMoved = true;
                if (two == 2) {
                    float f = sp / Math.max(span0, 1);
                    span0 = sp;
                    float before = zoom;
                    zoom = clamp(zoom * f, 1f, 5f);
                    float k = zoom / before; // keep the point between the fingers where it is
                    panX = x - (x - panX) * k + (x - tx);
                    panY = y - (y - panY) * k + (y - ty);
                    layout();
                } else if (two == 1 && zoom > 1) { // two == 4: side by side, a scroll
                    panX += x - tx;
                    panY += y - ty;
                    layout();
                } else {
                    scrollBy(x - tx, y - ty);
                }
                tx = x;
                ty = y;
            }

            float avg(MotionEvent e, boolean xs) {
                float s = 0;
                for (int i = 0; i < e.getPointerCount(); i++) s += xs ? e.getX(i) : e.getY(i);
                return s / e.getPointerCount();
            }

            float span(MotionEvent e) {
                return (float) Math.hypot(e.getX(0) - e.getX(1), e.getY(0) - e.getY(1));
            }
        });
    }
    // ---------------------------------------------------------------- keyboard

    private void tap(int scan) {
        if (desktop == null) return;
        desktop.key(scan, true);
        desktop.key(scan, false);
    }

    /** text from the bar: Unicode; a line end is Enter */
    private void type(String text) {
        if (desktop == null) return;
        StringBuilder line = new StringBuilder();
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            if (c == '\n') {
                if (line.length() > 0) { desktop.text(line.toString()); line.setLength(0); }
                tap(SC_ENTER);
            } else {
                line.append(c);
            }
        }
        if (line.length() > 0) desktop.text(line.toString());
    }

    /** a hardware keyboard's keys while the bar's input doesn't have them: keys that type no text, then text */
    @Override public boolean onKeyDown(int code, KeyEvent e) {
        int scan;
        switch (code) {
            case KeyEvent.KEYCODE_DEL: scan = SC_BACKSPACE; break;
            case KeyEvent.KEYCODE_FORWARD_DEL: scan = SC_DELETE; break;
            case KeyEvent.KEYCODE_ENTER: scan = SC_ENTER; break;
            case KeyEvent.KEYCODE_TAB: scan = SC_TAB; break;
            case KeyEvent.KEYCODE_ESCAPE: scan = SC_ESC; break;
            case KeyEvent.KEYCODE_DPAD_UP: scan = SC_UP; break;
            case KeyEvent.KEYCODE_DPAD_DOWN: scan = SC_DOWN; break;
            case KeyEvent.KEYCODE_DPAD_LEFT: scan = SC_LEFT; break;
            case KeyEvent.KEYCODE_DPAD_RIGHT: scan = SC_RIGHT; break;
            default:
                int u = e.getUnicodeChar(e.getMetaState());
                if (u <= 0 || desktop == null) return super.onKeyDown(code, e);
                desktop.text(new String(Character.toChars(u)));
                return true;
        }
        tap(scan);
        return true;
    }

    @Override protected void onActivityResult(int req, int res, android.content.Intent data) {
        if (req != FILE_CHOOSER || fileCallback == null) {
            super.onActivityResult(req, res, data);
            return;
        }
        Uri[] picked = null;
        if (res == RESULT_OK && data != null) {
            android.content.ClipData clip = data.getClipData();
            if (clip != null) {
                picked = new Uri[clip.getItemCount()];
                for (int i = 0; i < picked.length; i++) picked[i] = clip.getItemAt(i).getUri();
            } else if (data.getData() != null) {
                picked = new Uri[] {data.getData()};
            }
        }
        fileCallback.onReceiveValue(picked);
        fileCallback = null;
    }

    @Override protected void onDestroy() {
        if (desktop != null) desktop.close();
        stopCodec();
        if (bar != null) bar.destroy();
        super.onDestroy();
    }
}
