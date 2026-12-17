package go.OtakuGames.ArteryGear.server;

import android.app.AlertDialog;
import android.app.DatePickerDialog;
import android.app.Service;
import android.app.TimePickerDialog;
import android.content.ComponentCallbacks2;
import android.content.Context;
import android.content.DialogInterface;
import android.content.Intent;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.graphics.Insets;
import android.graphics.PixelFormat;
import android.graphics.Point;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.provider.Settings;
import android.text.TextUtils;
import android.util.DisplayMetrics;
import android.view.ContextThemeWrapper;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.WindowMetrics;
import android.view.inputmethod.InputMethodManager;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.JsPromptResult;
import android.webkit.JsResult;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.DatePicker;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.TimePicker;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.Calendar;
import java.util.Locale;

public class GmOverlayService extends Service {
    public static final String ACTION_SHOW = "go.OtakuGames.ArteryGear.server.GM_OVERLAY_SHOW";
    public static final String ACTION_SHOW_MICRO_DOT = "go.OtakuGames.ArteryGear.server.GM_OVERLAY_MICRO_DOT";
    public static final String ACTION_HIDE = "go.OtakuGames.ArteryGear.server.GM_OVERLAY_HIDE";
    private static String gmOverlayUrl() {
        return ServerService.getActiveGmBaseUrl() + "/?overlay=1&nativeFiles=1";
    }

    private static volatile boolean overlayActive = false;
    private static volatile boolean microDotMode = false;
    private static final long IDLE_WEBVIEW_RELEASE_MS = 45000L;

    private final Handler mainHandler = new Handler(Looper.getMainLooper());
    private final Runnable idleReleaseWebView = new Runnable() {
        @Override
        public void run() {
            releaseOverlayWebViewIfSafe(true);
        }
    };
    private final ServerService.StateListener serverStateListener = new ServerService.StateListener() {
        @Override
        public void onStateChanged() {
            mainHandler.post(new Runnable() {
                @Override
                public void run() {
                    refreshMicroDotAppearance();
                }
            });
        }
    };
    private Context overlayContext;
    private WindowManager windowManager;
    private View ballView;
    private WindowManager.LayoutParams ballParams;
    private boolean ballAttached = false;

    private View microDotView;
    private GradientDrawable microDotDrawable;
    private WindowManager.LayoutParams microDotParams;
    private boolean microDotAttached = false;
    private boolean microDotSnappedRight = true;

    private LinearLayout panelView;
    private WindowManager.LayoutParams panelParams;
    private boolean panelAttached = false;
    private boolean panelFocusable = false;
    private WebView gmWebView;
    private GmSaveFiles gmSaveFiles;
    private boolean gmLoaded = false;
    private AlertDialog activePickerDialog;

    public static boolean isOverlayActive() {
        return overlayActive;
    }

    public static boolean isMicroDotMode() {
        return overlayActive && microDotMode;
    }

    public static boolean isGmBallMode() {
        return overlayActive && !microDotMode;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        overlayContext = this;
        windowManager = (WindowManager) getSystemService(Context.WINDOW_SERVICE);
        if (Build.VERSION.SDK_INT >= 30 && windowManager != null && Settings.canDrawOverlays(this)) {
            overlayContext = createDisplayContext(windowManager.getDefaultDisplay())
                    .createWindowContext(overlayWindowType(), null);
            windowManager = overlayContext.getSystemService(WindowManager.class);
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : ACTION_SHOW;
        if (ACTION_HIDE.equals(action)) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (Build.VERSION.SDK_INT >= 23 && !Settings.canDrawOverlays(this)) {
            Toast.makeText(this, "未授予「显示在其他应用上层」悬浮窗权限", Toast.LENGTH_SHORT).show();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (windowManager == null) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (ACTION_SHOW_MICRO_DOT.equals(action)) {
            microDotMode = true;
            overlayActive = true;
            showMicroDot();
            ServerService.notifyListener();
            return START_STICKY;
        }
        microDotMode = false;
        detachMicroDot();
        if (!overlayActive) {
            overlayActive = true;
            showBall();
            ServerService.notifyListener();
        } else if (!ballAttached && !panelAttached) {
            showBall();
            ServerService.notifyListener();
        }
        return START_NOT_STICKY;
    }

    @Override
    public void onConfigurationChanged(Configuration newConfig) {
        super.onConfigurationChanged(newConfig);
        if (windowManager == null) {
            return;
        }
        DisplayMetrics dm = getResources().getDisplayMetrics();
        if (ballAttached && ballView != null && ballParams != null) {
            int maxX = Math.max(0, dm.widthPixels - dp(52));
            int maxY = Math.max(0, dm.heightPixels - dp(52));
            ballParams.x = Math.max(0, Math.min(ballParams.x, maxX));
            ballParams.y = Math.max(0, Math.min(ballParams.y, maxY));
            try {
                windowManager.updateViewLayout(ballView, ballParams);
            } catch (Throwable ignored) {
            }
        }
        if (panelAttached && panelView != null && panelParams != null) {
            applyPanelDimensions(panelParams);
            try {
                windowManager.updateViewLayout(panelView, panelParams);
            } catch (Throwable ignored) {
            }
        }
        if (microDotAttached && microDotView != null && microDotParams != null) {
            int dotW = dp(18);
            int dotH = dp(38);
            int maxX = Math.max(0, dm.widthPixels - dotW);
            int maxY = Math.max(0, dm.heightPixels - dotH);
            microDotParams.x = microDotSnappedRight ? maxX : 0;
            microDotParams.y = Math.max(dp(24), Math.min(microDotParams.y, maxY));
            try {
                windowManager.updateViewLayout(microDotView, microDotParams);
            } catch (Throwable ignored) {
            }
        }
    }

    @Override
    public void onTrimMemory(int level) {
        super.onTrimMemory(level);
        if (level >= ComponentCallbacks2.TRIM_MEMORY_BACKGROUND
                || (level >= ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN && !panelAttached)) {
            releaseOverlayWebViewIfSafe(false);
        }
    }

    @Override
    public void onDestroy() {
        ServerService.removeStateListener(serverStateListener);
        mainHandler.removeCallbacks(idleReleaseWebView);
        dismissActivePicker();
        detachMicroDot();
        detachBall();
        detachPanel();
        forceReleaseOverlayWebView();
        panelView = null;
        ballView = null;
        microDotView = null;
        microDotDrawable = null;
        overlayActive = false;
        microDotMode = false;
        ServerService.notifyListener();
        super.onDestroy();
    }

    private void releaseOverlayWebViewIfSafe(boolean rescheduleIfBusy) {
        if (panelAttached) {
            return;
        }
        if (gmSaveFiles != null && gmSaveFiles.isBusy()) {
            if (rescheduleIfBusy && overlayActive) {
                mainHandler.removeCallbacks(idleReleaseWebView);
                mainHandler.postDelayed(idleReleaseWebView, 15000L);
            }
            return;
        }
        forceReleaseOverlayWebView();
    }

    private void forceReleaseOverlayWebView() {
        if (gmSaveFiles != null) {
            gmSaveFiles.resetPage();
            gmSaveFiles = null;
        }
        if (gmWebView != null) {
            try {
                gmWebView.removeJavascriptInterface("__agfOverlay");
                ViewGroup parent = (ViewGroup) gmWebView.getParent();
                if (parent != null) {
                    parent.removeView(gmWebView);
                }
                gmWebView.stopLoading();
                gmWebView.destroy();
            } catch (Throwable ignored) {
            }
            gmWebView = null;
        }
        gmLoaded = false;
    }

    private void ensureOverlayWebViewInPanel() {
        if (panelView != null && gmWebView == null) {
            gmWebView = createOverlayWebView();
            panelView.addView(gmWebView, new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));
            gmLoaded = false;
        }
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @SuppressWarnings("deprecation")
    private int overlayWindowType() {
        return Build.VERSION.SDK_INT >= 26
                ? WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
                : WindowManager.LayoutParams.TYPE_PHONE;
    }

    private void showMicroDot() {
        mainHandler.removeCallbacks(idleReleaseWebView);
        detachBall();
        detachPanel();
        // Zero-WebView guarantee: release any previous GM WebView immediately.
        forceReleaseOverlayWebView();

        ServerService.addStateListener(serverStateListener);
        if (microDotView == null) {
            buildMicroDotView();
        }
        refreshMicroDotAppearance();
        if (microDotParams == null) {
            DisplayMetrics dm = getResources().getDisplayMetrics();
            int dotW = dp(18);
            microDotParams = new WindowManager.LayoutParams(
                    dotW,
                    dp(38),
                    overlayWindowType(),
                    WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                            | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN,
                    PixelFormat.TRANSLUCENT
            );
            microDotParams.gravity = Gravity.TOP | Gravity.START;
            microDotParams.x = microDotSnappedRight ? Math.max(0, dm.widthPixels - dotW) : 0;
            microDotParams.y = Math.max(dp(80), dm.heightPixels / 3);
        }
        if (!microDotAttached) {
            try {
                windowManager.addView(microDotView, microDotParams);
                microDotAttached = true;
            } catch (Throwable t) {
                Toast.makeText(this, "无法显示防杀微点: " + t.getMessage(), Toast.LENGTH_SHORT).show();
                stopSelf();
            }
        }
    }

    private void detachMicroDot() {
        ServerService.removeStateListener(serverStateListener);
        if (microDotAttached && microDotView != null && windowManager != null) {
            try {
                windowManager.removeView(microDotView);
            } catch (Throwable ignored) {
            }
        }
        microDotAttached = false;
    }

    private void buildMicroDotView() {
        View dot = new View(overlayContext);
        GradientDrawable bg = new GradientDrawable();
        bg.setShape(GradientDrawable.RECTANGLE);
        bg.setCornerRadius(dp(9));
        bg.setColor(Color.parseColor("#B82E7D32"));
        bg.setStroke(dp(1), Color.parseColor("#D8FFFFFF"));
        dot.setBackground(bg);
        dot.setAlpha(0.75f);
        if (Build.VERSION.SDK_INT >= 21) {
            dot.setElevation(dp(3));
        }
        microDotDrawable = bg;

        dot.setOnTouchListener(new View.OnTouchListener() {
            private int startX;
            private int startY;
            private float touchX;
            private float touchY;
            private boolean dragged;

            @Override
            public boolean onTouch(View v, MotionEvent event) {
                if (microDotParams == null) {
                    return false;
                }
                int action = event.getActionMasked();
                if (action == MotionEvent.ACTION_DOWN) {
                    startX = microDotParams.x;
                    startY = microDotParams.y;
                    touchX = event.getRawX();
                    touchY = event.getRawY();
                    dragged = false;
                    return true;
                } else if (action == MotionEvent.ACTION_MOVE) {
                    int dx = Math.round(event.getRawX() - touchX);
                    int dy = Math.round(event.getRawY() - touchY);
                    if (!dragged && Math.hypot(dx, dy) > dp(6)) {
                        dragged = true;
                    }
                    if (dragged) {
                        DisplayMetrics dm = getResources().getDisplayMetrics();
                        int maxX = Math.max(0, dm.widthPixels - dp(18));
                        int maxY = Math.max(0, dm.heightPixels - dp(38));
                        microDotParams.x = Math.max(0, Math.min(startX + dx, maxX));
                        microDotParams.y = Math.max(dp(20), Math.min(startY + dy, maxY));
                        try {
                            windowManager.updateViewLayout(microDotView, microDotParams);
                        } catch (Throwable ignored) {
                        }
                    }
                    return true;
                } else if (action == MotionEvent.ACTION_UP) {
                    if (dragged) {
                        // Snap to nearest left/right screen edge so it never blocks game controls.
                        DisplayMetrics dm = getResources().getDisplayMetrics();
                        int maxX = Math.max(0, dm.widthPixels - dp(18));
                        microDotSnappedRight = (microDotParams.x + dp(9)) >= (dm.widthPixels / 2);
                        microDotParams.x = microDotSnappedRight ? maxX : 0;
                        try {
                            windowManager.updateViewLayout(microDotView, microDotParams);
                        } catch (Throwable ignored) {
                        }
                    } else {
                        // Tap micro-dot to open the control panel (zero WebView overhead).
                        try {
                            Intent openIntent = new Intent(GmOverlayService.this, MainActivity.class);
                            openIntent.setFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                                    | Intent.FLAG_ACTIVITY_SINGLE_TOP
                                    | Intent.FLAG_ACTIVITY_CLEAR_TOP);
                            startActivity(openIntent);
                        } catch (Throwable ignored) {
                        }
                    }
                    return true;
                }
                return false;
            }
        });
        microDotView = dot;
    }

    private void refreshMicroDotAppearance() {
        if (microDotDrawable == null) {
            return;
        }
        int fill;
        int stroke;
        if (ServerService.isRecovering() || ServerService.isStarting()) {
            // Amber: starting or recovering
            fill = Color.parseColor("#CCF57C00");
            stroke = Color.parseColor("#FFE082");
        } else if (ServerService.isRunning()) {
            // Green: running healthy
            fill = Color.parseColor("#CC2E7D32");
            stroke = Color.parseColor("#A5D6A7");
        } else {
            // Gray: stopped
            fill = Color.parseColor("#AA607D8B");
            stroke = Color.parseColor("#CFD8DC");
        }
        microDotDrawable.setColor(fill);
        microDotDrawable.setStroke(dp(1), stroke);
    }

    private void showBall() {
        detachPanel();
        if (gmWebView != null) {
            mainHandler.removeCallbacks(idleReleaseWebView);
            mainHandler.postDelayed(idleReleaseWebView, IDLE_WEBVIEW_RELEASE_MS);
        }
        if (ballView == null) {
            buildBallView();
        }
        if (ballParams == null) {
            ballParams = new WindowManager.LayoutParams(
                    dp(50),
                    dp(50),
                    overlayWindowType(),
                    WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                            | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN,
                    PixelFormat.TRANSLUCENT
            );
            ballParams.gravity = Gravity.TOP | Gravity.START;
            ballParams.x = dp(12);
            ballParams.y = dp(110);
        }
        if (!ballAttached) {
            try {
                windowManager.addView(ballView, ballParams);
                ballAttached = true;
            } catch (Throwable t) {
                Toast.makeText(this, "无法显示 GM 悬浮球: " + t.getMessage(), Toast.LENGTH_SHORT).show();
                stopSelf();
            }
        }
    }

    private void detachBall() {
        if (ballAttached && ballView != null && windowManager != null) {
            try {
                windowManager.removeView(ballView);
            } catch (Throwable ignored) {
            }
        }
        ballAttached = false;
    }

    private void buildBallView() {
        TextView tv = new TextView(overlayContext);
        tv.setText("GM");
        tv.setTextColor(Color.WHITE);
        tv.setTextSize(14f);
        tv.setTypeface(Typeface.DEFAULT_BOLD);
        tv.setGravity(Gravity.CENTER);
        if (Build.VERSION.SDK_INT >= 21) {
            tv.setElevation(dp(6));
        }

        GradientDrawable circle = new GradientDrawable();
        circle.setShape(GradientDrawable.OVAL);
        circle.setColor(Color.parseColor("#E01565C0"));
        circle.setStroke(dp(2), Color.parseColor("#E3F2FD"));
        tv.setBackground(circle);

        tv.setOnTouchListener(new View.OnTouchListener() {
            private int startX;
            private int startY;
            private float touchX;
            private float touchY;
            private boolean dragged;

            @Override
            public boolean onTouch(View v, MotionEvent event) {
                if (ballParams == null) {
                    return false;
                }
                int action = event.getActionMasked();
                if (action == MotionEvent.ACTION_DOWN) {
                    startX = ballParams.x;
                    startY = ballParams.y;
                    touchX = event.getRawX();
                    touchY = event.getRawY();
                    dragged = false;
                    return true;
                } else if (action == MotionEvent.ACTION_MOVE) {
                    int dx = Math.round(event.getRawX() - touchX);
                    int dy = Math.round(event.getRawY() - touchY);
                    if (!dragged && Math.hypot(dx, dy) > dp(6)) {
                        dragged = true;
                    }
                    if (dragged) {
                        DisplayMetrics dm = getResources().getDisplayMetrics();
                        int maxX = Math.max(0, dm.widthPixels - dp(50));
                        int maxY = Math.max(0, dm.heightPixels - dp(50));
                        ballParams.x = Math.max(0, Math.min(startX + dx, maxX));
                        ballParams.y = Math.max(0, Math.min(startY + dy, maxY));
                        try {
                            windowManager.updateViewLayout(ballView, ballParams);
                        } catch (Throwable ignored) {
                        }
                    }
                    return true;
                } else if (action == MotionEvent.ACTION_UP) {
                    if (!dragged) {
                        showPanel();
                    }
                    return true;
                }
                return false;
            }
        });
        ballView = tv;
    }

    private void showPanel() {
        mainHandler.removeCallbacks(idleReleaseWebView);
        detachBall();
        if (panelView == null) {
            buildPanelView();
        } else {
            ensureOverlayWebViewInPanel();
        }
        if (panelParams == null) {
            panelParams = new WindowManager.LayoutParams(
                    WindowManager.LayoutParams.WRAP_CONTENT,
                    WindowManager.LayoutParams.WRAP_CONTENT,
                    overlayWindowType(),
                    WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                            | WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH,
                    PixelFormat.TRANSLUCENT
            );
            panelParams.gravity = Gravity.CENTER;
            panelParams.softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE;
            if (Build.VERSION.SDK_INT >= 28) {
                panelParams.layoutInDisplayCutoutMode =
                        WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_NEVER;
            }
            if (Build.VERSION.SDK_INT >= 30) {
                panelParams.setFitInsetsTypes(panelSafeInsetsTypes() | WindowInsets.Type.ime());
            }
        }
        applyPanelDimensions(panelParams);
        // Start focusable so tapping GM inputs pops up keyboard immediately;
        // tapping outside on the game automatically restores FLAG_NOT_FOCUSABLE.
        panelParams.flags &= ~WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE;
        panelFocusable = true;

        if (!panelAttached) {
            try {
                windowManager.addView(panelView, panelParams);
                panelAttached = true;
            } catch (Throwable t) {
                Toast.makeText(this, "无法展开 GM 悬浮窗: " + t.getMessage(), Toast.LENGTH_SHORT).show();
                showBall();
                return;
            }
        }
        if (gmWebView != null && !gmLoaded) {
            gmLoaded = true;
            gmWebView.loadUrl(gmOverlayUrl());
        }
    }

    private void detachPanel() {
        dismissActivePicker();
        hideSoftKeyboard();
        if (panelAttached && panelView != null && windowManager != null) {
            try {
                windowManager.removeView(panelView);
            } catch (Throwable ignored) {
            }
        }
        panelAttached = false;
    }

    private void setPanelFocusable(boolean focusable) {
        if (!panelAttached || panelView == null || panelParams == null || panelFocusable == focusable) {
            return;
        }
        panelFocusable = focusable;
        if (focusable) {
            panelParams.flags &= ~WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE;
        } else {
            hideSoftKeyboard();
            panelParams.flags |= WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE;
        }
        try {
            windowManager.updateViewLayout(panelView, panelParams);
        } catch (Throwable ignored) {
        }
    }

    private void hideSoftKeyboard() {
        if (panelView == null) {
            return;
        }
        try {
            InputMethodManager imm = (InputMethodManager) getSystemService(Context.INPUT_METHOD_SERVICE);
            if (imm != null) {
                imm.hideSoftInputFromWindow(panelView.getWindowToken(), 0);
            }
        } catch (Throwable ignored) {
        }
    }

    private static int panelSafeInsetsTypes() {
        return WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout();
    }

    @SuppressWarnings("deprecation")
    private void applyPanelDimensions(WindowManager.LayoutParams lp) {
        Point available = new Point();
        if (Build.VERSION.SDK_INT >= 30) {
            WindowMetrics metrics = windowManager.getCurrentWindowMetrics();
            Rect bounds = metrics.getBounds();
            Insets insets = metrics.getWindowInsets().getInsetsIgnoringVisibility(panelSafeInsetsTypes());
            available.set(bounds.width() - insets.left - insets.right,
                    bounds.height() - insets.top - insets.bottom);
        } else {
            windowManager.getDefaultDisplay().getSize(available);
        }
        boolean landscape = available.x > available.y;
        int preferredWidth = Math.round(available.x * (landscape ? 0.94f : 0.95f));
        int preferredHeight = Math.round(available.y * (landscape ? 0.92f : 0.86f));
        lp.width = Math.max(1, Math.min(preferredWidth, dp(landscape ? 920 : 620)));
        lp.height = Math.max(1, Math.min(preferredHeight, dp(landscape ? 620 : 680)));
    }

    private void buildPanelView() {
        LinearLayout container = new LinearLayout(overlayContext) {
            @Override
            public boolean dispatchTouchEvent(MotionEvent ev) {
                int action = ev.getActionMasked();
                if (action == MotionEvent.ACTION_OUTSIDE) {
                    setPanelFocusable(false);
                    return false;
                }
                if (action == MotionEvent.ACTION_DOWN) {
                    setPanelFocusable(true);
                }
                return super.dispatchTouchEvent(ev);
            }
        };
        container.setOrientation(LinearLayout.VERTICAL);
        GradientDrawable cardBg = new GradientDrawable();
        cardBg.setColor(Color.WHITE);
        cardBg.setCornerRadius(dp(10));
        cardBg.setStroke(dp(1), Color.parseColor("#1565C0"));
        container.setBackground(cardBg);
        if (Build.VERSION.SDK_INT >= 21) {
            container.setElevation(dp(8));
            container.setClipToOutline(true);
        }

        // Ultra-compact Top Bar
        LinearLayout header = new LinearLayout(overlayContext);
        header.setOrientation(LinearLayout.HORIZONTAL);
        header.setGravity(Gravity.CENTER_VERTICAL);
        header.setBackgroundColor(Color.parseColor("#1565C0"));
        header.setPadding(dp(8), dp(4), dp(6), dp(4));

        TextView title = new TextView(overlayContext);
        title.setText("AGF GM 悬浮窗");
        title.setTextColor(Color.WHITE);
        title.setTextSize(12.5f);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        title.setSingleLine(true);
        title.setEllipsize(TextUtils.TruncateAt.END);
        title.setLayoutParams(new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        header.addView(title);

        Button backBtn = makeBarButton("←", "#1E88E5", "#FFFFFF");
        backBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (gmWebView != null && gmWebView.canGoBack()) {
                    gmWebView.goBack();
                }
            }
        });
        header.addView(backBtn);

        Button reloadBtn = makeBarButton("刷新", "#1E88E5", "#FFFFFF");
        reloadBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (gmWebView != null) {
                    gmLoaded = true;
                    gmWebView.loadUrl(gmOverlayUrl());
                }
            }
        });
        header.addView(reloadBtn);

        Button foldBtn = makeBarButton("收起", "#FFFFFF", "#1565C0");
        foldBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                showBall();
            }
        });
        header.addView(foldBtn);

        Button closeBtn = makeBarButton("✕", "#C62828", "#FFFFFF");
        closeBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                stopSelf();
            }
        });
        header.addView(closeBtn);

        container.addView(header, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        gmWebView = createOverlayWebView();
        container.addView(gmWebView, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        panelView = container;
    }

    private WebView createOverlayWebView() {
        WebView wv = new WebView(overlayContext);
        GmSaveFiles saveFiles = new GmSaveFiles(this, wv, this::setSaveFilePickerVisible);
        gmSaveFiles = saveFiles;
        WebSettings ws = wv.getSettings();
        ws.setJavaScriptEnabled(true);
        ws.setDomStorageEnabled(true);
        ws.setDatabaseEnabled(true);
        ws.setUseWideViewPort(true);
        ws.setLoadWithOverviewMode(true);
        ws.setSupportZoom(true);
        ws.setBuiltInZoomControls(true);
        ws.setDisplayZoomControls(false);
        ws.setCacheMode(WebSettings.LOAD_DEFAULT);
        ws.setTextZoom(100);

        CookieManager cm = CookieManager.getInstance();
        cm.setAcceptCookie(true);
        if (Build.VERSION.SDK_INT >= 21) {
            cm.setAcceptThirdPartyCookies(wv, true);
        }
        wv.addJavascriptInterface(new OverlayPickerBridge(), "__agfOverlay");

        wv.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageStarted(WebView view, String url, Bitmap favicon) {
                saveFiles.resetPage();
            }

            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                return handleNav(request != null ? request.getUrl() : null);
            }

            @Override
            @SuppressWarnings("deprecation")
            public boolean shouldOverrideUrlLoading(WebView view, String url) {
                return handleNav(url != null ? Uri.parse(url) : null);
            }

            private boolean handleNav(Uri uri) {
                if (uri == null) {
                    return false;
                }
                String host = uri.getHost();
                if ("127.0.0.1".equals(host) || "localhost".equals(host)
                        || "::1".equals(host) || "[::1]".equals(host)) {
                    return false;
                }
                try {
                    Intent i = new Intent(Intent.ACTION_VIEW, uri);
                    i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                    startActivity(i);
                } catch (Exception ignored) {
                }
                return true;
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                super.onPageFinished(view, url);
                saveFiles.connect(url);
                if (url != null && (url.startsWith(ServerService.getActiveGmBaseUrl())
                        || url.startsWith("http://127.0.0.1:")
                        || url.startsWith("http://localhost:")
                        || url.startsWith("http://[::1]:"))) {
                    view.evaluateJavascript(OVERLAY_PICKER_JS, null);
                }
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
                if (request != null && request.isForMainFrame()) {
                    gmLoaded = false;
                }
            }
        });

        wv.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
                return saveFiles.openChooser(callback, params);
            }

            @Override
            public boolean onJsAlert(WebView view, String url, String message, final JsResult result) {
                AlertDialog dlg = new AlertDialog.Builder(dialogContext())
                        .setTitle("GM 后台提示")
                        .setMessage(message)
                        .setCancelable(false)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.confirm();
                            }
                        })
                        .create();
                showOverlayDialog(dlg, result);
                return true;
            }

            @Override
            public boolean onJsConfirm(WebView view, String url, String message, final JsResult result) {
                AlertDialog dlg = new AlertDialog.Builder(dialogContext())
                        .setTitle("GM 后台确认")
                        .setMessage(message)
                        .setCancelable(false)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.confirm();
                            }
                        })
                        .setNegativeButton("取消", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.cancel();
                            }
                        })
                        .create();
                showOverlayDialog(dlg, result);
                return true;
            }

            @Override
            public boolean onJsPrompt(WebView view, String url, String message, String defaultValue, final JsPromptResult result) {
                Context themed = dialogContext();
                final EditText input = new EditText(themed);
                input.setText(defaultValue != null ? defaultValue : "");
                AlertDialog dlg = new AlertDialog.Builder(themed)
                        .setTitle("GM 后台输入")
                        .setMessage(message)
                        .setView(input)
                        .setCancelable(false)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.confirm(input.getText().toString());
                            }
                        })
                        .setNegativeButton("取消", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.cancel();
                            }
                        })
                        .create();
                showOverlayDialog(dlg, result);
                return true;
            }
        });
        return wv;
    }

    private void setSaveFilePickerVisible(boolean visible) {
        if (panelView != null) {
            panelView.setVisibility(visible ? View.INVISIBLE : View.VISIBLE);
            setPanelFocusable(!visible);
        }
    }

    // Intercepts HTML <select> and <input type="datetime-local"> inside the Service-hosted WebView.
    // Android WebView tries to display native pickers using an Activity window token and silently drops
    // them with BadTokenException inside a Service overlay; bridging to TYPE_APPLICATION_OVERLAY dialogs
    // works above all HTML <dialog> modals and complies with strict CSP (zero injected styles/DOM).
    private static final String OVERLAY_PICKER_JS =
            "(function(){"
            + "if(window.__agfOverlayPickerInstalled)return;"
            + "window.__agfOverlayPickerInstalled=true;"
            + "window.__agfPickerEls={};"
            + "var seq=0,lastOpen=0;"
            + "function getTitle(el,fallback){"
            + "  try{"
            + "    if(el.id){var lb=document.querySelector('label[for=\"'+el.id.replace(/\"/g,'')+'\"]');"
            + "      if(lb){var s=lb.querySelector('span');var t=(s?s.textContent:lb.textContent)||'';if(t.trim())return t.trim();}}"
            + "    var pl=el.closest('label');"
            + "    if(pl){var ps=pl.querySelector('span');var pt=(ps?ps.textContent:pl.textContent)||'';if(pt.trim())return pt.trim();}"
            + "    var a=el.getAttribute('aria-label')||el.getAttribute('title')||'';"
            + "    if(a.trim())return a.trim();"
            + "  }catch(e){}"
            + "  return fallback;"
            + "}"
            + "function openPicker(el,ev){"
            + "  if(!el||el.disabled||el.readOnly||!window.__agfOverlay)return;"
            + "  ev.preventDefault();ev.stopPropagation();"
            + "  try{el.blur();}catch(e){}"
            + "  var now=Date.now();if(now-lastOpen<320)return;lastOpen=now;"
            + "  var tok=++seq;window.__agfPickerEls[tok]=el;"
            + "  if(el.tagName==='SELECT'){"
            + "    var opts=[];"
            + "    for(var i=0;i<el.options.length;i++){"
            + "      var o=el.options[i];"
            + "      var grp=(o.parentElement&&o.parentElement.tagName==='OPTGROUP'&&o.parentElement.label)?('['+o.parentElement.label+'] '):'';"
            + "      opts.push({label:grp+String(o.textContent||o.label||o.value||'').trim(),disabled:!!o.disabled});"
            + "    }"
            + "    window.__agfOverlay.openSelect(tok,getTitle(el,'请选择'),el.selectedIndex,JSON.stringify(opts));"
            + "  }else{"
            + "    window.__agfOverlay.openDateTime(tok,getTitle(el,'选择日期时间'),String(el.value||''));"
            + "  }"
            + "}"
            + "function targetPicker(t){"
            + "  if(!t||!t.closest)return null;"
            + "  var sel=t.closest('select');if(sel)return sel;"
            + "  var dt=t.closest('input[type=\"datetime-local\"]');if(dt)return dt;"
            + "  return null;"
            + "}"
            + "document.addEventListener('mousedown',function(e){var el=targetPicker(e.target);if(el)openPicker(el,e);},true);"
            + "document.addEventListener('click',function(e){var el=targetPicker(e.target);if(el)openPicker(el,e);},true);"
            + "document.addEventListener('keydown',function(e){"
            + "  if(e.key==='Enter'||e.key===' '||e.key==='ArrowDown'){"
            + "    var el=targetPicker(e.target);if(el)openPicker(el,e);"
            + "  }"
            + "},true);"
            + "window.__agfApplySelect=function(tok,idx){"
            + "  var el=window.__agfPickerEls[tok];delete window.__agfPickerEls[tok];"
            + "  if(!el||idx<0||idx>=el.options.length)return;"
            + "  el.selectedIndex=idx;"
            + "  el.dispatchEvent(new Event('input',{bubbles:true}));"
            + "  el.dispatchEvent(new Event('change',{bubbles:true}));"
            + "};"
            + "window.__agfApplyDateTime=function(tok,val){"
            + "  var el=window.__agfPickerEls[tok];delete window.__agfPickerEls[tok];"
            + "  if(!el)return;"
            + "  el.value=val||'';"
            + "  el.dispatchEvent(new Event('input',{bubbles:true}));"
            + "  el.dispatchEvent(new Event('change',{bubbles:true}));"
            + "};"
            + "})();";

    private final class OverlayPickerBridge {
        @JavascriptInterface
        public void openSelect(final int token, final String title, final int selectedIndex, final String optionsJson) {
            mainHandler.post(new Runnable() {
                @Override
                public void run() {
                    showSelectOverlayDialog(token, title, selectedIndex, optionsJson);
                }
            });
        }

        @JavascriptInterface
        public void openDateTime(final int token, final String title, final String currentValue) {
            mainHandler.post(new Runnable() {
                @Override
                public void run() {
                    showDateTimeOverlayDialog(token, title, currentValue);
                }
            });
        }
    }

    private void dismissActivePicker() {
        if (activePickerDialog != null) {
            try {
                if (activePickerDialog.isShowing()) {
                    activePickerDialog.dismiss();
                }
            } catch (Throwable ignored) {
            }
            activePickerDialog = null;
        }
    }

    private void showSelectOverlayDialog(final int token, String title, int selectedIndex, String optionsJson) {
        if (!panelAttached || gmWebView == null) {
            return;
        }
        try {
            JSONArray arr = new JSONArray(optionsJson != null ? optionsJson : "[]");
            int n = arr.length();
            if (n == 0) {
                Toast.makeText(this, "当前下拉框没有可选项", Toast.LENGTH_SHORT).show();
                return;
            }
            final CharSequence[] labels = new CharSequence[n];
            final boolean[] disabled = new boolean[n];
            for (int i = 0; i < n; i++) {
                JSONObject obj = arr.optJSONObject(i);
                String lbl = obj != null ? obj.optString("label", "") : "";
                boolean dis = obj != null && obj.optBoolean("disabled", false);
                disabled[i] = dis;
                labels[i] = dis ? (lbl + " (不可选)") : lbl;
            }
            int checked = (selectedIndex >= 0 && selectedIndex < n) ? selectedIndex : -1;

            dismissActivePicker();
            AlertDialog dlg = new AlertDialog.Builder(dialogContext())
                    .setTitle(title != null && !title.isEmpty() ? title : "请选择")
                    .setSingleChoiceItems(labels, checked, new DialogInterface.OnClickListener() {
                        @Override
                        public void onClick(DialogInterface dialog, int which) {
                            if (which < 0 || which >= disabled.length) {
                                return;
                            }
                            if (disabled[which]) {
                                Toast.makeText(GmOverlayService.this, "该选项不可选", Toast.LENGTH_SHORT).show();
                                return;
                            }
                            dialog.dismiss();
                            if (gmWebView != null) {
                                gmWebView.evaluateJavascript(
                                        "window.__agfApplySelect && window.__agfApplySelect(" + token + "," + which + ");",
                                        null
                                );
                            }
                        }
                    })
                    .setNegativeButton("取消", null)
                    .create();
            activePickerDialog = dlg;
            showOverlayDialog(dlg, null);
        } catch (Throwable t) {
            Toast.makeText(this, "打开选项失败: " + t.getMessage(), Toast.LENGTH_SHORT).show();
        }
    }

    private void showDateTimeOverlayDialog(final int token, String title, String currentValue) {
        if (!panelAttached || gmWebView == null) {
            return;
        }
        dismissActivePicker();
        final Context themed = dialogContext();
        final Calendar cal = parseDateTimeLocal(currentValue);

        LinearLayout box = new LinearLayout(themed);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setPadding(dp(16), dp(10), dp(16), dp(4));

        final EditText input = new EditText(themed);
        input.setSingleLine(true);
        input.setHint("YYYY-MM-DD HH:mm（留空表示不限）");
        input.setText(currentValue != null && !currentValue.trim().isEmpty()
                ? formatDisplayDateTime(cal)
                : "");
        box.addView(input);

        LinearLayout row1 = new LinearLayout(themed);
        row1.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rowLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        rowLp.topMargin = dp(8);
        row1.setLayoutParams(rowLp);

        Button pickDateBtn = makeBarButton("选日期", "#1565C0", "#FFFFFF");
        pickDateBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                Calendar cur = parseDateTimeLocal(input.getText().toString().trim().replace(' ', 'T'));
                DatePickerDialog dpDlg = new DatePickerDialog(
                        themed,
                        new DatePickerDialog.OnDateSetListener() {
                            @Override
                            public void onDateSet(DatePicker view, int y, int m, int d) {
                                Calendar updated = parseDateTimeLocal(input.getText().toString().trim().replace(' ', 'T'));
                                updated.set(Calendar.YEAR, y);
                                updated.set(Calendar.MONTH, m);
                                updated.set(Calendar.DAY_OF_MONTH, d);
                                input.setText(formatDisplayDateTime(updated));
                            }
                        },
                        cur.get(Calendar.YEAR),
                        cur.get(Calendar.MONTH),
                        cur.get(Calendar.DAY_OF_MONTH)
                );
                Window w = dpDlg.getWindow();
                if (w != null) {
                    w.setType(overlayWindowType());
                }
                dpDlg.show();
            }
        });
        row1.addView(pickDateBtn);

        Button pickTimeBtn = makeBarButton("选时间", "#1565C0", "#FFFFFF");
        pickTimeBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                Calendar cur = parseDateTimeLocal(input.getText().toString().trim().replace(' ', 'T'));
                TimePickerDialog tpDlg = new TimePickerDialog(
                        themed,
                        new TimePickerDialog.OnTimeSetListener() {
                            @Override
                            public void onTimeSet(TimePicker view, int h, int min) {
                                Calendar updated = parseDateTimeLocal(input.getText().toString().trim().replace(' ', 'T'));
                                updated.set(Calendar.HOUR_OF_DAY, h);
                                updated.set(Calendar.MINUTE, min);
                                input.setText(formatDisplayDateTime(updated));
                            }
                        },
                        cur.get(Calendar.HOUR_OF_DAY),
                        cur.get(Calendar.MINUTE),
                        true
                );
                Window w = tpDlg.getWindow();
                if (w != null) {
                    w.setType(overlayWindowType());
                }
                tpDlg.show();
            }
        });
        row1.addView(pickTimeBtn);

        Button nowBtn = makeBarButton("现在", "#2E7D32", "#FFFFFF");
        nowBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                input.setText(formatDisplayDateTime(Calendar.getInstance()));
            }
        });
        row1.addView(nowBtn);

        Button plus7Btn = makeBarButton("+7天", "#00897B", "#FFFFFF");
        plus7Btn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                Calendar c = Calendar.getInstance();
                c.add(Calendar.DAY_OF_MONTH, 7);
                input.setText(formatDisplayDateTime(c));
            }
        });
        row1.addView(plus7Btn);

        Button clearBtn = makeBarButton("清空", "#78909C", "#FFFFFF");
        clearBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                input.setText("");
            }
        });
        row1.addView(clearBtn);
        box.addView(row1);

        AlertDialog dlg = new AlertDialog.Builder(themed)
                .setTitle(title != null && !title.isEmpty() ? title : "选择日期时间")
                .setView(box)
                .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                    @Override
                    public void onClick(DialogInterface dialog, int which) {
                        String raw = input.getText().toString().trim();
                        String iso = "";
                        if (!raw.isEmpty()) {
                            Calendar parsed = parseDateTimeLocal(raw.replace(' ', 'T'));
                            iso = formatIsoDateTime(parsed);
                        }
                        if (gmWebView != null) {
                            gmWebView.evaluateJavascript(
                                    "window.__agfApplyDateTime && window.__agfApplyDateTime("
                                            + token + "," + JSONObject.quote(iso) + ");",
                                    null
                            );
                        }
                    }
                })
                .setNegativeButton("取消", null)
                .create();
        activePickerDialog = dlg;
        showOverlayDialog(dlg, null);
    }

    private Calendar parseDateTimeLocal(String raw) {
        Calendar cal = Calendar.getInstance();
        cal.set(Calendar.SECOND, 0);
        cal.set(Calendar.MILLISECOND, 0);
        if (raw == null) {
            return cal;
        }
        String s = raw.trim().replace(' ', 'T');
        if (s.length() >= 16 && s.charAt(4) == '-' && s.charAt(7) == '-' && s.charAt(10) == 'T' && s.charAt(13) == ':') {
            try {
                int y = Integer.parseInt(s.substring(0, 4));
                int mo = Integer.parseInt(s.substring(5, 7));
                int d = Integer.parseInt(s.substring(8, 10));
                int h = Integer.parseInt(s.substring(11, 13));
                int mi = Integer.parseInt(s.substring(14, 16));
                cal.set(y, Math.max(0, mo - 1), d, h, mi, 0);
            } catch (Exception ignored) {
            }
        }
        return cal;
    }

    private String formatDisplayDateTime(Calendar c) {
        return String.format(
                Locale.US, "%04d-%02d-%02d %02d:%02d",
                c.get(Calendar.YEAR),
                c.get(Calendar.MONTH) + 1,
                c.get(Calendar.DAY_OF_MONTH),
                c.get(Calendar.HOUR_OF_DAY),
                c.get(Calendar.MINUTE)
        );
    }

    private String formatIsoDateTime(Calendar c) {
        return String.format(
                Locale.US, "%04d-%02d-%02dT%02d:%02d",
                c.get(Calendar.YEAR),
                c.get(Calendar.MONTH) + 1,
                c.get(Calendar.DAY_OF_MONTH),
                c.get(Calendar.HOUR_OF_DAY),
                c.get(Calendar.MINUTE)
        );
    }

    private Context dialogContext() {
        return new ContextThemeWrapper(this, android.R.style.Theme_Material_Light_Dialog_Alert);
    }

    private void showOverlayDialog(AlertDialog dlg, JsResult fallbackCancel) {
        try {
            Window w = dlg.getWindow();
            if (w != null) {
                w.setType(overlayWindowType());
            }
            dlg.show();
        } catch (Throwable t) {
            if (fallbackCancel != null) {
                fallbackCancel.cancel();
            }
        }
    }

    private Button makeBarButton(String text, String bgHex, String fgHex) {
        Button b = new Button(overlayContext);
        b.setText(text);
        b.setTextColor(Color.parseColor(fgHex));
        b.setTextSize(11f);
        b.setAllCaps(false);
        b.setSingleLine(true);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor(bgHex));
        bg.setCornerRadius(dp(5));
        b.setBackground(bg);
        b.setPadding(dp(7), dp(2), dp(7), dp(2));
        b.setMinWidth(0);
        b.setMinimumWidth(0);
        b.setMinHeight(dp(32));
        b.setMinimumHeight(dp(32));
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        lp.leftMargin = dp(4);
        b.setLayoutParams(lp);
        return b;
    }

    private int dp(int v) {
        return Math.round(v * overlayContext.getResources().getDisplayMetrics().density);
    }
}
