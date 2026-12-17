package go.OtakuGames.ArteryGear;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Application;
import android.content.ComponentCallbacks2;
import android.content.Context;
import android.content.DialogInterface;
import android.content.SharedPreferences;
import android.content.res.Configuration;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.view.Display;
import android.view.MotionEvent;
import android.view.Surface;
import android.view.SurfaceHolder;
import android.view.SurfaceView;
import android.view.View;
import android.view.ViewGroup;
import android.view.ViewTreeObserver;
import android.view.Window;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.CompoundButton;
import android.widget.EditText;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import com.SDK.SDKHelper;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.lang.ref.WeakReference;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.net.HttpURLConnection;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.WeakHashMap;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipInputStream;

import javax.net.ssl.HostnameVerifier;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLSession;

/**
 * Unified Android client launcher prompt + auto probe (127.0.0.1 -> 10.0.2.2 -> saved LAN IP)
 * + subnet scanner + multi-threaded STORE zip base importer + bridge bootstrap.
 * Hooked at HandleSDKActivity.onCreate (before SDKHelper.initActivity) and
 * UnityPlayerActivity.onCreate (proxy keepalive).
 */
public final class LanBridge {
    private static final String PREFS_NAME = "agf_wireless_cfg";
    private static final String KEY_HOST = "server_host";
    private static final String KEY_PORT = "server_port";
    private static final String KEY_USE_TLS = "server_use_tls";
    private static final String KEY_AUTO_ENTER = "auto_enter_enabled";
    private static final String LOCAL_HOST = "127.0.0.1";
    private static final String EMU_HOST = "10.0.2.2";
    private static final int DEFAULT_PORT = 40080;
    private static final int[] CANDIDATE_HTTP_PORTS = new int[]{40080, 40081, 40082, 40083, 40084, 40085};
    private static final int AUTO_ENTER_SECONDS = 2;
    private static final int IMPORT_WORKERS = 4;
    private static final int IO_BUF_BYTES = 65536;
    private static final long MEMORY_TRIM_COOLDOWN_MS = 30000L;
    private static final AtomicBoolean MEMORY_TRIM_REGISTERED = new AtomicBoolean(false);
    private static final AtomicLong LAST_MEMORY_TRIM_MS = new AtomicLong(-1L);
    private static final AtomicBoolean DISPLAY_LIFECYCLE_REGISTERED = new AtomicBoolean(false);
    private static volatile float lastBestRefreshRateHz = 0f;
    private static final WeakHashMap<SurfaceView, Boolean> HOOKED_SURFACE_VIEWS = new WeakHashMap<SurfaceView, Boolean>();
    private static final WeakHashMap<View, Boolean> HOOKED_FOCUS_DECOR_VIEWS = new WeakHashMap<View, Boolean>();
    private static volatile WeakReference<Activity> unityActivityRef;

    private LanBridge() {}

    public static void ensureProxyOnly(Context ctx) {
        if (ctx == null) {
            return;
        }
        if (ctx instanceof Activity) {
            Activity activity = (Activity) ctx;
            unityActivityRef = new WeakReference<Activity>(activity);
            applyDisplayOptimizations(activity);
        }
        registerMemoryTrimCallback(ctx);
        repairLegacyBaseKvlIfNeeded(ctx);
        SharedPreferences prefs = ctx.getApplicationContext().getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        String host = prefs.getString(KEY_HOST, "");
        int port = prefs.getInt(KEY_PORT, DEFAULT_PORT);
        boolean useTls = prefs.getBoolean(KEY_USE_TLS, false);
        if (host != null) {
            String trimmed = host.trim();
            if (!trimmed.isEmpty()) {
                if (LocalHttpProxy.isLocalLoopbackHost(trimmed) && port == LocalHttpProxy.LOCAL_PORT) {
                    return;
                }
                try {
                    LocalHttpProxy.start(trimmed, port, useTls);
                } catch (Exception ignored) {
                }
            }
        }
    }

    private static void applyDisplayOptimizations(final Activity activity) {
        if (activity == null) {
            return;
        }
        try {
            final WeakReference<Activity> ref = new WeakReference<Activity>(activity);
            final Runnable applyTask = () -> {
                Activity act = ref.get();
                if (act != null && isActivityAlive(act)) {
                    registerDisplayFocusAndLifecycleHooks(act);
                    applyDisplayOptimizationsOnUiThread(act);
                }
            };
            if (Looper.myLooper() == Looper.getMainLooper()) {
                applyTask.run();
            }
            Handler mainHandler = new Handler(Looper.getMainLooper());
            mainHandler.post(applyTask);
            mainHandler.postDelayed(applyTask, 300L);
            mainHandler.postDelayed(applyTask, 1200L);
        } catch (Throwable ignored) {
        }
    }

    private static void applyDisplayOptimizationsOnUiThread(Activity activity) {
        try {
            Window window = activity.getWindow();
            if (window == null) {
                return;
            }
            WindowManager.LayoutParams lp = window.getAttributes();
            if (lp == null) {
                return;
            }
            boolean changed = false;
            float bestHz = 0f;
            if (Build.VERSION.SDK_INT >= 23) {
                boolean[] modeChanged = new boolean[]{false};
                bestHz = DisplayApi23.applyHighestRefreshRate(activity, lp, modeChanged);
                if (modeChanged[0]) {
                    changed = true;
                }
            }
            if (bestHz > 0f) {
                lastBestRefreshRateHz = bestHz;
            }
            if (Build.VERSION.SDK_INT >= 28) {
                try {
                    Field cutoutField = WindowManager.LayoutParams.class.getField("layoutInDisplayCutoutMode");
                    int shortEdges = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES;
                    if (cutoutField.getInt(lp) != shortEdges) {
                        cutoutField.setInt(lp, shortEdges);
                        changed = true;
                    }
                } catch (Throwable ignored) {
                }
            }
            if (changed) {
                window.setAttributes(lp);
            }
            float surfaceHz = bestHz > 0f ? bestHz : lastBestRefreshRateHz;
            if (surfaceHz > 0f) {
                View decor = window.getDecorView();
                if (decor != null) {
                    hookSurfaceViewsRecursively(decor, surfaceHz);
                }
            }
        } catch (Throwable ignored) {
        }
    }

    private static void registerDisplayFocusAndLifecycleHooks(Activity activity) {
        if (activity == null) {
            return;
        }
        try {
            Window window = activity.getWindow();
            View decor = window != null ? window.getDecorView() : null;
            if (decor != null && Build.VERSION.SDK_INT >= 18 && !HOOKED_FOCUS_DECOR_VIEWS.containsKey(decor)) {
                ViewTreeObserver vto = decor.getViewTreeObserver();
                if (vto != null && vto.isAlive()) {
                    HOOKED_FOCUS_DECOR_VIEWS.put(decor, Boolean.TRUE);
                    vto.addOnWindowFocusChangeListener(new ViewTreeObserver.OnWindowFocusChangeListener() {
                        @Override
                        public void onWindowFocusChanged(boolean hasFocus) {
                            if (!hasFocus) {
                                return;
                            }
                            WeakReference<Activity> ref = unityActivityRef;
                            Activity act = ref != null ? ref.get() : null;
                            if (act != null && isActivityAlive(act)) {
                                applyDisplayOptimizationsOnUiThread(act);
                            }
                        }
                    });
                }
            }
        } catch (Throwable ignored) {
        }
        try {
            Application app = activity.getApplication();
            if (app != null && DISPLAY_LIFECYCLE_REGISTERED.compareAndSet(false, true)) {
                app.registerActivityLifecycleCallbacks(new Application.ActivityLifecycleCallbacks() {
                    @Override
                    public void onActivityCreated(Activity a, Bundle savedInstanceState) {
                    }

                    @Override
                    public void onActivityStarted(Activity a) {
                    }

                    @Override
                    public void onActivityResumed(Activity a) {
                        WeakReference<Activity> ref = unityActivityRef;
                        Activity target = ref != null ? ref.get() : null;
                        if (target != null && a == target && isActivityAlive(a)) {
                            applyDisplayOptimizations(a);
                        }
                    }

                    @Override
                    public void onActivityPaused(Activity a) {
                    }

                    @Override
                    public void onActivityStopped(Activity a) {
                    }

                    @Override
                    public void onActivitySaveInstanceState(Activity a, Bundle outState) {
                    }

                    @Override
                    public void onActivityDestroyed(Activity a) {
                    }
                });
            }
        } catch (Throwable ignored) {
            DISPLAY_LIFECYCLE_REGISTERED.set(false);
        }
    }

    private static void hookSurfaceViewsRecursively(View root, final float fallbackHz) {
        if (root == null) {
            return;
        }
        if (root instanceof SurfaceView) {
            SurfaceView sv = (SurfaceView) root;
            try {
                SurfaceHolder holder = sv.getHolder();
                if (holder != null) {
                    Surface s = holder.getSurface();
                    if (s != null && s.isValid()) {
                        float hz = lastBestRefreshRateHz > 0f ? lastBestRefreshRateHz : fallbackHz;
                        applySurfaceFrameRate(s, hz);
                    }
                    if (!HOOKED_SURFACE_VIEWS.containsKey(sv)) {
                        HOOKED_SURFACE_VIEWS.put(sv, Boolean.TRUE);
                        holder.addCallback(new SurfaceHolder.Callback() {
                            @Override
                            public void surfaceCreated(SurfaceHolder h) {
                                if (h != null) {
                                    float hz = lastBestRefreshRateHz > 0f ? lastBestRefreshRateHz : fallbackHz;
                                    applySurfaceFrameRate(h.getSurface(), hz);
                                }
                            }

                            @Override
                            public void surfaceChanged(SurfaceHolder h, int format, int width, int height) {
                                if (h != null) {
                                    float hz = lastBestRefreshRateHz > 0f ? lastBestRefreshRateHz : fallbackHz;
                                    applySurfaceFrameRate(h.getSurface(), hz);
                                }
                            }

                            @Override
                            public void surfaceDestroyed(SurfaceHolder h) {
                            }
                        });
                    }
                }
            } catch (Throwable ignored) {
            }
        }
        if (root instanceof ViewGroup) {
            ViewGroup vg = (ViewGroup) root;
            int count = vg.getChildCount();
            for (int i = 0; i < count; i++) {
                hookSurfaceViewsRecursively(vg.getChildAt(i), fallbackHz);
            }
        }
    }

    private static void applySurfaceFrameRate(Surface surface, float hz) {
        if (Build.VERSION.SDK_INT < 30 || surface == null || !surface.isValid() || hz <= 0f) {
            return;
        }
        if (Build.VERSION.SDK_INT >= 31) {
            try {
                Method setFrameRate3 = Surface.class.getMethod("setFrameRate", float.class, int.class, int.class);
                // FRAME_RATE_COMPATIBILITY_FIXED_SOURCE = 1, CHANGE_FRAME_RATE_ALWAYS = 1
                setFrameRate3.invoke(surface, Float.valueOf(hz), Integer.valueOf(1), Integer.valueOf(1));
                return;
            } catch (Throwable ignored) {
            }
        }
        try {
            Method setFrameRate2 = Surface.class.getMethod("setFrameRate", float.class, int.class);
            // FRAME_RATE_COMPATIBILITY_FIXED_SOURCE = 1
            setFrameRate2.invoke(surface, Float.valueOf(hz), Integer.valueOf(1));
        } catch (Throwable ignored) {
        }
    }

    private static final class DisplayApi23 {
        static float applyHighestRefreshRate(Activity activity, WindowManager.LayoutParams lp, boolean[] changedOut) {
            if (changedOut != null && changedOut.length > 0) {
                changedOut[0] = false;
            }
            Display display = null;
            if (Build.VERSION.SDK_INT >= 30) {
                try {
                    Method getDisp = Activity.class.getMethod("getDisplay");
                    Object d = getDisp.invoke(activity);
                    if (d instanceof Display) {
                        display = (Display) d;
                    }
                } catch (Throwable ignored) {
                }
            }
            if (display == null) {
                WindowManager wm = activity.getWindowManager();
                if (wm != null) {
                    display = wm.getDefaultDisplay();
                }
            }
            if (display == null) {
                return 0f;
            }
            Display.Mode current = display.getMode();
            Display.Mode[] modes = display.getSupportedModes();
            if (current == null || modes == null || modes.length == 0) {
                return 0f;
            }
            int curW = current.getPhysicalWidth();
            int curH = current.getPhysicalHeight();
            Display.Mode best = current;
            float bestHz = current.getRefreshRate();
            for (int i = 0; i < modes.length; i++) {
                Display.Mode m = modes[i];
                if (m != null
                        && m.getPhysicalWidth() == curW
                        && m.getPhysicalHeight() == curH
                        && m.getRefreshRate() > bestHz) {
                    best = m;
                    bestHz = m.getRefreshRate();
                }
            }
            if (best == null || bestHz <= 0f) {
                return 0f;
            }
            boolean changed = false;
            int bestModeId = best.getModeId();
            if (lp.preferredDisplayModeId != bestModeId) {
                lp.preferredDisplayModeId = bestModeId;
                changed = true;
            }
            if (Math.abs(lp.preferredRefreshRate - bestHz) > 0.01f) {
                lp.preferredRefreshRate = bestHz;
                changed = true;
            }
            if (changedOut != null && changedOut.length > 0) {
                changedOut[0] = changed;
            }
            return bestHz;
        }
    }

    private static void registerMemoryTrimCallback(Context ctx) {
        if (ctx == null) {
            return;
        }
        Context appCtx = ctx.getApplicationContext();
        if (appCtx == null) {
            return;
        }
        if (!MEMORY_TRIM_REGISTERED.compareAndSet(false, true)) {
            return;
        }
        try {
            appCtx.registerComponentCallbacks(new ComponentCallbacks2() {
                @Override
                public void onTrimMemory(int level) {
                    handleMemoryTrim(level);
                }

                @Override
                public void onConfigurationChanged(Configuration newConfig) {
                }

                @Override
                public void onLowMemory() {
                    handleMemoryTrim(ComponentCallbacks2.TRIM_MEMORY_COMPLETE);
                }
            });
        } catch (Throwable ignored) {
            MEMORY_TRIM_REGISTERED.set(false);
        }
    }

    private static void handleMemoryTrim(int level) {
        if (level < ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW) {
            return;
        }
        long now = SystemClock.elapsedRealtime();
        long prev = LAST_MEMORY_TRIM_MS.get();
        if (prev >= 0L && (now - prev) < MEMORY_TRIM_COOLDOWN_MS) {
            return;
        }
        if (!LAST_MEMORY_TRIM_MS.compareAndSet(prev, now)) {
            return;
        }
        try {
            LocalHttpProxy.clearIdlePool();
        } catch (Throwable ignored) {
        }
        if (level >= ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW) {
            invokeUnityLowMemoryIfPresent();
        }
    }

    private static void invokeUnityLowMemoryIfPresent() {
        try {
            WeakReference<Activity> ref = unityActivityRef;
            Activity act = ref != null ? ref.get() : null;
            if (act == null || !isActivityAlive(act)) {
                return;
            }
            Method getPlayer = act.getClass().getMethod("getmUnityPlayer");
            Object unityPlayer = getPlayer.invoke(act);
            if (unityPlayer != null) {
                Method lowMem = unityPlayer.getClass().getMethod("lowMemory");
                lowMem.invoke(unityPlayer);
            }
        } catch (Throwable ignored) {
        }
    }

    public static void startWithPrompt(final HandleSDKActivity activity) {
        if (activity == null) {
            return;
        }
        final SharedPreferences prefs = activity.getApplicationContext().getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        final String rawSavedHost = prefs.getString(KEY_HOST, "");
        final String savedHost = rawSavedHost == null ? "" : rawSavedHost.trim();
        final int savedPort = prefs.getInt(KEY_PORT, DEFAULT_PORT);
        final boolean savedUseTls = prefs.getBoolean(KEY_USE_TLS, false);
        final boolean savedAutoEnter = prefs.getBoolean(KEY_AUTO_ENTER, true);
        final String[] lastProbedKey = new String[]{savedHost.isEmpty() ? "" : formatHostPort(savedHost, savedPort)};
        final boolean[] lastProbedTls = new boolean[]{savedUseTls};
        final Handler mainHandler = new Handler(Looper.getMainLooper());
        final AtomicBoolean userInteracted = new AtomicBoolean(false);
        final AtomicBoolean enteredGame = new AtomicBoolean(false);
        final AtomicBoolean importing = new AtomicBoolean(false);
        final AtomicBoolean programmaticEdit = new AtomicBoolean(false);
        final AtomicBoolean autoServerDetected = new AtomicBoolean(false);
        final AtomicBoolean autoEnterScheduled = new AtomicBoolean(false);
        final AtomicInteger probeSeq = new AtomicInteger(0);
        final Runnable[] pendingAutoEnter = new Runnable[1];
        final String[] activeAutoHitSummary = new String[]{""};

        final int padPx = dp(activity, 18);
        LinearLayout layout = new LinearLayout(activity);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setPadding(padPx, dp(activity, 10), padPx, dp(activity, 6));

        TextView guideTv = new TextView(activity);
        guideTv.setText(
                "• 手机本机：先启动《AGF 安卓服务端》，或点「本机单机 (127.0.0.1)」\n"
                + "• 电脑模拟器：电脑运行《启动服务端.bat》，或点「模拟器连电脑 (10.0.2.2)」\n"
                + "• 无线联机：连同一 Wi-Fi/热点，点「自动扫描电脑」或输入服务端 IP：");
        guideTv.setTextSize(13f);
        guideTv.setTextColor(Color.parseColor("#333333"));
        layout.addView(guideTv);

        final EditText input = new EditText(activity);
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        input.setHint("例如 127.0.0.1 / 10.0.2.2 / 192.168.1.50");
        if (!savedHost.isEmpty()) {
            setInputProgrammatically(input, programmaticEdit, formatHostPort(savedHost, savedPort));
        } else {
            Thread prefixThread = new Thread(new Runnable() {
                @Override
                public void run() {
                    final String prefix = guessLanPrefix();
                    if (!prefix.isEmpty()) {
                        mainHandler.post(new Runnable() {
                            @Override
                            public void run() {
                                CharSequence cur = input.getText();
                                if (isActivityAlive(activity)
                                        && !enteredGame.get()
                                        && !userInteracted.get()
                                        && !autoServerDetected.get()
                                        && (cur == null || cur.length() == 0)) {
                                    setInputProgrammatically(input, programmaticEdit, prefix);
                                }
                            }
                        });
                    }
                }
            }, "AGF-PrefixGuess");
            prefixThread.setDaemon(true);
            prefixThread.start();
        }
        LinearLayout.LayoutParams ipLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        ipLp.topMargin = dp(activity, 10);
        input.setLayoutParams(ipLp);
        layout.addView(input);

        HorizontalScrollView quickScroll = new HorizontalScrollView(activity);
        quickScroll.setHorizontalScrollBarEnabled(false);
        LinearLayout.LayoutParams qsLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        qsLp.topMargin = dp(activity, 6);
        quickScroll.setLayoutParams(qsLp);

        LinearLayout quickRow = new LinearLayout(activity);
        quickRow.setOrientation(LinearLayout.HORIZONTAL);

        final TextView localChip = makeChip(activity, "本机单机 (127.0.0.1)", "#1565C0", "#E3F2FD", "#90CAF9");
        quickRow.addView(localChip);

        final TextView emuChip = makeChip(activity, "模拟器连电脑 (10.0.2.2)", "#2E7D32", "#E8F5E9", "#A5D6A7");
        LinearLayout.LayoutParams emuLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        emuLp.leftMargin = dp(activity, 8);
        emuChip.setLayoutParams(emuLp);
        quickRow.addView(emuChip);

        final TextView importChip = makeChip(activity, "一键导入底包 (9.7G免等)", "#6A1B9A", "#F3E5F5", "#CE93D8");
        LinearLayout.LayoutParams impLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        impLp.leftMargin = dp(activity, 8);
        importChip.setLayoutParams(impLp);
        quickRow.addView(importChip);

        final TextView cancelChip = makeChip(activity, "暂停自动进入", "#C62828", "#FFEBEE", "#EF9A9A");
        LinearLayout.LayoutParams cancelLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        cancelLp.leftMargin = dp(activity, 8);
        cancelChip.setLayoutParams(cancelLp);
        cancelChip.setVisibility(View.GONE);
        quickRow.addView(cancelChip);

        quickScroll.addView(quickRow);
        layout.addView(quickScroll);

        final CheckBox autoEnterCb = new CheckBox(activity);
        autoEnterCb.setText("探测到可用服务端后 " + AUTO_ENTER_SECONDS + " 秒自动进游戏");
        autoEnterCb.setTextSize(12f);
        autoEnterCb.setTextColor(Color.parseColor("#455A64"));
        autoEnterCb.setChecked(savedAutoEnter);
        LinearLayout.LayoutParams aeLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        aeLp.topMargin = dp(activity, 4);
        autoEnterCb.setLayoutParams(aeLp);
        layout.addView(autoEnterCb);

        final TextView statusTv = new TextView(activity);
        statusTv.setTextSize(12.5f);
        statusTv.setTextColor(Color.parseColor("#666666"));
        LinearLayout.LayoutParams stLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        stLp.topMargin = dp(activity, 6);
        statusTv.setLayoutParams(stLp);
        if (!savedHost.isEmpty()) {
            statusTv.setText("正在优先探测上次服务端 (" + formatHostPort(savedHost, savedPort) + ")...");
        } else {
            statusTv.setText("正在探测服务端 (127.0.0.1 → 10.0.2.2)...");
        }
        layout.addView(statusTv);

        final ProgressBar importBar = new ProgressBar(activity, null, android.R.attr.progressBarStyleHorizontal);
        importBar.setMax(1000);
        importBar.setProgress(0);
        importBar.setVisibility(View.GONE);
        LinearLayout.LayoutParams pbLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        pbLp.topMargin = dp(activity, 6);
        importBar.setLayoutParams(pbLp);
        layout.addView(importBar);

        final TextView importInfoTv = new TextView(activity);
        importInfoTv.setTextSize(11.5f);
        importInfoTv.setTextColor(Color.parseColor("#6A1B9A"));
        importInfoTv.setVisibility(View.GONE);
        LinearLayout.LayoutParams iiLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        iiLp.topMargin = dp(activity, 4);
        importInfoTv.setLayoutParams(iiLp);
        layout.addView(importInfoTv);

        final AlertDialog dialog = new AlertDialog.Builder(activity)
                .setTitle("机动战姬 · 连接服务端")
                .setView(layout)
                .setCancelable(false)
                .setPositiveButton("连接并进游戏", null)
                .setNegativeButton("测试连接", null)
                .setNeutralButton("自动扫描电脑", null)
                .create();

        final Runnable cancelAutoEnter = new Runnable() {
            @Override
            public void run() {
                boolean hadCountdown = pendingAutoEnter[0] != null || autoEnterScheduled.get();
                userInteracted.set(true);
                probeSeq.incrementAndGet();
                Runnable pending = pendingAutoEnter[0];
                if (pending != null) {
                    mainHandler.removeCallbacks(pending);
                    pendingAutoEnter[0] = null;
                }
                cancelChip.setVisibility(View.GONE);
                Button enterBtn = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
                if (enterBtn != null) {
                    enterBtn.setText("连接并进游戏");
                }
                if (hadCountdown && !enteredGame.get() && !importing.get() && !activeAutoHitSummary[0].isEmpty()) {
                    statusTv.setTextColor(Color.parseColor("#1565C0"));
                    statusTv.setText(activeAutoHitSummary[0] + "\n已暂停自动进入，请确认目标后点「连接并进游戏」。");
                }
            }
        };

        autoEnterCb.setOnCheckedChangeListener(new CompoundButton.OnCheckedChangeListener() {
            @Override
            public void onCheckedChanged(CompoundButton buttonView, boolean isChecked) {
                prefs.edit().putBoolean(KEY_AUTO_ENTER, isChecked).apply();
                if (!isChecked && !importing.get()) {
                    cancelAutoEnter.run();
                }
            }
        });

        View.OnTouchListener pauseOnTouch = new View.OnTouchListener() {
            @Override
            public boolean onTouch(View v, MotionEvent event) {
                if (event.getActionMasked() == MotionEvent.ACTION_DOWN
                        && pendingAutoEnter[0] != null
                        && !importing.get()
                        && !enteredGame.get()) {
                    cancelAutoEnter.run();
                }
                return false;
            }
        };
        layout.setOnTouchListener(pauseOnTouch);
        quickScroll.setOnTouchListener(pauseOnTouch);

        cancelChip.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                cancelAutoEnter.run();
                statusTv.setTextColor(Color.parseColor("#1565C0"));
                statusTv.setText("已暂停自动进入，请确认 IP 后点「连接并进游戏」（或点快捷按钮 / 一键导入底包）。");
            }
        });

        localChip.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (importing.get()) return;
                cancelAutoEnter.run();
                final int seq = probeSeq.get();
                setInputProgrammatically(input, programmaticEdit, LOCAL_HOST);
                statusTv.setTextColor(Color.parseColor("#1565C0"));
                statusTv.setText("已填入本机单机地址 127.0.0.1，正在校验连接...");
                Thread t = new Thread(new Runnable() {
                    @Override
                    public void run() {
                        final ProbeResult r = probeServer(LOCAL_HOST, DEFAULT_PORT, 600);
                        mainHandler.post(new Runnable() {
                            @Override
                            public void run() {
                                if (!isActivityAlive(activity) || enteredGame.get() || seq != probeSeq.get()) {
                                    return;
                                }
                                if (r.ok) {
                                    statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                    statusTv.setText("已连通手机本机服务端 (127.0.0.1, 热更版本 " + r.version + ", 延迟 " + r.latencyMs + "ms)，请点「连接并进游戏」。");
                                } else {
                                    statusTv.setTextColor(Color.parseColor("#C62828"));
                                    statusTv.setText("连接 127.0.0.1:40080 失败: " + r.error + "\n请确认本机已启动《AGF 安卓服务端》App。");
                                }
                            }
                        });
                    }
                }, "AGF-LocalChipProbe");
                t.setDaemon(true);
                t.start();
            }
        });

        emuChip.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (importing.get()) return;
                cancelAutoEnter.run();
                final int seq = probeSeq.get();
                setInputProgrammatically(input, programmaticEdit, EMU_HOST);
                statusTv.setTextColor(Color.parseColor("#1565C0"));
                statusTv.setText("已填入模拟器宿主机地址 10.0.2.2，正在校验连接...");
                Thread t = new Thread(new Runnable() {
                    @Override
                    public void run() {
                        final ProbeResult r = probeServer(EMU_HOST, DEFAULT_PORT, 1500);
                        mainHandler.post(new Runnable() {
                            @Override
                            public void run() {
                                if (!isActivityAlive(activity) || enteredGame.get() || seq != probeSeq.get()) {
                                    return;
                                }
                                if (r.ok) {
                                    statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                    statusTv.setText("已连通电脑宿主机服务端 (10.0.2.2, 热更版本 " + r.version + ", 延迟 " + r.latencyMs + "ms)，请点「连接并进游戏」。");
                                } else {
                                    statusTv.setTextColor(Color.parseColor("#C62828"));
                                    statusTv.setText("连接 10.0.2.2:40080 失败: " + r.error + "\n请确认电脑已运行《启动服务端.bat》，且模拟器为默认 NAT 网络（未开代理/VPN）。");
                                }
                            }
                        });
                    }
                }, "AGF-EmuChipProbe");
                t.setDaemon(true);
                t.start();
            }
        });

        input.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (!importing.get()) {
                    cancelAutoEnter.run();
                }
            }
        });
        input.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {
                if (!programmaticEdit.get() && !importing.get()) {
                    cancelAutoEnter.run();
                }
            }
            @Override public void afterTextChanged(Editable s) {}
        });

        final Runnable launchAction = new Runnable() {
            @Override
            public void run() {
                if (importing.get()) {
                    return;
                }
                if (!enteredGame.compareAndSet(false, true)) {
                    return;
                }
                Runnable pending = pendingAutoEnter[0];
                if (pending != null) {
                    mainHandler.removeCallbacks(pending);
                    pendingAutoEnter[0] = null;
                }
                cancelChip.setVisibility(View.GONE);
                CharSequence rawCs = input.getText();
                String rawText = rawCs == null ? "" : rawCs.toString();
                HostPort hp = parseHostPort(rawText, DEFAULT_PORT);
                if (hp == null) {
                    enteredGame.set(false);
                    statusTv.setTextColor(Color.parseColor("#C62828"));
                    statusTv.setText("请输入有效的服务端 IP（例如 127.0.0.1、10.0.2.2 或 192.168.1.50）。");
                    return;
                }
                String hpKey = formatHostPort(hp.host, hp.port);
                boolean tlsMode = hp.forceTls || (hpKey.equals(lastProbedKey[0]) && lastProbedTls[0]);
                if (LocalHttpProxy.isLocalLoopbackHost(hp.host)) {
                    tlsMode = false;
                }
                try {
                    LocalHttpProxy.start(hp.host, hp.port, tlsMode);
                } catch (Exception e) {
                    enteredGame.set(false);
                    statusTv.setTextColor(Color.parseColor("#C62828"));
                    statusTv.setText("本地转发启动失败: " + e.getMessage());
                    return;
                }
                prefs.edit()
                        .putString(KEY_HOST, hp.host)
                        .putInt(KEY_PORT, hp.port)
                        .putBoolean(KEY_USE_TLS, tlsMode)
                        .apply();
                try {
                    if (dialog.isShowing()) {
                        dialog.dismiss();
                    }
                } catch (Exception ignored) {
                }
                String toastMsg;
                if (LocalHttpProxy.isSkippedForLocalServer()) {
                    toastMsg = "已直连手机本机服务端: " + hp.host + ":" + hp.port;
                } else if (EMU_HOST.equals(hp.host)) {
                    toastMsg = "已连接电脑宿主机服务端: " + hp.host + ":" + hp.port;
                } else if (tlsMode) {
                    toastMsg = "已通过 TLS 加密连接穿透服务端: " + hp.host + ":" + hp.port;
                } else {
                    toastMsg = "已连接无线服务端: " + hp.host + ":" + hp.port;
                }
                Toast.makeText(activity.getApplicationContext(), toastMsg, Toast.LENGTH_SHORT).show();
                repairLegacyBaseKvlIfNeeded(activity);
                SDKHelper.initActivity(activity);
            }
        };

        dialog.setOnShowListener(new DialogInterface.OnShowListener() {
            @Override
            public void onShow(DialogInterface d) {
                final Button enterBtn = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
                final Button testBtn = dialog.getButton(AlertDialog.BUTTON_NEGATIVE);
                final Button scanBtn = dialog.getButton(AlertDialog.BUTTON_NEUTRAL);

                importChip.setOnClickListener(new View.OnClickListener() {
                    @Override
                    public void onClick(View v) {
                        if (importing.get() || enteredGame.get()) {
                            return;
                        }
                        cancelAutoEnter.run();
                        startBaseZipImport(
                                activity,
                                mainHandler,
                                input,
                                lastProbedKey,
                                lastProbedTls,
                                importing,
                                enteredGame,
                                statusTv,
                                importBar,
                                importInfoTv,
                                enterBtn,
                                testBtn,
                                scanBtn,
                                importChip,
                                localChip,
                                emuChip
                        );
                    }
                });

                if (enterBtn != null) {
                    enterBtn.setOnClickListener(new View.OnClickListener() {
                        @Override
                        public void onClick(View v) {
                            if (importing.get()) return;
                            cancelAutoEnter.run();
                            launchAction.run();
                        }
                    });
                }

                if (testBtn != null) {
                    testBtn.setOnClickListener(new View.OnClickListener() {
                        @Override
                        public void onClick(View v) {
                            if (importing.get()) return;
                            cancelAutoEnter.run();
                            final int seq = probeSeq.get();
                            CharSequence rawCs = input.getText();
                            final HostPort hp = parseHostPort(rawCs == null ? "" : rawCs.toString(), DEFAULT_PORT);
                            if (hp == null) {
                                statusTv.setTextColor(Color.parseColor("#C62828"));
                                statusTv.setText("请输入有效的服务端 IP。");
                                return;
                            }
                            statusTv.setTextColor(Color.parseColor("#1565C0"));
                            statusTv.setText("正在测试连接 " + hp.host + ":" + hp.port + " ...");
                            Thread t = new Thread(new Runnable() {
                                @Override
                                public void run() {
                                    final ProbeResult r = probeServerWithFallback(
                                            hp.host, hp.port, !hp.explicitPort, hp.forceTls, 2500);
                                    mainHandler.post(new Runnable() {
                                        @Override
                                        public void run() {
                                            if (!isActivityAlive(activity) || enteredGame.get() || seq != probeSeq.get()) {
                                                return;
                                            }
                                            if (r.ok) {
                                                String resolvedText = formatHostPort(hp.host, r.port);
                                                if (r.port != hp.port) {
                                                    setInputProgrammatically(input, programmaticEdit, resolvedText);
                                                }
                                                lastProbedKey[0] = resolvedText;
                                                lastProbedTls[0] = r.useTls;
                                                statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                                String tlsTag = r.useTls ? "（已自动启用 TLS 加密穿透）" : "";
                                                String fallbackTag = (r.port != hp.port) ? ("（已自动切到端口 " + r.port + "）") : "";
                                                statusTv.setText("连接成功！热更版本 " + r.version + "（延迟 " + r.latencyMs + "ms）"
                                                        + tlsTag + fallbackTag + "，请点「连接并进游戏」。");
                                            } else if (LocalHttpProxy.isLocalLoopbackHost(hp.host)) {
                                                statusTv.setTextColor(Color.parseColor("#C62828"));
                                                statusTv.setText("连接失败: " + r.error + "\n请确认本机已启动《AGF 安卓服务端》App（端口 " + hp.port + "）。");
                                            } else if (EMU_HOST.equals(hp.host)) {
                                                statusTv.setTextColor(Color.parseColor("#C62828"));
                                                statusTv.setText("连接失败: " + r.error + "\n请确认电脑已运行《启动服务端.bat》，且模拟器为默认 NAT 网络（未开代理/VPN）。");
                                            } else {
                                                statusTv.setTextColor(Color.parseColor("#C62828"));
                                                statusTv.setText("连接失败: " + r.error + "\n请确认电脑已运行《启动无线服务端.bat》或主机已开启《AGF 安卓服务端》，且防火墙已放行 40080/40007。");
                                            }
                                        }
                                    });
                                }
                            }, "AGF-LanProbe");
                            t.setDaemon(true);
                            t.start();
                        }
                    });
                }

                if (scanBtn != null) {
                    scanBtn.setOnClickListener(new View.OnClickListener() {
                        @Override
                        public void onClick(View v) {
                            if (importing.get()) return;
                            cancelAutoEnter.run();
                            final int seq = probeSeq.get();
                            scanBtn.setEnabled(false);
                            statusTv.setTextColor(Color.parseColor("#1565C0"));
                            statusTv.setText("正在扫描同 Wi-Fi / 热点局域网中的服务端（约 1-2 秒）...");
                            Thread t = new Thread(new Runnable() {
                                @Override
                                public void run() {
                                    List<ProbeResult> hits = scanLocalSubnets(DEFAULT_PORT);
                                    if (hits.isEmpty() && !enteredGame.get() && seq == probeSeq.get()) {
                                        mainHandler.post(new Runnable() {
                                            @Override
                                            public void run() {
                                                if (isActivityAlive(activity) && !enteredGame.get() && seq == probeSeq.get()) {
                                                    statusTv.setText("40080 未发现服务端，正在继续扫描备用端口 40081~40083...");
                                                }
                                            }
                                        });
                                        for (int fbPort : new int[]{40081, 40082, 40083}) {
                                            if (enteredGame.get() || seq != probeSeq.get()) break;
                                            hits = scanLocalSubnets(fbPort);
                                            if (!hits.isEmpty()) break;
                                        }
                                    }
                                    final List<ProbeResult> found = hits;
                                    mainHandler.post(new Runnable() {
                                        @Override
                                        public void run() {
                                            if (!isActivityAlive(activity)) {
                                                return;
                                            }
                                            scanBtn.setEnabled(true);
                                            if (enteredGame.get() || seq != probeSeq.get()) {
                                                return;
                                            }
                                            if (found.isEmpty()) {
                                                statusTv.setTextColor(Color.parseColor("#C62828"));
                                                statusTv.setText("未扫到局域网服务端。本机单机请点「本机单机 (127.0.0.1)」，模拟器请点「模拟器连电脑 (10.0.2.2)」；无线联机请确认同网并放行 40080~40083/TCP。");
                                            } else if (found.size() == 1) {
                                                ProbeResult hit = found.get(0);
                                                String display = formatHostPort(hit.host, hit.port);
                                                setInputProgrammatically(input, programmaticEdit, display);
                                                lastProbedKey[0] = display;
                                                lastProbedTls[0] = hit.useTls;
                                                statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                                statusTv.setText("已自动找到服务端: " + display + " (热更版本 " + hit.version + ")，请点「连接并进游戏」！");
                                            } else {
                                                final String[] labels = new String[found.size()];
                                                for (int i = 0; i < found.size(); i++) {
                                                    ProbeResult hit = found.get(i);
                                                    labels[i] = formatHostPort(hit.host, hit.port)
                                                            + "  (版本 " + hit.version + ", " + hit.latencyMs + "ms)";
                                                }
                                                new AlertDialog.Builder(activity)
                                                        .setTitle("选择要连接的服务端")
                                                        .setItems(labels, new DialogInterface.OnClickListener() {
                                                            @Override
                                                            public void onClick(DialogInterface dd, int which) {
                                                                if (which < 0 || which >= found.size()) {
                                                                    return;
                                                                }
                                                                ProbeResult pick = found.get(which);
                                                                String display = formatHostPort(pick.host, pick.port);
                                                                setInputProgrammatically(input, programmaticEdit, display);
                                                                lastProbedKey[0] = display;
                                                                lastProbedTls[0] = pick.useTls;
                                                                statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                                                statusTv.setText("已选择服务端: " + display + "，请点「连接并进游戏」。");
                                                            }
                                                        })
                                                        .show();
                                            }
                                        }
                                    });
                                }
                            }, "AGF-LanScan");
                            t.setDaemon(true);
                            t.start();
                        }
                    });
                }

                // Auto-probe chain (non-blocking):
                //   1. savedHost:savedPort (if non-empty, honor player's last choice first!)
                //   2. 127.0.0.1:40080..40085 (same-phone Android Server APK)
                //   3. 10.0.2.2:40080..40085  (PC emulator -> host PC server)
                Thread autoCheck = new Thread(new Runnable() {
                    private void postAutoHit(final String displayHostPort, final String sourceHint, final ProbeResult hit, final int serverPartCount) {
                        final boolean needsImportHint = !isGameDataAlreadyImported(activity)
                                && (serverPartCount > 0 || !findReadableLocalBaseZips(activity).isEmpty());
                        mainHandler.post(new Runnable() {
                            @Override
                            public void run() {
                                if (!isActivityAlive(activity) || enteredGame.get() || userInteracted.get() || importing.get()) {
                                    return;
                                }
                                HostPort parsedHit = parseHostPort(displayHostPort, DEFAULT_PORT);
                                if (parsedHit != null) {
                                    lastProbedKey[0] = formatHostPort(parsedHit.host, parsedHit.port);
                                    lastProbedTls[0] = hit.useTls;
                                }
                                autoServerDetected.set(true);
                                setInputProgrammatically(input, programmaticEdit, displayHostPort);
                                final String tlsHint = hit.useTls ? " · TLS加密" : "";
                                final String hitHeadline = sourceHint + "（热更版本 " + hit.version + "，" + hit.latencyMs + "ms" + tlsHint + "）";
                                activeAutoHitSummary[0] = hitHeadline;
                                if (needsImportHint) {
                                    statusTv.setTextColor(Color.parseColor("#6A1B9A"));
                                    statusTv.setText(hitHeadline + "\n检测到首次游戏尚未导入 9.7GB 底包：建议先点上方紫色「一键导入底包 (9.7G免等)」几十秒导完再进游戏！");
                                    return;
                                }
                                if (!autoEnterCb.isChecked()) {
                                    statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                    statusTv.setText(hitHeadline + "\n自动进游戏已关闭，请确认目标后手动点击「连接并进游戏」。");
                                    return;
                                }
                                if (!autoEnterScheduled.compareAndSet(false, true)) {
                                    return;
                                }
                                final int[] remain = new int[]{AUTO_ENTER_SECONDS};
                                cancelChip.setVisibility(View.VISIBLE);
                                final Runnable[] tickRef = new Runnable[1];
                                tickRef[0] = new Runnable() {
                                    @Override
                                    public void run() {
                                        if (userInteracted.get() || !autoEnterCb.isChecked()
                                                || !isActivityAlive(activity) || enteredGame.get() || importing.get()) {
                                            pendingAutoEnter[0] = null;
                                            cancelChip.setVisibility(View.GONE);
                                            Button eb = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
                                            if (eb != null) eb.setText("连接并进游戏");
                                            return;
                                        }
                                        int sec = remain[0];
                                        Button eb = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
                                        if (sec <= 0) {
                                            pendingAutoEnter[0] = null;
                                            cancelChip.setVisibility(View.GONE);
                                            if (eb != null) eb.setText("连接并进游戏");
                                            launchAction.run();
                                            return;
                                        }
                                        if (eb != null) {
                                            eb.setText("连接并进游戏 (" + sec + "s)");
                                        }
                                        statusTv.setTextColor(Color.parseColor("#2E7D32"));
                                        statusTv.setText(hitHeadline + "，" + sec + " 秒后自动进游戏…\n（轻触窗口/输入框/勾选框/快捷按钮可随时暂停）");
                                        remain[0] = sec - 1;
                                        mainHandler.postDelayed(this, 1000L);
                                    }
                                };
                                pendingAutoEnter[0] = tickRef[0];
                                tickRef[0].run();
                            }
                        });
                    }

                    @Override
                    public void run() {
                        boolean hasSaved = !savedHost.isEmpty();
                        boolean savedIsLocal = hasSaved && LocalHttpProxy.isLocalLoopbackHost(savedHost);
                        boolean savedIsEmu = hasSaved && EMU_HOST.equals(savedHost);

                        // Step 1 (if player previously chose a server): honor last choice first!
                        if (hasSaved) {
                            final String savedLabel = formatHostPort(savedHost, savedPort);
                            final ProbeResult savedProbe = probeServerWithFallback(
                                    savedHost, savedPort, savedPort == DEFAULT_PORT, savedUseTls,
                                    (savedIsLocal || savedIsEmu) ? 450 : 1200);
                            if (savedProbe.ok) {
                                int pc = fetchServerPartsCount(savedHost, savedProbe.port, savedProbe.useTls);
                                String hitLabel = formatHostPort(savedHost, savedProbe.port);
                                String prefix = savedIsLocal ? "已发现手机本机服务端"
                                        : (savedIsEmu ? "已发现电脑宿主机服务端" : "已发现上次局域网服务端");
                                postAutoHit(hitLabel, prefix + " (" + hitLabel + ")", savedProbe, pc);
                                return;
                            }
                            if (userInteracted.get() || enteredGame.get() || !isActivityAlive(activity)) {
                                return;
                            }
                        }

                        // Step 2: 127.0.0.1:40080..40085 (unless already probed as savedHost)
                        if (!savedIsLocal) {
                            final ProbeResult localProbe = probeServerWithFallback(LOCAL_HOST, DEFAULT_PORT, true, false, 350);
                            if (localProbe.ok) {
                                int pc = fetchServerPartsCount(LOCAL_HOST, localProbe.port, localProbe.useTls);
                                String disp = formatHostPort(LOCAL_HOST, localProbe.port);
                                postAutoHit(disp, "已发现手机本机服务端 (" + disp + ")", localProbe, pc);
                                return;
                            }
                            if (userInteracted.get() || enteredGame.get() || !isActivityAlive(activity)) {
                                return;
                            }
                        }

                        // Step 3: 10.0.2.2:40080..40085 (unless already probed as savedHost)
                        if (!savedIsEmu) {
                            mainHandler.post(new Runnable() {
                                @Override
                                public void run() {
                                    if (isActivityAlive(activity) && !enteredGame.get() && !userInteracted.get()) {
                                        statusTv.setTextColor(Color.parseColor("#666666"));
                                        statusTv.setText("正在探测电脑宿主机服务端 (10.0.2.2)...");
                                    }
                                }
                            });
                            final ProbeResult emuProbe = probeServerWithFallback(EMU_HOST, DEFAULT_PORT, true, false, 450);
                            if (emuProbe.ok) {
                                int pc = fetchServerPartsCount(EMU_HOST, emuProbe.port, emuProbe.useTls);
                                String disp = formatHostPort(EMU_HOST, emuProbe.port);
                                postAutoHit(disp, "已发现电脑宿主机服务端 (" + disp + ")", emuProbe, pc);
                                return;
                            }
                            if (userInteracted.get() || enteredGame.get() || !isActivityAlive(activity)) {
                                return;
                            }
                        }

                        mainHandler.post(new Runnable() {
                            @Override
                            public void run() {
                                if (!isActivityAlive(activity) || enteredGame.get() || userInteracted.get()) {
                                    return;
                                }
                                if (hasSaved && !savedIsLocal && !savedIsEmu) {
                                    String savedLabel = formatHostPort(savedHost, savedPort);
                                    statusTv.setTextColor(Color.parseColor("#E65100"));
                                    statusTv.setText("未发现本机/宿主机服务端，上次局域网服务端 " + savedLabel + " 当前也未连通，请点「自动扫描电脑」或更新 IP。");
                                } else if (savedIsEmu) {
                                    statusTv.setTextColor(Color.parseColor("#E65100"));
                                    statusTv.setText("未检测到电脑宿主机服务端 (10.0.2.2:40080)，请先在电脑运行《启动服务端.bat》，或切换其他连接方式。");
                                } else if (savedIsLocal) {
                                    statusTv.setTextColor(Color.parseColor("#E65100"));
                                    statusTv.setText("未检测到手机本机 (127.0.0.1) 或宿主机 (10.0.2.2) 服务端，请先启动服务端或点「自动扫描电脑」。");
                                } else {
                                    statusTv.setTextColor(Color.parseColor("#666666"));
                                    statusTv.setText("提示：未自动发现服务端。可点上方快捷按钮、「自动扫描电脑」或直接输入 IP。");
                                }
                            }
                        });
                    }
                }, "AGF-AutoCheck");
                autoCheck.setDaemon(true);
                autoCheck.start();
            }
        });

        dialog.show();
    }

    private static boolean isGameDataAlreadyImported(Context ctx) {
        try {
            File extFiles = ctx.getExternalFilesDir(null);
            if (extFiles == null) return false;
            File verFile = new File(extFiles, "ag_game/version");
            File dataDir = new File(extFiles, "ag_game/Data");
            if (!verFile.isFile() || !dataDir.isDirectory()) return false;
            String[] list = dataDir.list();
            return list != null && list.length >= 500;
        } catch (Throwable ignored) {
            return false;
        }
    }

    private static List<File> findReadableLocalBaseZips() {
        return findReadableLocalBaseZips(null);
    }

    private static List<File> findReadableLocalBaseZips(Context ctx) {
        List<File> dirs = new ArrayList<>();
        dirs.add(new File("/sdcard/AGFServer"));
        dirs.add(new File("/sdcard/AGFServer/cdn"));
        dirs.add(new File("/sdcard/Download/AGFServer"));
        dirs.add(new File("/sdcard/Download"));
        File ext = Environment.getExternalStorageDirectory();
        if (ext != null) {
            dirs.add(new File(ext, "AGFServer"));
            dirs.add(new File(ext, "AGFServer/cdn"));
            dirs.add(new File(ext, "Download/AGFServer"));
            dirs.add(new File(ext, "Download"));
        }
        if (ctx != null) {
            try {
                File appExt = ctx.getExternalFilesDir(null);
                if (appExt != null) {
                    dirs.add(new File(appExt, "AGFServer"));
                    dirs.add(new File(appExt, "AGFServer/cdn"));
                }
            } catch (Throwable ignored) {
            }
        }
        Map<String, File> unique = new LinkedHashMap<>();
        for (File d : dirs) {
            if (d == null || !d.isDirectory() || !d.canRead()) continue;
            File[] files = d.listFiles();
            if (files == null) continue;
            for (File f : files) {
                if (f != null && f.isFile() && f.canRead()) {
                    String name = f.getName().toLowerCase(Locale.US);
                    if (!name.startsWith(".") && name.startsWith("agf_cdn_") && name.endsWith(".zip") && f.length() > 0) {
                        String key;
                        try {
                            key = f.getCanonicalPath();
                        } catch (IOException e) {
                            key = f.getAbsolutePath();
                        }
                        unique.put(key, f);
                    }
                }
            }
        }
        List<File> out = new ArrayList<>(unique.values());
        Collections.sort(out, new Comparator<File>() {
            @Override
            public int compare(File a, File b) {
                boolean ap = a.getName().toLowerCase(Locale.US).contains("patch");
                boolean bp = b.getName().toLowerCase(Locale.US).contains("patch");
                if (ap != bp) return ap ? 1 : -1;
                return comparePartNames(a.getName(), b.getName());
            }
        });
        return out;
    }

    private static final class RemoteZipPart {
        final int index;
        final String name;
        final long size;
        final int entries;

        RemoteZipPart(int index, String name, long size, int entries) {
            this.index = index;
            this.name = name;
            this.size = size;
            this.entries = entries;
        }
    }

    private static final class RemotePartsMeta {
        final String host;
        final int port;
        final boolean tls;
        final List<RemoteZipPart> parts;

        RemotePartsMeta(String host, int port, boolean tls, List<RemoteZipPart> parts) {
            this.host = host;
            this.port = port;
            this.tls = tls;
            this.parts = parts;
        }
    }

    private static int fetchServerPartsCount(String host, int port, boolean tls) {
        RemotePartsMeta meta = fetchServerParts(host, port, tls, 600);
        return meta == null ? 0 : meta.parts.size();
    }

    private static RemotePartsMeta fetchServerParts(String host, int port, boolean tls, int timeoutMs) {
        HttpURLConnection conn = null;
        try {
            URL url = new URL((tls ? "https://" : "http://") + host + ":" + port + "/__agf_cdn_parts");
            conn = (HttpURLConnection) url.openConnection();
            if (tls && conn instanceof HttpsURLConnection) {
                HttpsURLConnection sc = (HttpsURLConnection) conn;
                sc.setSSLSocketFactory(LocalHttpProxy.getTrustAllSslSocketFactory());
                sc.setHostnameVerifier(TRUST_ALL_HOSTNAMES);
            }
            conn.setConnectTimeout(timeoutMs);
            conn.setReadTimeout(timeoutMs);
            conn.setRequestMethod("GET");
            conn.setUseCaches(false);
            if (conn.getResponseCode() != 200) {
                return null;
            }
            ByteArrayOutputStream baos = new ByteArrayOutputStream();
            try (InputStream in = conn.getInputStream()) {
                byte[] buf = new byte[4096];
                int n;
                while ((n = in.read(buf)) != -1) {
                    baos.write(buf, 0, n);
                    if (baos.size() > 256 * 1024) break;
                }
            }
            JSONObject obj = new JSONObject(new String(baos.toByteArray(), StandardCharsets.UTF_8));
            JSONArray arr = obj.optJSONArray("parts");
            if (arr == null || arr.length() == 0) {
                return null;
            }
            List<RemoteZipPart> list = new ArrayList<>(arr.length());
            for (int i = 0; i < arr.length(); i++) {
                JSONObject po = arr.getJSONObject(i);
                list.add(new RemoteZipPart(
                        po.getInt("index"),
                        po.optString("name", "part_" + i + ".zip"),
                        po.optLong("size", 0L),
                        po.optInt("entries", 0)
                ));
            }
            return new RemotePartsMeta(host, port, tls, list);
        } catch (Exception ignored) {
            return null;
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static void setImportUiLocked(
            boolean locked,
            Button enterBtn,
            Button testBtn,
            Button scanBtn,
            TextView importChip,
            TextView localChip,
            TextView emuChip,
            EditText input) {
        if (enterBtn != null) enterBtn.setEnabled(!locked);
        if (testBtn != null) testBtn.setEnabled(!locked);
        if (scanBtn != null) scanBtn.setEnabled(!locked);
        if (importChip != null) importChip.setEnabled(!locked);
        if (localChip != null) localChip.setEnabled(!locked);
        if (emuChip != null) emuChip.setEnabled(!locked);
        if (input != null) input.setEnabled(!locked);
    }

    private static void startBaseZipImport(
            final HandleSDKActivity activity,
            final Handler mainHandler,
            final EditText input,
            final String[] lastProbedKey,
            final boolean[] lastProbedTls,
            final AtomicBoolean importing,
            final AtomicBoolean enteredGame,
            final TextView statusTv,
            final ProgressBar importBar,
            final TextView importInfoTv,
            final Button enterBtn,
            final Button testBtn,
            final Button scanBtn,
            final TextView importChip,
            final TextView localChip,
            final TextView emuChip) {
        if (!importing.compareAndSet(false, true)) {
            return;
        }
        try {
            activity.getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        } catch (Throwable ignored) {
        }
        setImportUiLocked(true, enterBtn, testBtn, scanBtn, importChip, localChip, emuChip, input);
        importBar.setVisibility(View.VISIBLE);
        importBar.setIndeterminate(true);
        importInfoTv.setVisibility(View.VISIBLE);
        importInfoTv.setText("正在查找底包文件 (agf_cdn_base_part*.zip)...");
        statusTv.setTextColor(Color.parseColor("#6A1B9A"));
        statusTv.setText("正在准备多线程高速导入本地游戏目录，请保持屏幕常亮勿退出...");

        final String rawInput = input.getText() == null ? "" : input.getText().toString();
        Thread runner = new Thread(new Runnable() {
            @Override
            public void run() {
                long startMs = System.currentTimeMillis();
                try {
                    File extFiles = activity.getExternalFilesDir(null);
                    if (extFiles == null) {
                        throw new IOException("无法获取应用外部存储目录 getExternalFilesDir");
                    }
                    if (!extFiles.exists() && !extFiles.mkdirs()) {
                        throw new IOException("无法创建游戏目录: " + extFiles.getAbsolutePath());
                    }
                    final String extCanonical = extFiles.getCanonicalPath();

                    final List<File> localZips = findReadableLocalBaseZips(activity);
                    RemotePartsMeta remoteMeta = null;
                    if (localZips.isEmpty()) {
                        remoteMeta = resolveRemotePartsSource(rawInput, lastProbedKey[0], lastProbedTls[0]);
                        if (remoteMeta == null) {
                            File appExt = activity.getExternalFilesDir(null);
                            String appHint = appExt != null ? ("\n   或客户端免权限目录 " + new File(appExt, "AGFServer").getAbsolutePath()) : "";
                            throw new IOException("未找到可用的底包分片。\n"
                                    + "请确认：\n"
                                    + "1) 已把 agf_cdn_base_part*.zip 放入手机 /sdcard/AGFServer/" + appHint + "；\n"
                                    + "2) 或已开启服务端存储权限并启动服务，以通过服务端高速流式导入。");
                        }
                    }

                    final boolean useLocal = !localZips.isEmpty();
                    final int totalParts = useLocal ? localZips.size() : remoteMeta.parts.size();
                    long expectedBytes = 0L;
                    int expectedFiles = 0;
                    if (useLocal) {
                        for (File f : localZips) expectedBytes += f.length();
                    } else {
                        for (RemoteZipPart p : remoteMeta.parts) {
                            expectedBytes += p.size;
                            expectedFiles += p.entries;
                        }
                    }
                    final long totalBytesTarget = Math.max(1L, expectedBytes);
                    final int totalFilesHint = expectedFiles;

                    final AtomicLong bytesProcessed = new AtomicLong(0L);
                    final AtomicLong bytesWritten = new AtomicLong(0L);
                    final AtomicInteger filesDone = new AtomicInteger(0);
                    final AtomicInteger filesSkipped = new AtomicInteger(0);
                    final AtomicBoolean abort = new AtomicBoolean(false);
                    final Map<String, byte[]> deferredControl = new ConcurrentHashMap<>();
                    final Map<String, Integer> deferredControlOrder = new ConcurrentHashMap<>();

                    final Runnable progressTick = new Runnable() {
                        @Override
                        public void run() {
                            if (!isActivityAlive(activity) || !importing.get()) return;
                            long procB = bytesProcessed.get();
                            long writB = bytesWritten.get();
                            int fDone = filesDone.get();
                            int fSkip = filesSkipped.get();
                            double elapsedSec = Math.max(0.1, (System.currentTimeMillis() - startMs) / 1000.0);
                            double mbps = (writB / (1024.0 * 1024.0)) / elapsedSec;
                            int pct = (int) Math.min(999L, (procB * 1000L) / totalBytesTarget);
                            importBar.setIndeterminate(false);
                            importBar.setProgress(pct);
                            String totalStr = totalFilesHint > 0 ? ("/" + totalFilesHint) : "";
                            importInfoTv.setText(String.format(Locale.US,
                                    "方式：%s (%d 卷 · %d 线程) · 已处理 %d%s 文件 (跳过 %d) · %.2f / %.2f GB · %.1f MB/s",
                                    useLocal ? "本机直读" : "服务端高速通道",
                                    totalParts, IMPORT_WORKERS, fDone, totalStr, fSkip,
                                    procB / (1024.0 * 1024.0 * 1024.0),
                                    totalBytesTarget / (1024.0 * 1024.0 * 1024.0),
                                    mbps));
                            mainHandler.postDelayed(this, 250L);
                        }
                    };
                    mainHandler.post(progressTick);

                    // Phase 1: import base archives in parallel; Phase 2: import patch archives in parallel
                    // so patch entries and deferred control files (version/files) deterministically override base.
                    if (useLocal) {
                        List<File> baseLocal = new ArrayList<>();
                        List<File> patchLocal = new ArrayList<>();
                        for (File zf : localZips) {
                            if (zf.getName().toLowerCase(Locale.US).contains("patch")) {
                                patchLocal.add(zf);
                            } else {
                                baseLocal.add(zf);
                            }
                        }
                        Collections.sort(baseLocal, new Comparator<File>() {
                            @Override
                            public int compare(File a, File b) {
                                return comparePartNames(a.getName(), b.getName());
                            }
                        });
                        Collections.sort(patchLocal, new Comparator<File>() {
                            @Override
                            public int compare(File a, File b) {
                                return comparePartNames(a.getName(), b.getName());
                            }
                        });
                        List<List<File>> phases = new ArrayList<>(2);
                        if (!baseLocal.isEmpty()) phases.add(baseLocal);
                        if (!patchLocal.isEmpty()) phases.add(patchLocal);
                        for (int phaseIdx = 0; phaseIdx < phases.size(); phaseIdx++) {
                            List<File> phase = phases.get(phaseIdx);
                            final int phaseBase = phaseIdx * 10000;
                            int threads = Math.min(IMPORT_WORKERS, Math.max(1, phase.size()));
                            ExecutorService pool = Executors.newFixedThreadPool(threads);
                            List<Future<Void>> futures = new ArrayList<>(phase.size());
                            for (int i = 0; i < phase.size(); i++) {
                                final File zf = phase.get(i);
                                final int partOrder = phaseBase + i;
                                futures.add(pool.submit(new Callable<Void>() {
                                    @Override
                                    public Void call() throws Exception {
                                        importLocalZipFile(zf, extFiles, extCanonical, abort,
                                                bytesProcessed, bytesWritten, filesDone, filesSkipped,
                                                deferredControl, deferredControlOrder, partOrder);
                                        return null;
                                    }
                                }));
                            }
                            pool.shutdown();
                            Throwable firstErr = null;
                            for (Future<Void> fut : futures) {
                                try {
                                    fut.get();
                                } catch (Throwable t) {
                                    abort.set(true);
                                    if (firstErr == null) {
                                        firstErr = t.getCause() != null ? t.getCause() : t;
                                    }
                                }
                            }
                            if (firstErr != null) {
                                throw firstErr;
                            }
                        }
                    } else {
                        final RemotePartsMeta rm = remoteMeta;
                        List<RemoteZipPart> baseRemote = new ArrayList<>();
                        List<RemoteZipPart> patchRemote = new ArrayList<>();
                        for (RemoteZipPart part : rm.parts) {
                            if (part.name != null && part.name.toLowerCase(Locale.US).contains("patch")) {
                                patchRemote.add(part);
                            } else {
                                baseRemote.add(part);
                            }
                        }
                        Collections.sort(baseRemote, new Comparator<RemoteZipPart>() {
                            @Override
                            public int compare(RemoteZipPart a, RemoteZipPart b) {
                                return comparePartNames(a.name, b.name);
                            }
                        });
                        Collections.sort(patchRemote, new Comparator<RemoteZipPart>() {
                            @Override
                            public int compare(RemoteZipPart a, RemoteZipPart b) {
                                return comparePartNames(a.name, b.name);
                            }
                        });
                        List<List<RemoteZipPart>> phases = new ArrayList<>(2);
                        if (!baseRemote.isEmpty()) phases.add(baseRemote);
                        if (!patchRemote.isEmpty()) phases.add(patchRemote);
                        for (int phaseIdx = 0; phaseIdx < phases.size(); phaseIdx++) {
                            List<RemoteZipPart> phase = phases.get(phaseIdx);
                            final int phaseBase = phaseIdx * 10000;
                            int threads = Math.min(IMPORT_WORKERS, Math.max(1, phase.size()));
                            ExecutorService pool = Executors.newFixedThreadPool(threads);
                            List<Future<Void>> futures = new ArrayList<>(phase.size());
                            for (int i = 0; i < phase.size(); i++) {
                                final RemoteZipPart part = phase.get(i);
                                final int partOrder = phaseBase + i;
                                futures.add(pool.submit(new Callable<Void>() {
                                    @Override
                                    public Void call() throws Exception {
                                        importRemoteZipPart(rm, part, extFiles, extCanonical, abort,
                                                bytesProcessed, bytesWritten, filesDone, filesSkipped,
                                                deferredControl, deferredControlOrder, partOrder);
                                        return null;
                                    }
                                }));
                            }
                            pool.shutdown();
                            Throwable firstErr = null;
                            for (Future<Void> fut : futures) {
                                try {
                                    fut.get();
                                } catch (Throwable t) {
                                    abort.set(true);
                                    if (firstErr == null) {
                                        firstErr = t.getCause() != null ? t.getCause() : t;
                                    }
                                }
                            }
                            if (firstErr != null) {
                                throw firstErr;
                            }
                        }
                    }

                    // Write deferred control files (version/files/kvl.kvl) last so interrupted imports stay resumable.
                    for (Map.Entry<String, byte[]> kv : deferredControl.entrySet()) {
                        writeTargetBytes(extFiles, extCanonical, kv.getKey(), kv.getValue());
                    }
                    syncKvlLedgerAfterImport(activity, true);

                    final double secs = Math.max(0.1, (System.currentTimeMillis() - startMs) / 1000.0);
                    final int finalDone = filesDone.get();
                    final int finalSkip = filesSkipped.get();
                    final long finalWrit = bytesWritten.get();
                    mainHandler.post(new Runnable() {
                        @Override
                        public void run() {
                            importing.set(false);
                            if (!isActivityAlive(activity)) return;
                            setImportUiLocked(false, enterBtn, testBtn, scanBtn, importChip, localChip, emuChip, input);
                            importBar.setIndeterminate(false);
                            importBar.setProgress(1000);
                            importInfoTv.setText(String.format(Locale.US,
                                    "导入完成！共 %d 文件（新写入 %.2f GB，跳过 %d 个已存在文件），耗时 %.1f 秒",
                                    finalDone, finalWrit / (1024.0 * 1024.0 * 1024.0), finalSkip, secs));
                            statusTv.setTextColor(Color.parseColor("#2E7D32"));
                            statusTv.setText("底包导入完成！现在点击「连接并进游戏」即可跳过漫长下载极速进入主界面！");
                        }
                    });
                } catch (final Throwable err) {
                    mainHandler.post(new Runnable() {
                        @Override
                        public void run() {
                            importing.set(false);
                            if (!isActivityAlive(activity)) return;
                            setImportUiLocked(false, enterBtn, testBtn, scanBtn, importChip, localChip, emuChip, input);
                            importBar.setVisibility(View.GONE);
                            importInfoTv.setVisibility(View.GONE);
                            statusTv.setTextColor(Color.parseColor("#C62828"));
                            statusTv.setText("底包导入中断/失败: " + err.getMessage() + "\n（已写入的文件会保留，修复后再次点击导入可自动续导）");
                        }
                    });
                }
            }
        }, "AGF-BaseImporter");
        runner.setDaemon(true);
        runner.start();
    }

    private static RemotePartsMeta resolveRemotePartsSource(String rawInput, String lastProbedKey, boolean lastProbedTls) {
        List<HostPort> candidates = new ArrayList<>();
        HostPort parsed = parseHostPort(rawInput, DEFAULT_PORT);
        if (parsed != null) {
            candidates.add(parsed);
        }
        candidates.add(new HostPort(LOCAL_HOST, DEFAULT_PORT, false, false));
        candidates.add(new HostPort(EMU_HOST, DEFAULT_PORT, false, false));
        for (int fbPort : CANDIDATE_HTTP_PORTS) {
            if (fbPort == DEFAULT_PORT) continue;
            if (parsed != null && !parsed.explicitPort) {
                candidates.add(new HostPort(parsed.host, fbPort, parsed.forceTls, true));
            }
            candidates.add(new HostPort(LOCAL_HOST, fbPort, false, true));
            candidates.add(new HostPort(EMU_HOST, fbPort, false, true));
        }
        for (HostPort hp : candidates) {
            String key = formatHostPort(hp.host, hp.port);
            boolean tryTls = hp.forceTls || (key.equals(lastProbedKey) && lastProbedTls);
            if (LocalHttpProxy.isLocalLoopbackHost(hp.host)) {
                tryTls = false;
            }
            RemotePartsMeta meta = fetchServerParts(hp.host, hp.port, tryTls, 1800);
            if (meta != null && !meta.parts.isEmpty()) {
                return meta;
            }
            if (!tryTls && !LocalHttpProxy.isLocalLoopbackHost(hp.host)) {
                meta = fetchServerParts(hp.host, hp.port, true, 2000);
                if (meta != null && !meta.parts.isEmpty()) {
                    return meta;
                }
            }
        }
        return null;
    }

    private static int comparePartNames(String a, String b) {
        if (a == null) a = "";
        if (b == null) b = "";
        String la = a.toLowerCase(Locale.US);
        String lb = b.toLowerCase(Locale.US);
        int pa = extractPartNumber(la);
        int pb = extractPartNumber(lb);
        if (pa >= 0 && pb >= 0 && pa != pb) {
            return Integer.compare(pa, pb);
        }
        return la.compareTo(lb);
    }

    private static int extractPartNumber(String lowerName) {
        int idx = lowerName.lastIndexOf("part");
        if (idx < 0) return -1;
        int pos = idx + 4;
        int val = 0;
        boolean any = false;
        while (pos < lowerName.length()) {
            char c = lowerName.charAt(pos);
            if (c >= '0' && c <= '9') {
                val = val * 10 + (c - '0');
                any = true;
                pos++;
            } else {
                break;
            }
        }
        return any ? val : -1;
    }

    private static void putDeferredControl(
            Map<String, byte[]> deferredControl,
            Map<String, Integer> deferredControlOrder,
            String rel,
            byte[] data,
            int partOrder) {
        synchronized (deferredControl) {
            Integer prev = deferredControlOrder.get(rel);
            if (prev == null || partOrder >= prev) {
                deferredControl.put(rel, data);
                deferredControlOrder.put(rel, partOrder);
            }
        }
    }

    private static void importLocalZipFile(
            File zipFile,
            File extFiles,
            String extCanonical,
            AtomicBoolean abort,
            AtomicLong bytesProcessed,
            AtomicLong bytesWritten,
            AtomicInteger filesDone,
            AtomicInteger filesSkipped,
            Map<String, byte[]> deferredControl,
            Map<String, Integer> deferredControlOrder,
            int partOrder) throws IOException {
        byte[] buf = new byte[IO_BUF_BYTES];
        try (ZipFile zf = new ZipFile(zipFile)) {
            Enumeration<? extends ZipEntry> en = zf.entries();
            while (en.hasMoreElements() && !abort.get()) {
                ZipEntry e = en.nextElement();
                if (e.isDirectory()) continue;
                String rel = normalizeImportEntryPath(e.getName());
                if (rel == null) continue;
                long sz = e.getSize();
                if (isDeferredControlFile(rel)) {
                    try (InputStream in = zf.getInputStream(e)) {
                        putDeferredControl(deferredControl, deferredControlOrder, rel, readStreamSmallBytes(in), partOrder);
                    }
                    if (sz > 0) bytesProcessed.addAndGet(sz);
                    filesDone.incrementAndGet();
                    continue;
                }
                File outFile = resolveSafeTargetFile(extFiles, extCanonical, rel);
                if (outFile == null) continue;
                if (sz >= 0 && outFile.isFile() && outFile.length() == sz) {
                    bytesProcessed.addAndGet(sz);
                    filesSkipped.incrementAndGet();
                    filesDone.incrementAndGet();
                    continue;
                }
                try (InputStream in = zf.getInputStream(e)) {
                    long wrote = writeStreamToFile(in, outFile, buf);
                    bytesProcessed.addAndGet(wrote);
                    bytesWritten.addAndGet(wrote);
                    filesDone.incrementAndGet();
                }
            }
        }
    }

    private static void importRemoteZipPart(
            RemotePartsMeta meta,
            RemoteZipPart part,
            File extFiles,
            String extCanonical,
            AtomicBoolean abort,
            AtomicLong bytesProcessed,
            AtomicLong bytesWritten,
            AtomicInteger filesDone,
            AtomicInteger filesSkipped,
            Map<String, byte[]> deferredControl,
            Map<String, Integer> deferredControlOrder,
            int partOrder) throws IOException {
        HttpURLConnection conn = null;
        byte[] buf = new byte[IO_BUF_BYTES];
        try {
            URL url = new URL((meta.tls ? "https://" : "http://") + meta.host + ":" + meta.port + "/__agf_cdn_part/" + part.index);
            conn = (HttpURLConnection) url.openConnection();
            if (meta.tls && conn instanceof HttpsURLConnection) {
                HttpsURLConnection sc = (HttpsURLConnection) conn;
                sc.setSSLSocketFactory(LocalHttpProxy.getTrustAllSslSocketFactory());
                sc.setHostnameVerifier(TRUST_ALL_HOSTNAMES);
            }
            conn.setConnectTimeout(8000);
            conn.setReadTimeout(30000);
            conn.setRequestMethod("GET");
            conn.setUseCaches(false);
            int code = conn.getResponseCode();
            if (code != 200) {
                throw new IOException("下载分片 " + part.name + " 失败: HTTP " + code);
            }
            try (ZipInputStream zis = new ZipInputStream(new BufferedInputStream(conn.getInputStream(), IO_BUF_BYTES))) {
                ZipEntry e;
                while ((e = zis.getNextEntry()) != null && !abort.get()) {
                    if (e.isDirectory()) continue;
                    String rel = normalizeImportEntryPath(e.getName());
                    if (rel == null) continue;
                    long sz = e.getSize();
                    if (isDeferredControlFile(rel)) {
                        putDeferredControl(deferredControl, deferredControlOrder, rel, readStreamSmallBytes(zis), partOrder);
                        if (sz > 0) bytesProcessed.addAndGet(sz);
                        filesDone.incrementAndGet();
                        continue;
                    }
                    File outFile = resolveSafeTargetFile(extFiles, extCanonical, rel);
                    if (outFile == null) continue;
                    if (sz >= 0 && outFile.isFile() && outFile.length() == sz) {
                        bytesProcessed.addAndGet(sz);
                        filesSkipped.incrementAndGet();
                        filesDone.incrementAndGet();
                        continue;
                    }
                    long wrote = writeStreamToFile(zis, outFile, buf);
                    bytesProcessed.addAndGet(wrote);
                    bytesWritten.addAndGet(wrote);
                    filesDone.incrementAndGet();
                }
            }
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static String normalizeImportEntryPath(String raw) {
        if (raw == null || raw.isEmpty() || raw.indexOf('\0') >= 0) {
            return null;
        }
        String s = raw.replace('\\', '/');
        while (s.startsWith("./")) s = s.substring(2);
        while (s.startsWith("/")) s = s.substring(1);
        if (s.isEmpty()) return null;
        if (s.startsWith("cdn/go.OtakuGames.ArteryGear.bilibili/")) {
            s = s.substring("cdn/go.OtakuGames.ArteryGear.bilibili/".length());
        } else if (s.startsWith("go.OtakuGames.ArteryGear.bilibili/")) {
            s = s.substring("go.OtakuGames.ArteryGear.bilibili/".length());
        }
        if (s.startsWith("files/")) {
            s = s.substring("files/".length());
        }
        if (s.isEmpty() || s.contains("..")) {
            return null;
        }
        for (String seg : s.split("/")) {
            if (seg.isEmpty() || ".".equals(seg) || "..".equals(seg)) {
                return null;
            }
        }
        return s;
    }

    private static boolean isDeferredControlFile(String rel) {
        return "ag_game/version".equals(rel)
                || "ag_game/files".equals(rel)
                || "ag_game/kvl.kvl".equals(rel);
    }

    /**
     * Store base zips packed an outdated QuickSave ledger (Version = 168103 with stale MD5s).
     * Because HotUpdateHelper.CheckVersion only triggers updates when localVersion < cdnVersion,
     * Version=168103 blocks all 1060xx server hotfixes permanently. Repair it in-place from the
     * companion ag_game/version and ag_game/files already stored in external files dir.
     */
    private static void repairLegacyBaseKvlIfNeeded(Context ctx) {
        syncKvlLedgerAfterImport(ctx, false);
    }

    private static void syncKvlLedgerAfterImport(Context ctx, boolean forceSync) {
        if (ctx == null) {
            return;
        }
        try {
            File extFiles = ctx.getExternalFilesDir(null);
            if (extFiles == null) {
                return;
            }
            File agDir = new File(extFiles, "ag_game");
            File kvlFile = new File(agDir, "kvl.kvl");
            File filesFile = new File(agDir, "files");
            File verFile = new File(agDir, "version");
            if (!filesFile.isFile() || !verFile.isFile()) {
                return;
            }
            String rawKvl = kvlFile.isFile() ? readFileUtf8(kvlFile) : null;
            if (!forceSync) {
                if (rawKvl == null || !rawKvl.contains("Version : 168103 : System.Int32")) {
                    return;
                }
            }
            String rawVer = readFileUtf8(verFile);
            if (rawVer == null) {
                return;
            }
            int baseVer;
            try {
                baseVer = Integer.parseInt(rawVer.trim());
            } catch (NumberFormatException ignored) {
                return;
            }
            if (baseVer <= 0 || baseVer >= 168103) {
                return;
            }

            Map<String, String[]> kvlMap = new LinkedHashMap<>();
            if (rawKvl != null) {
                String[] segments = rawKvl.split(" ; ");
                for (String seg : segments) {
                    if (seg == null || seg.isEmpty()) {
                        continue;
                    }
                    int p1 = seg.indexOf(" : ");
                    if (p1 <= 0) {
                        continue;
                    }
                    int p2 = seg.indexOf(" : ", p1 + 3);
                    if (p2 < 0) {
                        continue;
                    }
                    String k = seg.substring(0, p1).trim();
                    String v = seg.substring(p1 + 3, p2).trim();
                    String t = seg.substring(p2 + 3).trim();
                    if (!k.isEmpty() && !t.isEmpty()) {
                        kvlMap.put(k, new String[]{v, t});
                    }
                }
            }
            String[] curVerEntry = kvlMap.get("Version");
            if (!forceSync) {
                if (curVerEntry == null || !"168103".equals(curVerEntry[0]) || !"System.Int32".equals(curVerEntry[1])) {
                    return;
                }
            }

            String agCanonical = agDir.getCanonicalPath();
            int synced = 0;
            int missing = 0;
            try (BufferedReader br = new BufferedReader(new InputStreamReader(new FileInputStream(filesFile), StandardCharsets.UTF_8))) {
                String line;
                while ((line = br.readLine()) != null) {
                    String trimmed = line.trim();
                    if (trimmed.isEmpty()) {
                        continue;
                    }
                    String[] cols = trimmed.split("\\|");
                    if (cols.length < 4) {
                        continue;
                    }
                    String md5 = cols[1].trim().toLowerCase(Locale.US);
                    long expectedSize;
                    try {
                        expectedSize = Long.parseLong(cols[2].trim());
                    } catch (NumberFormatException ignored) {
                        continue;
                    }
                    String rel = cols[3].trim().replace('\\', '/');
                    while (rel.startsWith("/")) {
                        rel = rel.substring(1);
                    }
                    if (rel.isEmpty() || rel.contains("..")) {
                        continue;
                    }
                    File target = new File(agDir, rel);
                    String targetCanonical = target.getCanonicalPath();
                    if (!targetCanonical.startsWith(agCanonical + File.separator)) {
                        continue;
                    }
                    if (target.isFile() && target.length() == expectedSize) {
                        kvlMap.put(rel, new String[]{md5, "System.String"});
                        synced++;
                    } else {
                        kvlMap.remove(rel);
                        missing++;
                    }
                }
            }
            if (synced < 100) {
                return;
            }
            // Only advance Version to baseVer when every manifest entry is present on disk with exact size.
            // If any files are missing/stale (e.g. minor Lua hotfixes or missing base packs), set Version to
            // baseVer - 1 so HotUpdateHelper fetches ONLY the missing delta while keeping all synced MD5s!
            int finalVer = (missing == 0) ? baseVer : Math.max(1, baseVer - 1);
            kvlMap.put("Version", new String[]{String.valueOf(finalVer), "System.Int32"});

            StringBuilder out = new StringBuilder((rawKvl != null ? rawKvl.length() : 0) + 65536);
            boolean first = true;
            for (Map.Entry<String, String[]> e : kvlMap.entrySet()) {
                if (!first) {
                    out.append(" ; ");
                }
                first = false;
                String[] vt = e.getValue();
                out.append(e.getKey()).append(" : ").append(vt[0]).append(" : ").append(vt[1]);
            }
            byte[] encoded = out.toString().getBytes(StandardCharsets.UTF_8);
            File tmp = new File(agDir, "kvl.kvl.tmp");
            try (FileOutputStream fos = new FileOutputStream(tmp, false)) {
                fos.write(encoded);
            }
            if (kvlFile.exists() && !kvlFile.delete()) {
                try (FileOutputStream fos = new FileOutputStream(kvlFile, false)) {
                    fos.write(encoded);
                }
                tmp.delete();
                return;
            }
            if (!tmp.renameTo(kvlFile)) {
                try (FileOutputStream fos = new FileOutputStream(kvlFile, false)) {
                    fos.write(encoded);
                }
                tmp.delete();
            }
        } catch (Throwable ignored) {
        }
    }

    private static String readFileUtf8(File f) throws IOException {
        try (FileInputStream fis = new FileInputStream(f)) {
            return new String(readStreamSmallBytes(fis), StandardCharsets.UTF_8);
        }
    }

    private static File resolveSafeTargetFile(File extFiles, String extCanonical, String rel) throws IOException {
        File outFile = new File(extFiles, rel);
        String outCanonical = outFile.getCanonicalPath();
        if (!outCanonical.startsWith(extCanonical + File.separator)) {
            return null;
        }
        File parent = outFile.getParentFile();
        if (parent != null && !parent.exists()) {
            parent.mkdirs();
        }
        return outFile;
    }

    private static long writeStreamToFile(InputStream in, File outFile, byte[] buf) throws IOException {
        long total = 0L;
        try (FileOutputStream fos = new FileOutputStream(outFile, false)) {
            int n;
            while ((n = in.read(buf)) != -1) {
                fos.write(buf, 0, n);
                total += n;
            }
        }
        return total;
    }

    private static byte[] readStreamSmallBytes(InputStream in) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream(4096);
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) != -1) {
            out.write(buf, 0, n);
        }
        return out.toByteArray();
    }

    private static void writeTargetBytes(File extFiles, String extCanonical, String rel, byte[] data) throws IOException {
        File outFile = resolveSafeTargetFile(extFiles, extCanonical, rel);
        if (outFile == null) return;
        try (FileOutputStream fos = new FileOutputStream(outFile, false)) {
            fos.write(data);
        }
    }

    private static boolean isActivityAlive(Activity activity) {
        if (activity == null || activity.isFinishing()) {
            return false;
        }
        if (Build.VERSION.SDK_INT >= 17 && activity.isDestroyed()) {
            return false;
        }
        return true;
    }

    private static String formatHostPort(String host, int port) {
        return port == DEFAULT_PORT ? host : (host + ":" + port);
    }

    private static void setInputProgrammatically(EditText input, AtomicBoolean programmaticEdit, String text) {
        programmaticEdit.set(true);
        try {
            input.setText(text);
            CharSequence cs = input.getText();
            if (cs != null) {
                input.setSelection(cs.length());
            }
        } finally {
            programmaticEdit.set(false);
        }
    }

    private static TextView makeChip(Context ctx, String text, String textColorHex, String bgColorHex, String strokeColorHex) {
        TextView chip = new TextView(ctx);
        chip.setText(text);
        chip.setTextSize(12f);
        chip.setTextColor(Color.parseColor(textColorHex));
        chip.setPadding(dp(ctx, 10), dp(ctx, 5), dp(ctx, 10), dp(ctx, 5));
        GradientDrawable chipBg = new GradientDrawable();
        chipBg.setColor(Color.parseColor(bgColorHex));
        chipBg.setCornerRadius(dp(ctx, 14));
        chipBg.setStroke(dp(ctx, 1), Color.parseColor(strokeColorHex));
        chip.setBackground(chipBg);
        chip.setClickable(true);
        chip.setFocusable(true);
        return chip;
    }

    private static int dp(Context ctx, int value) {
        float density = ctx.getResources().getDisplayMetrics().density;
        return Math.round(value * density);
    }

    private static final class HostPort {
        final String host;
        final int port;
        final boolean forceTls;
        final boolean explicitPort;

        HostPort(String host, int port, boolean forceTls, boolean explicitPort) {
            this.host = host;
            this.port = port;
            this.forceTls = forceTls;
            this.explicitPort = explicitPort;
        }
    }

    private static HostPort parseHostPort(String raw, int defaultPort) {
        if (raw == null) {
            return null;
        }
        String s = raw.trim();
        boolean forceTls = false;
        if (s.startsWith("http://")) {
            s = s.substring(7);
        } else if (s.startsWith("https://")) {
            s = s.substring(8);
            forceTls = true;
        }
        int slash = s.indexOf('/');
        if (slash >= 0) {
            s = s.substring(0, slash);
        }
        s = s.trim();
        if (s.isEmpty() || s.endsWith(".")) {
            return null;
        }
        int port = defaultPort;
        boolean explicitPort = false;
        if (s.startsWith("[")) {
            int rb = s.indexOf(']');
            if (rb <= 1) {
                return null;
            }
            String hostPart = s.substring(0, rb + 1);
            String rest = s.substring(rb + 1).trim();
            if (!rest.isEmpty()) {
                if (!rest.startsWith(":")) {
                    return null;
                }
                try {
                    port = Integer.parseInt(rest.substring(1).trim());
                    if (port <= 0 || port > 65535) {
                        return null;
                    }
                    explicitPort = true;
                } catch (NumberFormatException e) {
                    return null;
                }
            }
            s = hostPart;
        } else if ("::1".equals(s)) {
            s = "[::1]";
        } else {
            int colon = s.lastIndexOf(':');
            if (colon > 0) {
                String pStr = s.substring(colon + 1).trim();
                s = s.substring(0, colon).trim();
                try {
                    port = Integer.parseInt(pStr);
                    if (port <= 0 || port > 65535) {
                        return null;
                    }
                    explicitPort = true;
                } catch (NumberFormatException e) {
                    return null;
                }
            }
        }
        if (s.isEmpty()) {
            return null;
        }
        return new HostPort(s, port, forceTls, explicitPort);
    }

    private static final HostnameVerifier TRUST_ALL_HOSTNAMES = new HostnameVerifier() {
        @Override
        public boolean verify(String hostname, SSLSession session) {
            return true;
        }
    };

    private static ProbeResult probeServer(String host, int port, int timeoutMs) {
        return probeServer(host, port, false, timeoutMs);
    }

    private static ProbeResult probeServer(String host, int port, boolean forceTls, int timeoutMs) {
        if (forceTls) {
            return probeServerOnce(host, port, true, timeoutMs);
        }
        ProbeResult plain = probeServerOnce(host, port, false, timeoutMs);
        if (plain.ok) {
            return plain;
        }
        if (!LocalHttpProxy.isLocalLoopbackHost(host) && ("HTTP 501".equals(plain.error) || plain.shouldRetryTls)) {
            ProbeResult tls = probeServerOnce(host, port, true, Math.max(timeoutMs, 1500));
            if (tls.ok) {
                return tls;
            }
            if ("HTTP 501".equals(plain.error)) {
                return new ProbeResult(host, port, false, "", 0,
                        "HTTP 501 被节点拦截，且自动切换 TLS 失败 (" + tls.error + ")；请确认服务端已更新为双协议版本",
                        false, false);
            }
        }
        return plain;
    }

    private static ProbeResult probeServerWithFallback(
            final String host,
            final int preferredPort,
            boolean allowFallbackPorts,
            final boolean forceTls,
            int timeoutMs) {
        ProbeResult primary = probeServer(host, preferredPort, forceTls, timeoutMs);
        if (primary.ok || !allowFallbackPorts) {
            return primary;
        }
        List<Integer> extraPorts = new ArrayList<>();
        for (int p : CANDIDATE_HTTP_PORTS) {
            if (p != preferredPort) {
                extraPorts.add(p);
            }
        }
        if (extraPorts.isEmpty()) {
            return primary;
        }
        final int fbTimeout = Math.min(Math.max(timeoutMs, 350), 700);
        ExecutorService exec = Executors.newFixedThreadPool(extraPorts.size());
        List<Future<ProbeResult>> futures = new ArrayList<>(extraPorts.size());
        for (final int p : extraPorts) {
            futures.add(exec.submit(new Callable<ProbeResult>() {
                @Override
                public ProbeResult call() {
                    return probeServer(host, p, forceTls, fbTimeout);
                }
            }));
        }
        exec.shutdown();
        for (Future<ProbeResult> f : futures) {
            try {
                ProbeResult r = f.get();
                if (r != null && r.ok) {
                    return r;
                }
            } catch (Exception ignored) {
            }
        }
        return primary;
    }

    private static ProbeResult probeServerOnce(String host, int port, boolean tls, int timeoutMs) {
        long start = System.currentTimeMillis();
        HttpURLConnection conn = null;
        try {
            URL url = new URL((tls ? "https://" : "http://") + host + ":" + port + "/files/ag_game/version");
            conn = (HttpURLConnection) url.openConnection();
            if (tls && conn instanceof HttpsURLConnection) {
                HttpsURLConnection sconn = (HttpsURLConnection) conn;
                sconn.setSSLSocketFactory(LocalHttpProxy.getTrustAllSslSocketFactory());
                sconn.setHostnameVerifier(TRUST_ALL_HOSTNAMES);
            }
            conn.setConnectTimeout(timeoutMs);
            conn.setReadTimeout(timeoutMs);
            conn.setRequestMethod("GET");
            conn.setUseCaches(false);
            conn.setRequestProperty("Connection", "close");
            int code = conn.getResponseCode();
            if (code != 200) {
                return new ProbeResult(host, port, false, "", 0, "HTTP " + code, tls, code == 501);
            }
            InputStream in = conn.getInputStream();
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            try {
                byte[] buf = new byte[256];
                int n;
                while ((n = in.read(buf)) != -1) {
                    out.write(buf, 0, n);
                    if (out.size() > 256) break;
                }
            } finally {
                try {
                    in.close();
                } catch (Exception ignored) {
                }
            }
            String ver = new String(out.toByteArray(), StandardCharsets.UTF_8).trim();
            if (ver.isEmpty() || ver.length() > 32) {
                return new ProbeResult(host, port, false, "", 0, "非 AGF 服务端响应", tls, false);
            }
            for (int i = 0; i < ver.length(); i++) {
                char c = ver.charAt(i);
                if (c < '0' || c > '9') {
                    return new ProbeResult(host, port, false, "", 0, "版本格式不匹配", tls, false);
                }
            }
            return new ProbeResult(host, port, true, ver, System.currentTimeMillis() - start, "", tls, false);
        } catch (Exception e) {
            boolean retryTls = !tls && (e instanceof java.net.ProtocolException || e instanceof java.io.EOFException);
            return new ProbeResult(host, port, false, "", 0, e.getClass().getSimpleName() + ": " + e.getMessage(), tls, retryTls);
        } finally {
            if (conn != null) {
                conn.disconnect();
            }
        }
    }

    private static final class ProbeResult {
        final String host;
        final int port;
        final boolean ok;
        final String version;
        final long latencyMs;
        final String error;
        final boolean useTls;
        final boolean shouldRetryTls;

        ProbeResult(String host, int port, boolean ok, String version, long latencyMs, String error, boolean useTls, boolean shouldRetryTls) {
            this.host = host;
            this.port = port;
            this.ok = ok;
            this.version = version;
            this.latencyMs = latencyMs;
            this.error = error;
            this.useTls = useTls;
            this.shouldRetryTls = shouldRetryTls;
        }
    }

    private static List<String> localLanIPv4s() {
        List<String> out = new ArrayList<>();
        try {
            Enumeration<NetworkInterface> ifaces = NetworkInterface.getNetworkInterfaces();
            while (ifaces != null && ifaces.hasMoreElements()) {
                NetworkInterface nif = ifaces.nextElement();
                if (!nif.isUp() || nif.isLoopback()) {
                    continue;
                }
                Enumeration<InetAddress> addrs = nif.getInetAddresses();
                while (addrs.hasMoreElements()) {
                    InetAddress addr = addrs.nextElement();
                    if (addr instanceof Inet4Address && !addr.isLoopbackAddress()) {
                        String ip = addr.getHostAddress();
                        if (ip != null && !ip.startsWith("169.254.") && !out.contains(ip)) {
                            out.add(ip);
                        }
                    }
                }
            }
        } catch (Exception ignored) {
        }
        return out;
    }

    private static String guessLanPrefix() {
        List<String> ips = localLanIPv4s();
        for (String ip : ips) {
            if (ip.startsWith("192.168.") || ip.startsWith("10.") || ip.startsWith("172.")) {
                int dot = ip.lastIndexOf('.');
                if (dot > 0) {
                    return ip.substring(0, dot + 1);
                }
            }
        }
        return "";
    }

    private static List<ProbeResult> scanLocalSubnets(final int port) {
        List<String> prefixes = new ArrayList<>();
        List<String> selfIps = localLanIPv4s();
        for (String ip : selfIps) {
            int dot = ip.lastIndexOf('.');
            if (dot > 0) {
                String p = ip.substring(0, dot + 1);
                if (!prefixes.contains(p)) {
                    prefixes.add(p);
                }
            }
        }
        if (prefixes.isEmpty()) {
            return Collections.emptyList();
        }
        final List<String> candidates = new ArrayList<>();
        for (String prefix : prefixes) {
            for (int hostByte = 1; hostByte <= 254; hostByte++) {
                String cand = prefix + hostByte;
                if (!selfIps.contains(cand)) {
                    candidates.add(cand);
                }
            }
        }
        ExecutorService exec = Executors.newFixedThreadPool(24);
        List<Future<ProbeResult>> futures = new ArrayList<>(candidates.size());
        for (final String cand : candidates) {
            futures.add(exec.submit(new Callable<ProbeResult>() {
                @Override
                public ProbeResult call() {
                    return probeServer(cand, port, 380);
                }
            }));
        }
        exec.shutdown();
        List<ProbeResult> hits = new ArrayList<>();
        for (Future<ProbeResult> f : futures) {
            try {
                ProbeResult r = f.get();
                if (r != null && r.ok) {
                    hits.add(r);
                }
            } catch (Exception ignored) {
            }
        }
        return hits;
    }
}
