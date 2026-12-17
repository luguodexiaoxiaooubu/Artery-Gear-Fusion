package go.OtakuGames.ArteryGear.server;

import android.Manifest;
import android.app.Activity;
import android.app.ActivityManager;
import android.app.AlertDialog;
import android.app.NotificationManager;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ComponentCallbacks2;
import android.content.ComponentName;
import android.content.Context;
import android.content.DialogInterface;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.provider.Settings;
import android.text.InputType;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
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
import android.widget.CheckBox;
import android.widget.CompoundButton;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.io.File;
import java.io.FileOutputStream;
import java.io.RandomAccessFile;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.atomic.AtomicBoolean;

public class MainActivity extends Activity implements ServerService.StateListener {
    private static final String PREFS_NAME = "agf_server_ui_prefs";
    private static final String KEY_MODE_LAN = "mode_lan";
    private static final String KEY_LAN_HOST = "lan_host";
    private static final String KEY_GM_LAN = "gm_lan";
    private static final String KEY_ACCOUNT_FALLBACK = "account_fallback";
    private static String gmBaseUrl() {
        return ServerService.getActiveGmBaseUrl();
    }

    private static String gmEmbedUrl() {
        return gmBaseUrl() + "/?mobile=1&nativeFiles=1";
    }

    private static String gmHostPortFromBaseUrl(String baseUrl) {
        if (baseUrl == null) {
            return "127.0.0.1:40090";
        }
        return baseUrl.startsWith("http://") ? baseUrl.substring("http://".length()) : baseUrl;
    }

    private static String gmPortFromBaseUrl(String baseUrl) {
        String hp = gmHostPortFromBaseUrl(baseUrl);
        int idx = hp.lastIndexOf(':');
        return (idx >= 0 && idx < hp.length() - 1) ? hp.substring(idx + 1) : "40090";
    }

    private static final String GAME_PACKAGE = "go.OtakuGames.ArteryGear.bilibili";
    private static final int REQ_PERMS = 1001;

    private final Handler mainHandler = new Handler(Looper.getMainLooper());
    private final AtomicBoolean probeInFlight = new AtomicBoolean(false);
    private volatile NetUtils.ProbeStatus lastProbe = null;

    private Button tabControlBtn;
    private Button tabGmBtn;
    private ScrollView controlScroll;
    private LinearLayout gmContainer;
    private LinearLayout gmOfflineBanner;
    private TextView gmUrlTv;
    private WebView gmWebView;
    private GmSaveFiles gmSaveFiles;
    private boolean showingGmTab = false;
    private boolean gmPageLoaded = false;

    private TextView statusBadgeTv;
    private TextView statusDetailTv;
    private TextView cdnInfoTv;
    private TextView keepAliveTv;
    private RadioButton radioLocal;
    private RadioButton radioLan;
    private LinearLayout lanPanel;
    private LinearLayout ipChipsRow;
    private EditText customIpInput;
    private CheckBox cbGmLan;
    private CheckBox cbAccountFallback;
    private Button startStopBtn;
    private Button overlayBtn;
    private Button microDotBtn;
    private Button batteryBtn;
    private Button oemKeepAliveBtn;
    private Button syncHotfixBtn;
    private TextView versionBadgeTv;
    private boolean promptedBatteryOnStart = false;
    private Button autoScrollBtn;
    private TextView logTv;
    private ScrollView logScrollView;
    private String lastRenderedLog = "";
    private long lastRenderedLogSeq = -1L;
    private boolean logAutoScroll = true;
    private boolean uiRefreshPending = false;

    private final Runnable coalescedUiRefresh = new Runnable() {
        @Override
        public void run() {
            uiRefreshPending = false;
            updateUiState();
        }
    };

    private final Runnable periodicRefresh = new Runnable() {
        @Override
        public void run() {
            refreshStatusAsync();
            long delayMs = (ServerService.isRunning() && lastProbe != null && lastProbe.alive) ? 8000L : 1800L;
            mainHandler.postDelayed(this, delayMs);
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        buildUi();
        loadPrefs();
        refreshIpChips();
        refreshCdnStatus();
        refreshKeepAliveStatus();
        updateUiState();
        loadInitialTrafficLogIfEmpty();
    }

    @Override
    protected void onResume() {
        super.onResume();
        ServerService.setStateListener(this);
        refreshIpChips();
        refreshCdnStatus();
        refreshKeepAliveStatus();
        updateUiState();
        refreshStatusAsync();
        mainHandler.removeCallbacks(periodicRefresh);
        mainHandler.postDelayed(periodicRefresh, 1500L);
    }

    @Override
    protected void onPause() {
        super.onPause();
        ServerService.setStateListener(null);
        mainHandler.removeCallbacks(periodicRefresh);
        mainHandler.removeCallbacks(coalescedUiRefresh);
        uiRefreshPending = false;
    }

    @Override
    protected void onStop() {
        super.onStop();
        if (!showingGmTab) {
            releaseGmWebViewIfSafe();
        }
    }

    @Override
    public void onTrimMemory(int level) {
        super.onTrimMemory(level);
        if (level >= ComponentCallbacks2.TRIM_MEMORY_BACKGROUND
                || (level >= ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN && !showingGmTab)) {
            releaseGmWebViewIfSafe();
        }
    }

    @Override
    protected void onDestroy() {
        mainHandler.removeCallbacks(periodicRefresh);
        mainHandler.removeCallbacks(coalescedUiRefresh);
        uiRefreshPending = false;
        forceReleaseGmWebView();
        super.onDestroy();
    }

    @Override
    public void onBackPressed() {
        if (showingGmTab) {
            if (gmWebView != null && gmWebView.canGoBack()) {
                gmWebView.goBack();
                return;
            }
            switchTab(false);
            return;
        }
        super.onBackPressed();
    }

    @Override
    public void onStateChanged() {
        mainHandler.post(new Runnable() {
            @Override
            public void run() {
                if (!uiRefreshPending) {
                    uiRefreshPending = true;
                    mainHandler.postDelayed(coalescedUiRefresh, 220L);
                }
            }
        });
    }

    private void buildUi() {
        LinearLayout outerRoot = new LinearLayout(this);
        outerRoot.setOrientation(LinearLayout.VERTICAL);
        outerRoot.setBackgroundColor(Color.parseColor("#F3F5F8"));

        // Fixed Top Bar with Version Badge & Tab Switcher (控制台 | GM 后台)
        LinearLayout topBar = new LinearLayout(this);
        topBar.setOrientation(LinearLayout.HORIZONTAL);
        topBar.setGravity(Gravity.CENTER_VERTICAL);
        topBar.setBackgroundColor(Color.parseColor("#1565C0"));
        topBar.setPadding(dp(12), dp(8), dp(12), dp(8));

        LinearLayout navTitleBox = new LinearLayout(this);
        navTitleBox.setOrientation(LinearLayout.VERTICAL);
        navTitleBox.setLayoutParams(new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        TextView navTitle = new TextView(this);
        navTitle.setText("AGF 安卓服务端");
        navTitle.setTextSize(15.5f);
        navTitle.setTypeface(Typeface.DEFAULT_BOLD);
        navTitle.setTextColor(Color.WHITE);
        navTitleBox.addView(navTitle);

        String displayVer = resolveDisplayVersion();
        versionBadgeTv = new TextView(this);
        versionBadgeTv.setText(displayVer);
        versionBadgeTv.setTextSize(10.5f);
        versionBadgeTv.setTypeface(Typeface.MONOSPACE);
        versionBadgeTv.setTextColor(Color.parseColor("#E3F2FD"));
        versionBadgeTv.setSingleLine(true);
        navTitleBox.addView(versionBadgeTv);
        topBar.addView(navTitleBox);

        tabControlBtn = makeSmallButton("控制台", "#FFFFFF", "#1565C0");
        tabControlBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                switchTab(false);
            }
        });
        topBar.addView(tabControlBtn);

        tabGmBtn = makeSmallButton("GM 后台", "#1E88E5", "#E3F2FD");
        LinearLayout.LayoutParams tabGmLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        tabGmLp.leftMargin = dp(6);
        tabGmBtn.setLayoutParams(tabGmLp);
        tabGmBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                switchTab(true);
            }
        });
        topBar.addView(tabGmBtn);
        outerRoot.addView(topBar, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        FrameLayout contentFrame = new FrameLayout(this);
        outerRoot.addView(contentFrame, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        controlScroll = new ScrollView(this);
        controlScroll.setBackgroundColor(Color.parseColor("#F3F5F8"));
        controlScroll.setFillViewport(true);
        controlScroll.setDescendantFocusability(ViewGroup.FOCUS_BEFORE_DESCENDANTS);
        contentFrame.addView(controlScroll, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(dp(14), dp(12), dp(14), dp(20));
        root.setFocusable(true);
        root.setFocusableInTouchMode(true);
        controlScroll.addView(root);

        // Top Title Card inside Control Tab
        LinearLayout header = new LinearLayout(this);
        header.setOrientation(LinearLayout.VERTICAL);
        header.setBackground(roundRect("#1565C0", "#1565C0", 12, 0));
        header.setPadding(dp(14), dp(12), dp(14), dp(12));

        TextView titleTv = new TextView(this);
        titleTv.setText("AGF 安卓服务端 · 独立主机版");
        titleTv.setTextSize(16.5f);
        titleTv.setTypeface(Typeface.DEFAULT_BOLD);
        titleTv.setTextColor(Color.WHITE);
        header.addView(titleTv);

        TextView subTv = new TextView(this);
        subTv.setText("进程内 Go 内核 (ARM64 JNI · 零子进程免疫幽灵查杀) · " + displayVer);
        subTv.setTextSize(11.5f);
        subTv.setTextColor(Color.parseColor("#E3F2FD"));
        subTv.setPadding(0, dp(3), 0, 0);
        header.addView(subTv);
        root.addView(header);

        // Status Card
        LinearLayout statusCard = makeCard(root);
        statusBadgeTv = new TextView(this);
        statusBadgeTv.setTextSize(15f);
        statusBadgeTv.setTypeface(Typeface.DEFAULT_BOLD);
        statusCard.addView(statusBadgeTv);

        statusDetailTv = new TextView(this);
        statusDetailTv.setTextSize(12.5f);
        statusDetailTv.setTextColor(Color.parseColor("#455A64"));
        statusDetailTv.setPadding(0, dp(4), 0, 0);
        statusCard.addView(statusDetailTv);

        cdnInfoTv = new TextView(this);
        cdnInfoTv.setTextSize(12f);
        cdnInfoTv.setTextColor(Color.parseColor("#37474F"));
        cdnInfoTv.setPadding(0, dp(6), 0, 0);
        statusCard.addView(cdnInfoTv);

        keepAliveTv = new TextView(this);
        keepAliveTv.setTextSize(12f);
        keepAliveTv.setTextColor(Color.parseColor("#37474F"));
        keepAliveTv.setPadding(0, dp(4), 0, 0);
        statusCard.addView(keepAliveTv);

        // Mode & IP Selector Card
        LinearLayout modeCard = makeCard(root);
        TextView modeTitle = new TextView(this);
        modeTitle.setText("运行模式与联机地址");
        modeTitle.setTextSize(14f);
        modeTitle.setTypeface(Typeface.DEFAULT_BOLD);
        modeTitle.setTextColor(Color.parseColor("#263238"));
        modeCard.addView(modeTitle);

        RadioGroup modeGroup = new RadioGroup(this);
        modeGroup.setOrientation(RadioGroup.VERTICAL);
        modeGroup.setPadding(0, dp(6), 0, 0);

        radioLocal = new RadioButton(this);
        radioLocal.setText("本机单机模式 (127.0.0.1，同一部手机直接游玩)");
        radioLocal.setTextSize(13f);
        radioLocal.setId(View.generateViewId());
        modeGroup.addView(radioLocal);

        radioLan = new RadioButton(this);
        radioLan.setText("热点 / Wi-Fi 联机模式 (允许好友手机连接本机)");
        radioLan.setTextSize(13f);
        radioLan.setId(View.generateViewId());
        modeGroup.addView(radioLan);
        modeCard.addView(modeGroup);

        lanPanel = new LinearLayout(this);
        lanPanel.setOrientation(LinearLayout.VERTICAL);
        lanPanel.setPadding(dp(8), dp(8), dp(8), dp(4));

        LinearLayout ipHeaderRow = new LinearLayout(this);
        ipHeaderRow.setOrientation(LinearLayout.HORIZONTAL);
        ipHeaderRow.setGravity(Gravity.CENTER_VERTICAL);

        TextView ipHint = new TextView(this);
        ipHint.setText("本机局域网 / 热点 IP（点击填入）：");
        ipHint.setTextSize(12f);
        ipHint.setTextColor(Color.parseColor("#546E7A"));
        ipHint.setLayoutParams(new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        ipHeaderRow.addView(ipHint);

        Button refreshIpBtn = makeSmallButton("刷新 IP", "#ECEFF1", "#37474F");
        refreshIpBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                refreshIpChips();
                Toast.makeText(MainActivity.this, "已刷新本机 IP 列表", Toast.LENGTH_SHORT).show();
            }
        });
        ipHeaderRow.addView(refreshIpBtn);
        lanPanel.addView(ipHeaderRow);

        HorizontalScrollView chipsScroll = new HorizontalScrollView(this);
        chipsScroll.setPadding(0, dp(6), 0, dp(6));
        ipChipsRow = new LinearLayout(this);
        ipChipsRow.setOrientation(LinearLayout.HORIZONTAL);
        chipsScroll.addView(ipChipsRow);
        lanPanel.addView(chipsScroll);

        customIpInput = new EditText(this);
        customIpInput.setSingleLine(true);
        customIpInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        customIpInput.setHint("对外广播 IP（例如 192.168.43.1 或 Wi-Fi IP）");
        customIpInput.setTextSize(13.5f);
        customIpInput.setBackground(roundRect("#FAFAFA", "#B0BEC5", 8, 1));
        customIpInput.setPadding(dp(10), dp(8), dp(10), dp(8));
        lanPanel.addView(customIpInput);

        TextView lanNote = new TextView(this);
        lanNote.setText("提示：服务端同时监听 0.0.0.0:40080 与 40007；好友在《无线手机版》输入上方 IP 即可联机，本机游戏仍可用 127.0.0.1 连接。");
        lanNote.setTextSize(11.5f);
        lanNote.setTextColor(Color.parseColor("#607D8B"));
        lanNote.setPadding(0, dp(6), 0, 0);
        lanPanel.addView(lanNote);

        modeCard.addView(lanPanel);

        View optDivider = new View(this);
        optDivider.setBackgroundColor(Color.parseColor("#ECEFF1"));
        LinearLayout.LayoutParams divLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, dp(1));
        divLp.topMargin = dp(8);
        divLp.bottomMargin = dp(6);
        modeCard.addView(optDivider, divLp);

        cbGmLan = new CheckBox(this);
        cbGmLan.setText("允许同局域网访问 GM (:40090，电脑浏览器可边玩边改)");
        cbGmLan.setTextSize(12.5f);
        cbGmLan.setTextColor(Color.parseColor("#37474F"));
        cbGmLan.setOnCheckedChangeListener(new CompoundButton.OnCheckedChangeListener() {
            @Override
            public void onCheckedChanged(CompoundButton buttonView, boolean isChecked) {
                savePrefs();
            }
        });
        modeCard.addView(cbGmLan);

        cbAccountFallback = new CheckBox(this);
        cbAccountFallback.setText("防误报异地登录 (单机/重连账号兜底，推荐开启)");
        cbAccountFallback.setTextSize(12.5f);
        cbAccountFallback.setTextColor(Color.parseColor("#37474F"));
        cbAccountFallback.setChecked(true);
        cbAccountFallback.setOnCheckedChangeListener(new CompoundButton.OnCheckedChangeListener() {
            @Override
            public void onCheckedChanged(CompoundButton buttonView, boolean isChecked) {
                savePrefs();
            }
        });
        modeCard.addView(cbAccountFallback);

        TextView optNote = new TextView(this);
        optNote.setText("提示：修改上方开关后，请重新启动服务端生效。");
        optNote.setTextSize(11f);
        optNote.setTextColor(Color.parseColor("#78909C"));
        optNote.setPadding(dp(4), dp(2), 0, 0);
        modeCard.addView(optNote);

        modeGroup.setOnCheckedChangeListener(new RadioGroup.OnCheckedChangeListener() {
            @Override
            public void onCheckedChanged(RadioGroup group, int checkedId) {
                boolean isLan = (checkedId == radioLan.getId());
                lanPanel.setVisibility(isLan ? View.VISIBLE : View.GONE);
                if (isLan && customIpInput.getText().toString().trim().isEmpty()) {
                    List<NetUtils.IpOption> ips = NetUtils.getLocalIPv4Addresses();
                    if (!ips.isEmpty()) {
                        customIpInput.setText(ips.get(0).ip);
                    }
                }
                savePrefs();
            }
        });

        // Action Buttons Card
        LinearLayout btnCard = makeCard(root);
        startStopBtn = makeMainButton("启动服务端", "#2E7D32");
        startStopBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                onStartStopClicked();
            }
        });
        btnCard.addView(startStopBtn);

        LinearLayout row2 = new LinearLayout(this);
        row2.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams r2Lp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        r2Lp.topMargin = dp(8);
        row2.setLayoutParams(r2Lp);

        Button gmBtn = makeHalfButton("打开 GM 后台", "#0277BD");
        gmBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                openGmBrowser();
            }
        });
        row2.addView(gmBtn, halfLp(0, 4));

        Button gameBtn = makeHalfButton("打开游戏客户端", "#5E35B1");
        gameBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                launchGameApp();
            }
        });
        row2.addView(gameBtn, halfLp(4, 0));
        btnCard.addView(row2);

        LinearLayout rowOverlay = new LinearLayout(this);
        rowOverlay.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams overlayRowLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        overlayRowLp.topMargin = dp(8);
        rowOverlay.setLayoutParams(overlayRowLp);

        overlayBtn = makeHalfButton("GM 悬浮窗 (游戏中操作)", "#00897B");
        overlayBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                toggleGmOverlay();
            }
        });
        rowOverlay.addView(overlayBtn, halfLp(0, 4));

        microDotBtn = makeHalfButton("防杀微点 (零内存保活)", "#00695C");
        microDotBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                toggleMicroDotOverlay();
            }
        });
        rowOverlay.addView(microDotBtn, halfLp(4, 0));
        btnCard.addView(rowOverlay);

        Button permBtn = makeMainButton("申请存储权限 (用于外置 10GB CDN)", "#EF6C00");
        LinearLayout.LayoutParams permLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        permLp.topMargin = dp(8);
        permBtn.setLayoutParams(permLp);
        permBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                requestStorageAndNotifyPermissions();
            }
        });
        btnCard.addView(permBtn);

        batteryBtn = makeMainButton("开启后台保活 (电池无限制 · 防断流)", "#2E7D32");
        LinearLayout.LayoutParams batLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        batLp.topMargin = dp(8);
        batteryBtn.setLayoutParams(batLp);
        batteryBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                requestIgnoreBatteryOptimizations();
            }
        });
        btnCard.addView(batteryBtn);

        oemKeepAliveBtn = makeMainButton("厂商防杀直达 (" + detectOemDisplayName() + " 自启动/后台)", "#1565C0");
        LinearLayout.LayoutParams oemLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        oemLp.topMargin = dp(8);
        oemKeepAliveBtn.setLayoutParams(oemLp);
        oemKeepAliveBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                openOemKeepAliveSettings();
            }
        });
        btnCard.addView(oemKeepAliveBtn);

        syncHotfixBtn = makeMainButton("可选：导出热更脚本到外置目录 (叠层已自动生效)", "#455A64");
        LinearLayout.LayoutParams syncLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        syncLp.topMargin = dp(8);
        syncHotfixBtn.setLayoutParams(syncLp);
        syncHotfixBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                confirmAndSyncHotfix();
            }
        });
        btnCard.addView(syncHotfixBtn);

        // Live Logs Card
        LinearLayout logCard = makeCard(root);
        LinearLayout logHeader = new LinearLayout(this);
        logHeader.setOrientation(LinearLayout.HORIZONTAL);
        logHeader.setGravity(Gravity.CENTER_VERTICAL);

        TextView logTitle = new TextView(this);
        logTitle.setText("实时日志");
        logTitle.setTextSize(14f);
        logTitle.setTypeface(Typeface.DEFAULT_BOLD);
        logTitle.setTextColor(Color.parseColor("#263238"));
        logTitle.setLayoutParams(new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        logHeader.addView(logTitle);

        autoScrollBtn = makeSmallButton("自动滚底:开", "#E8F5E9", "#2E7D32");
        autoScrollBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                logAutoScroll = !logAutoScroll;
                if (logAutoScroll) {
                    autoScrollBtn.setText("自动滚底:开");
                    autoScrollBtn.setTextColor(Color.parseColor("#2E7D32"));
                    autoScrollBtn.setBackground(roundRect("#E8F5E9", "#A5D6A7", 6, 1));
                    scrollLogBoxToBottom();
                } else {
                    autoScrollBtn.setText("自动滚底:关");
                    autoScrollBtn.setTextColor(Color.parseColor("#546E7A"));
                    autoScrollBtn.setBackground(roundRect("#ECEFF1", "#CFD8DC", 6, 1));
                }
            }
        });
        logHeader.addView(autoScrollBtn);

        Button copyLogBtn = makeSmallButton("复制", "#ECEFF1", "#37474F");
        LinearLayout.LayoutParams copyLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        copyLp.leftMargin = dp(6);
        copyLogBtn.setLayoutParams(copyLp);
        copyLogBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
                if (cm != null) {
                    cm.setPrimaryClip(ClipData.newPlainText("AGFServerLogs", logTv.getText().toString()));
                    Toast.makeText(MainActivity.this, "日志已复制到剪贴板", Toast.LENGTH_SHORT).show();
                }
            }
        });
        logHeader.addView(copyLogBtn);

        Button exportDiagBtn = makeSmallButton("导出诊断包", "#E3F2FD", "#1565C0");
        LinearLayout.LayoutParams diagLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        diagLp.leftMargin = dp(6);
        exportDiagBtn.setLayoutParams(diagLp);
        exportDiagBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                exportDiagnosticReport();
            }
        });
        logHeader.addView(exportDiagBtn);

        Button clearLogBtn = makeSmallButton("清空", "#ECEFF1", "#37474F");
        LinearLayout.LayoutParams clp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        clp.leftMargin = dp(6);
        clearLogBtn.setLayoutParams(clp);
        clearLogBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                ServerService.clearLogs();
            }
        });
        logHeader.addView(clearLogBtn);
        logCard.addView(logHeader);

        // Keep inner log scrolling isolated so log updates never move focus or scroll rootScroll.
        logScrollView = new ScrollView(this) {
            @Override
            public void requestChildFocus(View child, View focused) {
                // Intentionally ignore child focus to avoid bubbling scroll to parent rootScroll.
            }

            @Override
            public boolean requestChildRectangleOnScreen(View child, Rect rectangle, boolean immediate) {
                return false;
            }
        };
        LinearLayout.LayoutParams lsvLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, dp(240));
        lsvLp.topMargin = dp(8);
        logScrollView.setLayoutParams(lsvLp);
        logScrollView.setBackground(roundRect("#11171D", "#263238", 8, 1));
        logScrollView.setPadding(dp(8), dp(8), dp(8), dp(8));
        logScrollView.setFocusable(false);
        logScrollView.setFocusableInTouchMode(false);
        logScrollView.setDescendantFocusability(ViewGroup.FOCUS_BLOCK_DESCENDANTS);
        logScrollView.setOnTouchListener(new View.OnTouchListener() {
            @Override
            public boolean onTouch(View v, MotionEvent event) {
                if (v.getParent() != null) {
                    int action = event.getActionMasked();
                    if (action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_MOVE) {
                        v.getParent().requestDisallowInterceptTouchEvent(true);
                    } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                        v.getParent().requestDisallowInterceptTouchEvent(false);
                    }
                }
                return false;
            }
        });

        logTv = new TextView(this) {
            @Override
            public boolean requestRectangleOnScreen(Rect rectangle, boolean immediate) {
                return false;
            }
        };
        logTv.setTypeface(Typeface.MONOSPACE);
        logTv.setTextSize(10.5f);
        logTv.setTextColor(Color.parseColor("#CFD8DC"));
        logTv.setFocusable(false);
        logTv.setFocusableInTouchMode(false);
        logTv.setText("等待启动服务端...\n");
        logScrollView.addView(logTv);
        logCard.addView(logScrollView);

        // Embedded GM WebView Container (Tab 2)
        gmContainer = new LinearLayout(this);
        gmContainer.setOrientation(LinearLayout.VERTICAL);
        gmContainer.setBackgroundColor(Color.parseColor("#F3F5F8"));
        gmContainer.setVisibility(View.GONE);

        LinearLayout gmBar = new LinearLayout(this);
        gmBar.setOrientation(LinearLayout.HORIZONTAL);
        gmBar.setGravity(Gravity.CENTER_VERTICAL);
        gmBar.setBackgroundColor(Color.WHITE);
        gmBar.setPadding(dp(10), dp(6), dp(10), dp(6));

        Button gmBackBtn = makeSmallButton("← 返回", "#ECEFF1", "#37474F");
        gmBackBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                if (gmWebView != null && gmWebView.canGoBack()) {
                    gmWebView.goBack();
                } else {
                    switchTab(false);
                }
            }
        });
        gmBar.addView(gmBackBtn);

        gmUrlTv = new TextView(this);
        gmUrlTv.setText(gmBaseUrl());
        gmUrlTv.setTextSize(11.5f);
        gmUrlTv.setSingleLine(true);
        gmUrlTv.setTextColor(Color.parseColor("#546E7A"));
        gmUrlTv.setPadding(dp(8), 0, dp(8), 0);
        gmUrlTv.setLayoutParams(new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        gmBar.addView(gmUrlTv);

        Button gmReloadBtn = makeSmallButton("刷新", "#E3F2FD", "#1565C0");
        gmReloadBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                loadGmWebView(true);
            }
        });
        gmBar.addView(gmReloadBtn);

        Button gmFloatBtn = makeSmallButton("悬浮窗", "#E0F2F1", "#00695C");
        LinearLayout.LayoutParams floatLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        floatLp.leftMargin = dp(6);
        gmFloatBtn.setLayoutParams(floatLp);
        gmFloatBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                toggleGmOverlay();
            }
        });
        gmBar.addView(gmFloatBtn);

        Button gmExtBtn = makeSmallButton("外部打开", "#ECEFF1", "#37474F");
        LinearLayout.LayoutParams extLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        extLp.leftMargin = dp(6);
        gmExtBtn.setLayoutParams(extLp);
        gmExtBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                openGmExternalBrowser();
            }
        });
        gmBar.addView(gmExtBtn);
        gmContainer.addView(gmBar, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        View gmBarLine = new View(this);
        gmBarLine.setBackgroundColor(Color.parseColor("#CFD8DC"));
        gmContainer.addView(gmBarLine, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, dp(1)));

        gmOfflineBanner = new LinearLayout(this);
        gmOfflineBanner.setOrientation(LinearLayout.VERTICAL);
        gmOfflineBanner.setGravity(Gravity.CENTER);
        gmOfflineBanner.setPadding(dp(24), dp(40), dp(24), dp(24));
        gmOfflineBanner.setVisibility(View.GONE);

        TextView offlineTitle = new TextView(this);
        offlineTitle.setText("服务端尚未运行");
        offlineTitle.setTextSize(16f);
        offlineTitle.setTypeface(Typeface.DEFAULT_BOLD);
        offlineTitle.setTextColor(Color.parseColor("#37474F"));
        gmOfflineBanner.addView(offlineTitle);

        TextView offlineHint = new TextView(this);
        offlineHint.setText("请先返回「控制台」启动服务端，就绪后即可在此直接操作 GM 后台。");
        offlineHint.setTextSize(12.5f);
        offlineHint.setGravity(Gravity.CENTER);
        offlineHint.setTextColor(Color.parseColor("#607D8B"));
        offlineHint.setPadding(0, dp(8), 0, dp(16));
        gmOfflineBanner.addView(offlineHint);

        Button goStartBtn = makeMainButton("返回控制台启动服务端", "#2E7D32");
        goStartBtn.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                switchTab(false);
            }
        });
        gmOfflineBanner.addView(goStartBtn);
        gmContainer.addView(gmOfflineBanner, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        // gmWebView is created lazily when entering the GM tab to save ~100MB RAM when unused.
        contentFrame.addView(gmContainer, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        setContentView(outerRoot);
        switchTab(false);
    }

    private WebView createGmWebView() {
        WebView wv = new WebView(this);
        GmSaveFiles saveFiles = new GmSaveFiles(this, wv, null);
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

        wv.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageStarted(WebView view, String url, Bitmap favicon) {
                saveFiles.resetPage();
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                saveFiles.connect(url);
            }

            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                Uri uri = request != null ? request.getUrl() : null;
                return handleGmNav(uri);
            }

            @Override
            @SuppressWarnings("deprecation")
            public boolean shouldOverrideUrlLoading(WebView view, String url) {
                return handleGmNav(url != null ? Uri.parse(url) : null);
            }

            private boolean handleGmNav(Uri uri) {
                if (uri == null) {
                    return false;
                }
                String host = uri.getHost();
                if ("127.0.0.1".equals(host) || "localhost".equals(host)
                        || "::1".equals(host) || "[::1]".equals(host)) {
                    return false;
                }
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, uri));
                } catch (Exception ignored) {
                }
                return true;
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
                if (request != null && request.isForMainFrame()) {
                    gmPageLoaded = false;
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
                new AlertDialog.Builder(MainActivity.this)
                        .setTitle("GM 后台提示")
                        .setMessage(message)
                        .setCancelable(false)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface dialog, int which) {
                                result.confirm();
                            }
                        })
                        .show();
                return true;
            }

            @Override
            public boolean onJsConfirm(WebView view, String url, String message, final JsResult result) {
                new AlertDialog.Builder(MainActivity.this)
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
                        .show();
                return true;
            }

            @Override
            public boolean onJsPrompt(WebView view, String url, String message, String defaultValue, final JsPromptResult result) {
                final EditText input = new EditText(MainActivity.this);
                input.setText(defaultValue != null ? defaultValue : "");
                new AlertDialog.Builder(MainActivity.this)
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
                        .show();
                return true;
            }
        });
        return wv;
    }

    private void switchTab(boolean showGm) {
        showingGmTab = showGm;
        if (controlScroll != null) {
            controlScroll.setVisibility(showGm ? View.GONE : View.VISIBLE);
        }
        if (gmContainer != null) {
            gmContainer.setVisibility(showGm ? View.VISIBLE : View.GONE);
        }
        if (tabControlBtn != null && tabGmBtn != null) {
            if (showGm) {
                tabControlBtn.setBackground(roundRect("#1E88E5", "#64B5F6", 6, 1));
                tabControlBtn.setTextColor(Color.parseColor("#E3F2FD"));
                tabGmBtn.setBackground(roundRect("#FFFFFF", "#FFFFFF", 6, 1));
                tabGmBtn.setTextColor(Color.parseColor("#1565C0"));
            } else {
                tabControlBtn.setBackground(roundRect("#FFFFFF", "#FFFFFF", 6, 1));
                tabControlBtn.setTextColor(Color.parseColor("#1565C0"));
                tabGmBtn.setBackground(roundRect("#1E88E5", "#64B5F6", 6, 1));
                tabGmBtn.setTextColor(Color.parseColor("#E3F2FD"));
            }
        }
        if (showGm) {
            loadGmWebView(false);
        }
    }

    private void loadGmWebView(boolean forceReload) {
        NetUtils.ProbeStatus probe = lastProbe;
        boolean ready = ServerService.isRunning() || (probe != null && probe.alive);
        String baseUrl = gmBaseUrl();
        String gmErr = ServerService.getActiveGmError();
        if (gmUrlTv != null) {
            if (!gmErr.isEmpty()) {
                gmUrlTv.setText("GM 未就绪: " + gmErr);
            } else if (ServerService.isRunning() && ServerService.isActiveGmLan()
                    && !"127.0.0.1".equals(ServerService.getActiveHost())) {
                gmUrlTv.setText("本机 :" + gmPortFromBaseUrl(baseUrl)
                        + " | LAN http://" + ServerService.getActiveHost() + ":" + gmPortFromBaseUrl(baseUrl));
            } else {
                gmUrlTv.setText(baseUrl);
            }
        }
        if (!ready) {
            if (gmOfflineBanner != null) {
                gmOfflineBanner.setVisibility(View.VISIBLE);
            }
            if (gmWebView != null) {
                gmWebView.setVisibility(View.GONE);
            }
            return;
        }
        if (gmOfflineBanner != null) {
            gmOfflineBanner.setVisibility(View.GONE);
        }
        ensureGmWebView();
        if (gmWebView != null) {
            gmWebView.setVisibility(View.VISIBLE);
            if (!gmPageLoaded || forceReload) {
                gmPageLoaded = true;
                gmWebView.loadUrl(gmEmbedUrl());
            }
        }
    }

    private void ensureGmWebView() {
        if (gmWebView == null && gmContainer != null) {
            gmWebView = createGmWebView();
            gmContainer.addView(gmWebView, new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));
            gmPageLoaded = false;
        }
    }

    private void releaseGmWebViewIfSafe() {
        if (gmSaveFiles != null && gmSaveFiles.isBusy()) {
            return;
        }
        forceReleaseGmWebView();
    }

    private void forceReleaseGmWebView() {
        gmPageLoaded = false;
        if (gmSaveFiles != null) {
            gmSaveFiles.resetPage();
            gmSaveFiles = null;
        }
        if (gmWebView != null) {
            try {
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
    }

    private void onStartStopClicked() {
        if (ServerService.isRunning() || ServerService.isStarting()) {
            gmPageLoaded = false;
            Intent stopIntent = new Intent(this, ServerService.class);
            stopIntent.setAction(ServerService.ACTION_STOP);
            startService(stopIntent);
            return;
        }

        String host = "127.0.0.1";
        if (radioLan.isChecked()) {
            host = customIpInput.getText().toString().trim();
            if (!NetUtils.isValidHostString(host)) {
                Toast.makeText(this, "请先选择或输入有效的局域网/热点 IP", Toast.LENGTH_SHORT).show();
                return;
            }
        }
        boolean gmLan = cbGmLan != null && cbGmLan.isChecked();
        boolean accountFallback = cbAccountFallback == null || cbAccountFallback.isChecked();
        savePrefs();
        ensureNotificationPermissionForAndroid13();

        gmPageLoaded = false;
        Intent startIntent = new Intent(this, ServerService.class);
        startIntent.setAction(ServerService.ACTION_START);
        startIntent.putExtra(ServerService.EXTRA_HOST, host);
        startIntent.putExtra(ServerService.EXTRA_GM_LAN, gmLan);
        startIntent.putExtra(ServerService.EXTRA_ACCOUNT_FALLBACK, accountFallback);
        if (Build.VERSION.SDK_INT >= 26) {
            startForegroundService(startIntent);
        } else {
            startService(startIntent);
        }
        updateUiState();
        mainHandler.removeCallbacks(periodicRefresh);
        mainHandler.postDelayed(periodicRefresh, 1200L);
        if (!isIgnoringBatteryOptimizationsCompat() && !promptedBatteryOnStart) {
            promptedBatteryOnStart = true;
            new AlertDialog.Builder(this)
                    .setTitle("建议开启「电池无限制」防后台断流")
                    .setMessage("检测到本应用目前受系统电池优化限制。\n\n切到游戏下载几 GB 热更时，小米/OPPO/vivo/华为等系统可能会冻结或杀掉后台服务端，导致下载突然停止。\n\n强烈建议点击下方「立即开启」，设为无限制/允许！")
                    .setPositiveButton("立即开启", new DialogInterface.OnClickListener() {
                        @Override
                        public void onClick(DialogInterface dialog, int which) {
                            requestIgnoreBatteryOptimizations();
                        }
                    })
                    .setNegativeButton("稍后再说", null)
                    .show();
        }
    }

    private void openGmBrowser() {
        NetUtils.ProbeStatus probe = lastProbe;
        if (!ServerService.isRunning() && (probe == null || !probe.alive)) {
            Toast.makeText(this, "请先启动服务端，再打开 GM 后台", Toast.LENGTH_SHORT).show();
            return;
        }
        switchTab(true);
    }

    private void openGmExternalBrowser() {
        NetUtils.ProbeStatus probe = lastProbe;
        if (!ServerService.isRunning() && (probe == null || !probe.alive)) {
            Toast.makeText(this, "请先启动服务端，再打开 GM 后台", Toast.LENGTH_SHORT).show();
            return;
        }
        Intent i = new Intent(Intent.ACTION_VIEW, Uri.parse(gmBaseUrl()));
        try {
            startActivity(i);
        } catch (Exception e) {
            Toast.makeText(this, "无法打开浏览器: " + e.getMessage(), Toast.LENGTH_SHORT).show();
        }
    }

    private void toggleGmOverlay() {
        if (GmOverlayService.isGmBallMode()) {
            Intent hideIntent = new Intent(this, GmOverlayService.class);
            hideIntent.setAction(GmOverlayService.ACTION_HIDE);
            startService(hideIntent);
            Toast.makeText(this, "已关闭 GM 悬浮窗", Toast.LENGTH_SHORT).show();
            return;
        }
        if (Build.VERSION.SDK_INT >= 23 && !Settings.canDrawOverlays(this)) {
            Toast.makeText(this, "请开启「显示在其他应用上层」权限后返回再点开启悬浮窗", Toast.LENGTH_LONG).show();
            try {
                Intent permIntent = new Intent(
                        Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                        Uri.parse("package:" + getPackageName())
                );
                startActivity(permIntent);
            } catch (Exception e) {
                Toast.makeText(this, "无法打开悬浮窗权限设置: " + e.getMessage(), Toast.LENGTH_SHORT).show();
            }
            return;
        }
        NetUtils.ProbeStatus probe = lastProbe;
        if (!ServerService.isRunning() && (probe == null || !probe.alive)) {
            Toast.makeText(this, "请先启动服务端，再开启 GM 悬浮窗", Toast.LENGTH_SHORT).show();
            return;
        }
        Intent showIntent = new Intent(this, GmOverlayService.class);
        showIntent.setAction(GmOverlayService.ACTION_SHOW);
        startService(showIntent);
        // Avoid holding two live Chromium WebView renderers simultaneously when floating overlay is active.
        if (!showingGmTab) {
            releaseGmWebViewIfSafe();
        }
        Toast.makeText(this, "GM 悬浮球已开启！切回游戏点击「GM」球即可实时操作", Toast.LENGTH_LONG).show();
    }

    private void toggleMicroDotOverlay() {
        if (GmOverlayService.isMicroDotMode()) {
            Intent hideIntent = new Intent(this, GmOverlayService.class);
            hideIntent.setAction(GmOverlayService.ACTION_HIDE);
            startService(hideIntent);
            Toast.makeText(this, "已关闭防杀微点", Toast.LENGTH_SHORT).show();
            return;
        }
        if (Build.VERSION.SDK_INT >= 23 && !Settings.canDrawOverlays(this)) {
            Toast.makeText(this, "请开启「显示在其他应用上层」权限以启用防杀微点", Toast.LENGTH_LONG).show();
            try {
                Intent permIntent = new Intent(
                        Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                        Uri.parse("package:" + getPackageName())
                );
                startActivity(permIntent);
            } catch (Exception e) {
                Toast.makeText(this, "无法打开悬浮窗权限设置: " + e.getMessage(), Toast.LENGTH_SHORT).show();
            }
            return;
        }
        Intent dotIntent = new Intent(this, GmOverlayService.class);
        dotIntent.setAction(GmOverlayService.ACTION_SHOW_MICRO_DOT);
        startService(dotIntent);
        if (!showingGmTab) {
            releaseGmWebViewIfSafe();
        }
        Toast.makeText(this, "防杀微点已开启（零 WebView 内存）：绿=运行中，黄=恢复中，可拖动贴边，点击回控制台", Toast.LENGTH_LONG).show();
    }

    private String resolveDisplayVersion() {
        String nativeVer = NativeServer.getVersionSafe();
        if (nativeVer != null && !nativeVer.isEmpty() && !"dev".equalsIgnoreCase(nativeVer)) {
            return nativeVer;
        }
        try {
            PackageInfo pi = getPackageManager().getPackageInfo(getPackageName(), 0);
            if (pi != null && pi.versionName != null && !pi.versionName.trim().isEmpty()) {
                return pi.versionName.trim();
            }
        } catch (Throwable ignored) {
        }
        return (nativeVer != null && !nativeVer.isEmpty()) ? nativeVer : "dev";
    }

    private String detectOemFamily() {
        String m = (Build.MANUFACTURER != null ? Build.MANUFACTURER : "").toLowerCase(Locale.US);
        String b = (Build.BRAND != null ? Build.BRAND : "").toLowerCase(Locale.US);
        String combined = m + " " + b;
        if (combined.contains("oppo") || combined.contains("oneplus") || combined.contains("realme")) {
            return "oppo";
        }
        if (combined.contains("xiaomi") || combined.contains("redmi") || combined.contains("poco")) {
            return "xiaomi";
        }
        if (combined.contains("vivo") || combined.contains("iqoo")) {
            return "vivo";
        }
        if (combined.contains("huawei") || combined.contains("honor")) {
            return "huawei";
        }
        if (combined.contains("samsung")) {
            return "samsung";
        }
        return "other";
    }

    private String detectOemDisplayName() {
        String fam = detectOemFamily();
        if ("oppo".equals(fam)) return "OPPO/一加/真我";
        if ("xiaomi".equals(fam)) return "小米/红米";
        if ("vivo".equals(fam)) return "vivo/iQOO";
        if ("huawei".equals(fam)) return "华为/荣耀";
        if ("samsung".equals(fam)) return "三星";
        return "系统应用";
    }

    private void openOemKeepAliveSettings() {
        String fam = detectOemFamily();
        List<ComponentName> targets = new ArrayList<>();
        String guideTip;
        if ("oppo".equals(fam)) {
            targets.add(new ComponentName("com.coloros.safecenter", "com.coloros.safecenter.permission.startup.StartupAppListActivity"));
            targets.add(new ComponentName("com.coloros.safecenter", "com.coloros.safecenter.startupapp.StartupAppListActivity"));
            targets.add(new ComponentName("com.oplus.battery", "com.oplus.powermanager.fuelgaue.PowerUsageModelActivity"));
            targets.add(new ComponentName("com.oppo.safe", "com.oppo.safe.permission.startup.StartupAppListActivity"));
            guideTip = "ColorOS / 一加 / 真我建议：\n1. 应用详情 -> 耗电管理 -> 开启「允许后台运行」与「允许自启动」\n2. 多任务卡片下滑/点击右上角「锁定」本应用\n3. 开启「防杀微点」可进一步提升进程优先级至 PERCEPTIBLE。";
        } else if ("xiaomi".equals(fam)) {
            targets.add(new ComponentName("com.miui.securitycenter", "com.miui.permcenter.autostart.AutoStartManagementActivity"));
            targets.add(new ComponentName("com.miui.powerkeeper", "com.miui.powerkeeper.ui.HiddenAppsConfigActivity"));
            guideTip = "小米 / 红米 (MIUI / HyperOS) 建议：\n1. 省电策略设为「无限制」\n2. 权限管理开启「自启动」\n3. 多任务界面长按本应用卡片点击锁头加锁。";
        } else if ("vivo".equals(fam)) {
            targets.add(new ComponentName("com.vivo.permissionmanager", "com.vivo.permissionmanager.activity.BgStartUpManagerActivity"));
            targets.add(new ComponentName("com.iqoo.secure", "com.iqoo.secure.ui.phoneoptimize.BgStartUpManager"));
            targets.add(new ComponentName("com.iqoo.secure", "com.iqoo.secure.ui.phoneoptimize.AddWhiteListActivity"));
            guideTip = "vivo / iQOO (OriginOS) 建议：\n1. 电池 -> 后台耗电管理 -> 允许「高耗电」\n2. 权限管理开启「自启动」与「关联启动」\n3. 多任务卡片下滑加锁。";
        } else if ("huawei".equals(fam)) {
            targets.add(new ComponentName("com.huawei.systemmanager", "com.huawei.systemmanager.startupmgr.ui.StartupNormalAppListActivity"));
            targets.add(new ComponentName("com.huawei.systemmanager", "com.huawei.systemmanager.appcontrol.activity.StartupAppControlActivity"));
            targets.add(new ComponentName("com.huawei.systemmanager", "com.huawei.systemmanager.optimize.process.ProtectActivity"));
            targets.add(new ComponentName("com.hihonor.systemmanager", "com.hihonor.systemmanager.startupmgr.ui.StartupNormalAppListActivity"));
            guideTip = "华为 / 荣耀 (EMUI / HarmonyOS / MagicOS) 建议：\n1. 应用启动管理 -> 关闭「自动管理」，改为手动开启「允许自启动 / 关联启动 / 后台活动」\n2. 多任务卡片下滑加锁。";
        } else if ("samsung".equals(fam)) {
            targets.add(new ComponentName("com.samsung.android.lool", "com.samsung.android.sm.battery.ui.BatteryActivity"));
            targets.add(new ComponentName("com.samsung.android.sm", "com.samsung.android.sm.ui.battery.BatteryActivity"));
            guideTip = "三星 (One UI) 建议：\n1. 应用信息 -> 电池 -> 选择「不受限制」\n2. 电池与设备维护 -> 后台使用限制 -> 将本应用加入「永不休眠」。";
        } else {
            guideTip = "通用防杀建议：\n1. 应用信息 -> 电池 -> 设为「不受限制」\n2. 允许后台运行 / 自启动\n3. 可开启「防杀微点」保持进程优先级。";
        }

        PackageManager pm = getPackageManager();
        for (ComponentName cn : targets) {
            try {
                Intent i = new Intent();
                i.setComponent(cn);
                i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                if (pm.resolveActivity(i, 0) != null) {
                    startActivity(i);
                    Toast.makeText(this, "已打开 " + detectOemDisplayName() + " 后台保活设置，请允许「AGF 安卓服务端」后台运行/自启动", Toast.LENGTH_LONG).show();
                    return;
                }
            } catch (Throwable ignored) {
            }
        }

        // Safe fallback: open App Details settings + show vendor guide.
        new AlertDialog.Builder(this)
                .setTitle(detectOemDisplayName() + " 后台防杀指南")
                .setMessage(guideTip)
                .setPositiveButton("打开应用详情设置", new DialogInterface.OnClickListener() {
                    @Override
                    public void onClick(DialogInterface dialog, int which) {
                        try {
                            Intent appSettings = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS);
                            appSettings.setData(Uri.parse("package:" + getPackageName()));
                            startActivity(appSettings);
                        } catch (Throwable t) {
                            Toast.makeText(MainActivity.this, "无法打开系统设置: " + t.getMessage(), Toast.LENGTH_SHORT).show();
                        }
                    }
                })
                .setNegativeButton("知道了", null)
                .show();
    }

    private void exportDiagnosticReport() {
        Thread t = new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    final String report = buildDiagnosticReportText();
                    String stamp = new SimpleDateFormat("yyyyMMdd_HHmmss", Locale.US).format(new Date());
                    String fileName = "agf_diag_" + stamp + ".txt";
                    File outDir = null;
                    try {
                        File extBase = getExternalFilesDir(null);
                        if (extBase != null) {
                            outDir = new File(extBase, "diagnostics");
                        }
                    } catch (Throwable ignored) {
                    }
                    if (outDir == null) {
                        outDir = new File(BundleExtractor.getServerRoot(getApplicationContext()), "logs");
                    }
                    if (!outDir.exists()) {
                        outDir.mkdirs();
                    }
                    final File outFile = new File(outDir, fileName);
                    try (FileOutputStream fos = new FileOutputStream(outFile, false)) {
                        fos.write(report.getBytes(StandardCharsets.UTF_8));
                    }
                    final long sizeBytes = outFile.length();
                    mainHandler.post(new Runnable() {
                        @Override
                        public void run() {
                            new AlertDialog.Builder(MainActivity.this)
                                    .setTitle("诊断包已生成")
                                    .setMessage("已写入诊断文件 (" + sizeBytes + " 字节)：\n" + outFile.getAbsolutePath()
                                            + "\n\n包含版本号、机型/系统信息、内存与保活状态及最近 500 行日志。")
                                    .setPositiveButton("分享诊断文本", new DialogInterface.OnClickListener() {
                                        @Override
                                        public void onClick(DialogInterface dialog, int which) {
                                            try {
                                                Intent share = new Intent(Intent.ACTION_SEND);
                                                share.setType("text/plain");
                                                share.putExtra(Intent.EXTRA_SUBJECT, "AGF 安卓服务端诊断包 " + resolveDisplayVersion());
                                                share.putExtra(Intent.EXTRA_TEXT, report);
                                                startActivity(Intent.createChooser(share, "分享 AGF 诊断包"));
                                            } catch (Throwable e) {
                                                Toast.makeText(MainActivity.this, "分享失败: " + e.getMessage(), Toast.LENGTH_SHORT).show();
                                            }
                                        }
                                    })
                                    .setNeutralButton("复制全部", new DialogInterface.OnClickListener() {
                                        @Override
                                        public void onClick(DialogInterface dialog, int which) {
                                            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
                                            if (cm != null) {
                                                cm.setPrimaryClip(ClipData.newPlainText("AGFDiagnosticReport", report));
                                                Toast.makeText(MainActivity.this, "诊断包内容已复制到剪贴板", Toast.LENGTH_SHORT).show();
                                            }
                                        }
                                    })
                                    .setNegativeButton("关闭", null)
                                    .show();
                        }
                    });
                } catch (final Throwable e) {
                    mainHandler.post(new Runnable() {
                        @Override
                        public void run() {
                            Toast.makeText(MainActivity.this, "导出诊断包失败: " + e.getMessage(), Toast.LENGTH_LONG).show();
                        }
                    });
                }
            }
        }, "AGF-DiagExport");
        t.setDaemon(true);
        t.start();
    }

    private String buildDiagnosticReportText() {
        StringBuilder sb = new StringBuilder(32768);
        String nowStr = new SimpleDateFormat("yyyy-MM-dd HH:mm:ss Z", Locale.US).format(new Date());
        String pkgVer = "";
        long pkgCode = 0L;
        try {
            PackageInfo pi = getPackageManager().getPackageInfo(getPackageName(), 0);
            if (pi != null) {
                pkgVer = pi.versionName != null ? pi.versionName : "";
                pkgCode = Build.VERSION.SDK_INT >= 28 ? pi.getLongVersionCode() : pi.versionCode;
            }
        } catch (Throwable ignored) {
        }

        sb.append("================ AGF 安卓服务端诊断包 ================\n");
        sb.append("Time           : ").append(nowStr).append('\n');
        sb.append("App Version    : ").append(pkgVer).append(" (code=").append(pkgCode).append(")\n");
        sb.append("Native Version : ").append(NativeServer.getVersionSafe()).append('\n');
        sb.append("JNI Loaded     : ").append(NativeServer.isLibraryLoaded());
        if (!NativeServer.getLoadError().isEmpty()) {
            sb.append(" (err=").append(NativeServer.getLoadError()).append(')');
        }
        sb.append('\n');
        sb.append("Device         : ").append(Build.MANUFACTURER).append(" / ").append(Build.BRAND)
                .append(" / ").append(Build.MODEL).append(" (").append(Build.DEVICE).append(")\n");
        sb.append("Android        : ").append(Build.VERSION.RELEASE).append(" (SDK ").append(Build.VERSION.SDK_INT).append(")\n");
        sb.append("ABIs           : ").append(Arrays.toString(Build.SUPPORTED_ABIS)).append('\n');

        try {
            ActivityManager am = (ActivityManager) getSystemService(Context.ACTIVITY_SERVICE);
            if (am != null) {
                ActivityManager.MemoryInfo mi = new ActivityManager.MemoryInfo();
                am.getMemoryInfo(mi);
                sb.append("Device RAM     : avail=").append(mi.availMem / (1024L * 1024L))
                        .append("MiB / total=").append(mi.totalMem / (1024L * 1024L))
                        .append("MiB (lowMem=").append(mi.lowMemory).append(")\n");
            }
        } catch (Throwable ignored) {
        }
        Runtime rt = Runtime.getRuntime();
        sb.append("JVM Heap       : used=").append((rt.totalMemory() - rt.freeMemory()) / (1024L * 1024L))
                .append("MiB / max=").append(rt.maxMemory() / (1024L * 1024L)).append("MiB\n");
        sb.append("Go GOMEMLIMIT  : ").append(ServerService.getConfiguredMemLimit()).append(" (GOGC=35 on Android)\n");

        boolean overlayPerm = Build.VERSION.SDK_INT < 23 || Settings.canDrawOverlays(this);
        sb.append("Keep-Alive     : batteryExempt=").append(isIgnoringBatteryOptimizationsCompat())
                .append(", notifyEnabled=").append(areNotificationsEnabledCompat())
                .append(", overlayPerm=").append(overlayPerm)
                .append(", gmOverlay=").append(GmOverlayService.isGmBallMode())
                .append(", microDot=").append(GmOverlayService.isMicroDotMode()).append('\n');
        sb.append("Service State  : running=").append(ServerService.isRunning())
                .append(", starting=").append(ServerService.isStarting())
                .append(", recovering=").append(ServerService.isRecovering())
                .append(", nativeRunning=").append(NativeServer.isRunningSafe())
                .append(", watchdogFails=").append(ServerService.getConsecutiveWatchdogFailures()).append('\n');
        sb.append("Endpoints      : host=").append(ServerService.getActiveHost())
                .append(", http=").append(ServerService.getActiveHttpPort())
                .append(", tcp=").append(ServerService.getActiveTcpPort())
                .append(", gm=").append(ServerService.getActiveGmBaseUrl())
                .append(", gmLan=").append(ServerService.isActiveGmLan()).append('\n');
        if (!ServerService.getActivePortError().isEmpty()) {
            sb.append("Port Error     : ").append(ServerService.getActivePortError()).append('\n');
        }
        if (!ServerService.getActiveGmError().isEmpty()) {
            sb.append("GM Error       : ").append(ServerService.getActiveGmError()).append('\n');
        }
        sb.append("CDN            : external=").append(ServerService.isActiveCdnExternal())
                .append(", ver=").append(ServerService.getActiveCdnVersion())
                .append(", path=").append(ServerService.getActiveCdnPath()).append('\n');

        List<String> lines = ServerService.getLogSnapshot();
        if (lines.size() < 500) {
            List<String> diskTail = readTrafficLogTailLines(500);
            if (diskTail.size() > lines.size()) {
                lines = diskTail;
            }
        }
        int start = Math.max(0, lines.size() - 500);
        sb.append("\n---------------- Recent Logs (").append(lines.size() - start).append(" lines) ----------------\n");
        for (int i = start; i < lines.size(); i++) {
            sb.append(lines.get(i)).append('\n');
        }
        return sb.toString();
    }

    private List<String> readTrafficLogTailLines(int maxLines) {
        List<String> out = new ArrayList<>();
        File traffic = new File(BundleExtractor.getServerRoot(getApplicationContext()), "logs/server_traffic.log");
        if (!traffic.isFile()) {
            return out;
        }
        try (RandomAccessFile raf = new RandomAccessFile(traffic, "r")) {
            long len = raf.length();
            long start = Math.max(0L, len - 131072L);
            raf.seek(start);
            byte[] buf = new byte[(int) (len - start)];
            raf.readFully(buf);
            String txt = new String(buf, StandardCharsets.UTF_8);
            if (start > 0) {
                int nl = txt.indexOf('\n');
                if (nl >= 0) {
                    txt = txt.substring(nl + 1);
                }
            }
            String[] arr = txt.split("\n");
            int s = Math.max(0, arr.length - maxLines);
            for (int i = s; i < arr.length; i++) {
                out.add(arr[i].replace("\r", ""));
            }
        } catch (Throwable ignored) {
        }
        return out;
    }

    private void launchGameApp() {
        Intent launch = getPackageManager().getLaunchIntentForPackage(GAME_PACKAGE);
        if (launch == null) {
            new AlertDialog.Builder(this)
                    .setTitle("未检测到游戏客户端")
                    .setMessage("本机尚未安装《机动战姬：聚变》客户端 (" + GAME_PACKAGE + ")。\n\n请安装《AGF_无线手机版_20261123.apk》，启动后会自动连接本机 127.0.0.1:40080！")
                    .setPositiveButton("知道了", null)
                    .show();
            return;
        }
        launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        startActivity(launch);
    }

    private void requestStorageAndNotifyPermissions() {
        if (Build.VERSION.SDK_INT >= 33) {
            if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQ_PERMS);
            }
        }
        if (Build.VERSION.SDK_INT >= 30) {
            if (!Environment.isExternalStorageManager()) {
                try {
                    Intent intent = new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION);
                    intent.setData(Uri.parse("package:" + getPackageName()));
                    startActivity(intent);
                    Toast.makeText(this, "请开启「允许访问所有文件」以读取 /sdcard/AGFServer/cdn", Toast.LENGTH_LONG).show();
                    return;
                } catch (Exception ignored) {
                    try {
                        startActivity(new Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION));
                        return;
                    } catch (Exception ignored2) {
                    }
                }
            }
        }
        if (Build.VERSION.SDK_INT >= 23) {
            boolean needRead = checkSelfPermission(Manifest.permission.READ_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED;
            boolean needWrite = checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED;
            if (needRead || needWrite) {
                requestPermissions(new String[]{
                        Manifest.permission.READ_EXTERNAL_STORAGE,
                        Manifest.permission.WRITE_EXTERNAL_STORAGE
                }, REQ_PERMS);
                return;
            }
        }
        refreshCdnStatus();
        BundleExtractor.CdnResolution res = BundleExtractor.resolveCdnDir(getApplicationContext());
        if (res.zipCount > 0 || res.externalDir != null) {
            Toast.makeText(this, "存储权限已就绪，叠层 CDN 已识别外置资源！", Toast.LENGTH_LONG).show();
        } else {
            String appExtHint = BundleExtractor.getAppExternalBaseHintPath(getApplicationContext());
            Toast.makeText(this, "存储权限已授予。可将免解压 STORE 底包 (.zip) 放入 /sdcard/AGFServer/"
                    + (appExtHint.isEmpty() ? "" : " 或专属目录 " + appExtHint), Toast.LENGTH_LONG).show();
        }
    }

    private void ensureNotificationPermissionForAndroid13() {
        if (Build.VERSION.SDK_INT >= 33) {
            if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQ_PERMS);
            }
        }
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        refreshCdnStatus();
        refreshKeepAliveStatus();
        updateUiState();
    }

    private boolean isIgnoringBatteryOptimizationsCompat() {
        if (Build.VERSION.SDK_INT < 23) {
            return true;
        }
        try {
            PowerManager pm = (PowerManager) getSystemService(Context.POWER_SERVICE);
            return pm == null || pm.isIgnoringBatteryOptimizations(getPackageName());
        } catch (Throwable ignored) {
            return false;
        }
    }

    private boolean areNotificationsEnabledCompat() {
        if (Build.VERSION.SDK_INT < 24) {
            return true;
        }
        try {
            NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
            return nm == null || nm.areNotificationsEnabled();
        } catch (Throwable ignored) {
            return true;
        }
    }

    private void refreshKeepAliveStatus() {
        if (keepAliveTv == null) {
            return;
        }
        boolean batteryOk = isIgnoringBatteryOptimizationsCompat();
        boolean notifyOk = areNotificationsEnabledCompat();
        if (batteryOk && notifyOk) {
            keepAliveTv.setText("后台保活：电池优化已豁免 · 通知已开启（若国产系统仍杀后台，可多任务加锁并开启「GM 悬浮窗」）");
            keepAliveTv.setTextColor(Color.parseColor("#2E7D32"));
            if (batteryBtn != null) {
                batteryBtn.setText("后台保活已就绪 (电池无限制已开启)");
                batteryBtn.setBackground(roundRect("#546E7A", "#546E7A", 12, 0));
            }
        } else {
            StringBuilder warn = new StringBuilder("后台保活风险：");
            if (!batteryOk) {
                warn.append("未豁免电池优化(切到游戏后可能冻结断流)");
            }
            if (!notifyOk) {
                if (!batteryOk) warn.append(" · ");
                warn.append("未开通知权限(前台保活权重降低)");
            }
            keepAliveTv.setText(warn.toString());
            keepAliveTv.setTextColor(Color.parseColor("#C62828"));
            if (batteryBtn != null) {
                batteryBtn.setText("开启后台保活 (电池无限制 · 防断流)");
                batteryBtn.setBackground(roundRect("#2E7D32", "#2E7D32", 12, 0));
            }
        }
    }

    private void requestIgnoreBatteryOptimizations() {
        if (Build.VERSION.SDK_INT >= 23 && !isIgnoringBatteryOptimizationsCompat()) {
            try {
                Intent intent = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS);
                intent.setData(Uri.parse("package:" + getPackageName()));
                startActivity(intent);
                Toast.makeText(this, "请点击「允许」以防止切到游戏后系统冻结服务端", Toast.LENGTH_LONG).show();
                return;
            } catch (Exception ignored) {
            }
            try {
                startActivity(new Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS));
                Toast.makeText(this, "请在列表中找到「AGF 安卓服务端」设为无限制", Toast.LENGTH_LONG).show();
                return;
            } catch (Exception ignored) {
            }
        }
        if (Build.VERSION.SDK_INT >= 26 && !areNotificationsEnabledCompat()) {
            try {
                Intent intent = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS);
                intent.putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName());
                startActivity(intent);
                Toast.makeText(this, "请开启通知权限，确保前台服务常驻不被清理", Toast.LENGTH_LONG).show();
                return;
            } catch (Exception ignored) {
            }
        }
        Toast.makeText(this, "电池无限制与通知保活已开启！建议同时在多任务界面加锁或开启「GM 悬浮窗」。", Toast.LENGTH_LONG).show();
    }

    private void confirmAndSyncHotfix() {
        final File ext = BundleExtractor.findExternalCdnDir(getApplicationContext());
        if (ext == null) {
            String appExtHint = BundleExtractor.getAppExternalBaseHintPath(getApplicationContext());
            new AlertDialog.Builder(this)
                    .setTitle("未检测到外置 CDN")
                    .setMessage("请授予存储权限后将 10GB CDN 放入：\n/sdcard/AGFServer/cdn/go.OtakuGames.ArteryGear.bilibili\n"
                            + (appExtHint.isEmpty() ? "" : "或免权限专属目录：\n" + appExtHint + "/cdn/go.OtakuGames.ArteryGear.bilibili\n")
                            + "（目录内应包含 files/ag_game/version）")
                    .setPositiveButton("确定", null)
                    .show();
            return;
        }
        new AlertDialog.Builder(this)
                .setTitle("同步最新热更脚本到外置 CDN")
                .setMessage("将把内置最新的 version、files 与热更 Data 脚本写入：\n" + ext.getAbsolutePath() + "\n\n覆盖前会自动备份旧文件到 .hotfix_backup_* 目录。")
                .setPositiveButton("确认同步", new DialogInterface.OnClickListener() {
                    @Override
                    public void onClick(DialogInterface dialog, int which) {
                        syncHotfixBtn.setEnabled(false);
                        Thread t = new Thread(new Runnable() {
                            @Override
                            public void run() {
                                try {
                                    BundleExtractor.ensureExtracted(getApplicationContext(), null);
                                    final String msg = BundleExtractor.syncHotfixToExternalCdn(getApplicationContext(), ext);
                                    mainHandler.post(new Runnable() {
                                        @Override
                                        public void run() {
                                            syncHotfixBtn.setEnabled(true);
                                            ServerService.appendLog("[HOTFIX] " + msg);
                                            refreshCdnStatus();
                                            Toast.makeText(MainActivity.this, msg, Toast.LENGTH_LONG).show();
                                        }
                                    });
                                } catch (final Exception e) {
                                    mainHandler.post(new Runnable() {
                                        @Override
                                        public void run() {
                                            syncHotfixBtn.setEnabled(true);
                                            Toast.makeText(MainActivity.this, "同步失败: " + e.getMessage(), Toast.LENGTH_LONG).show();
                                        }
                                    });
                                }
                            }
                        }, "AGF-SyncHotfix");
                        t.setDaemon(true);
                        t.start();
                    }
                })
                .setNegativeButton("取消", null)
                .show();
    }

    private void refreshIpChips() {
        ipChipsRow.removeAllViews();
        List<NetUtils.IpOption> ips = NetUtils.getLocalIPv4Addresses();
        if (ips.isEmpty()) {
            TextView emptyTv = new TextView(this);
            emptyTv.setText("未检测到活动 Wi-Fi / 热点 IP（请先开启热点或连接 Wi-Fi）");
            emptyTv.setTextSize(12f);
            emptyTv.setTextColor(Color.parseColor("#90A4AE"));
            ipChipsRow.addView(emptyTv);
            return;
        }
        for (final NetUtils.IpOption opt : ips) {
            TextView chip = new TextView(this);
            chip.setText(opt.label);
            chip.setTextSize(12f);
            chip.setTextColor(Color.parseColor("#1565C0"));
            chip.setBackground(roundRect("#E3F2FD", "#90CAF9", 14, 1));
            chip.setPadding(dp(10), dp(6), dp(10), dp(6));
            chip.setClickable(true);
            chip.setFocusable(true);
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
            lp.rightMargin = dp(8);
            chip.setLayoutParams(lp);
            chip.setOnClickListener(new View.OnClickListener() {
                @Override
                public void onClick(View v) {
                    customIpInput.setText(opt.ip);
                    customIpInput.setSelection(opt.ip.length());
                    savePrefs();
                }
            });
            ipChipsRow.addView(chip);
        }
    }

    private void refreshCdnStatus() {
        BundleExtractor.CdnResolution res = BundleExtractor.resolveCdnDir(getApplicationContext());
        File nested = BundleExtractor.findDoubleNestedCdnDir(getApplicationContext());
        String permText;
        if (Build.VERSION.SDK_INT >= 30) {
            permText = Environment.isExternalStorageManager() ? "已授权(全文件)" : "未授全文件权限";
        } else if (Build.VERSION.SDK_INT >= 23) {
            boolean granted = checkSelfPermission(Manifest.permission.READ_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED;
            permText = granted ? "已授权" : "未授权";
        } else {
            permText = "已授权";
        }
        if (res.zipCount > 0 || res.externalDir != null) {
            StringBuilder detail = new StringBuilder();
            detail.append("CDN：叠层已就绪 (内置最新 v").append(res.version.isEmpty() ? "?" : res.version);
            if (res.zipCount > 0) {
                detail.append(" + ").append(res.zipCount).append(" 个 STORE 包 ")
                        .append(String.format(Locale.US, "%.2f", res.zipTotalBytes / (1024.0 * 1024.0 * 1024.0)))
                        .append(" GB");
            }
            if (res.externalDir != null) {
                detail.append(" + 外置目录");
            }
            detail.append("，升级无需手动同步) · 存储权限：").append(permText);
            cdnInfoTv.setText(detail.toString());
            cdnInfoTv.setTextColor(Color.parseColor("#2E7D32"));
            syncHotfixBtn.setVisibility(res.externalDir != null ? View.VISIBLE : View.GONE);
        } else if (nested != null) {
            cdnInfoTv.setText("CDN 警告：检测到多套了一层目录 (" + nested.getAbsolutePath() + ")，请上移一级放到对应的 cdn/ 目录下 · 存储权限：" + permText);
            cdnInfoTv.setTextColor(Color.parseColor("#C62828"));
            syncHotfixBtn.setVisibility(View.GONE);
        } else {
            String appExtHint = BundleExtractor.getAppExternalBaseHintPath(getApplicationContext());
            cdnInfoTv.setText("CDN：未检测到外置资源，启动时使用内置热更骨架 + 6 个 UI 图集；可将 STORE 底包 (.zip) 放入 /sdcard/AGFServer/"
                    + (appExtHint.isEmpty() ? "" : " 或免权限目录 " + appExtHint) + " · 存储权限：" + permText);
            cdnInfoTv.setTextColor(Color.parseColor("#546E7A"));
            syncHotfixBtn.setVisibility(View.GONE);
        }
    }

    private void refreshStatusAsync() {
        if (!probeInFlight.compareAndSet(false, true)) {
            return;
        }
        final int targetPort = (ServerService.isRunning() || ServerService.isStarting())
                ? ServerService.getActiveHttpPort() : 40080;
        Thread t = new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    final NetUtils.ProbeStatus st = NetUtils.probeLocalServer(targetPort, 800);
                    lastProbe = st;
                    mainHandler.post(new Runnable() {
                        @Override
                        public void run() {
                            updateUiState();
                        }
                    });
                } finally {
                    probeInFlight.set(false);
                }
            }
        }, "AGF-UiProbe");
        t.setDaemon(true);
        t.start();
    }

    private void updateUiState() {
        boolean running = ServerService.isRunning();
        boolean starting = ServerService.isStarting();
        boolean recovering = ServerService.isRecovering();
        int httpPort = ServerService.getActiveHttpPort();
        int tcpPort = ServerService.getActiveTcpPort();
        String portErr = ServerService.getActivePortError();
        NetUtils.ProbeStatus probe = lastProbe;

        if (recovering) {
            statusBadgeTv.setText("● 正在自动恢复服务端 (锁定端口)...");
            statusBadgeTv.setTextColor(Color.parseColor("#EF6C00"));
            statusDetailTv.setText("健康探针异常或内核恢复中，正在锁定 :" + httpPort + " / :" + tcpPort + " 重新拉起...");
            startStopBtn.setText("停止服务端");
            startStopBtn.setBackground(roundRect("#C62828", "#C62828", 8, 0));
        } else if (starting) {
            statusBadgeTv.setText("● 正在启动服务端...");
            statusBadgeTv.setTextColor(Color.parseColor("#EF6C00"));
            statusDetailTv.setText("正在校验/解压配表并初始化端口 " + httpPort + " / " + tcpPort + " / GM...");
            startStopBtn.setText("停止服务端");
            startStopBtn.setBackground(roundRect("#C62828", "#C62828", 8, 0));
        } else if (running && probe != null && probe.alive) {
            statusBadgeTv.setText("● 服务端运行中 (已就绪)");
            statusBadgeTv.setTextColor(Color.parseColor("#2E7D32"));
            String cdnMode = ServerService.isActiveCdnExternal() ? "外置 10GB CDN" : "内置骨架+图集";
            String baseUrl = gmBaseUrl();
            String gmErr = ServerService.getActiveGmError();
            String gmPort = gmPortFromBaseUrl(baseUrl);
            String gmMode;
            if (!gmErr.isEmpty()) {
                gmMode = "GM失败(" + gmErr + ")";
            } else if (ServerService.isActiveGmLan()) {
                gmMode = "GM LAN http://" + ServerService.getActiveHost() + ":" + gmPort;
            } else {
                gmMode = "GM " + gmHostPortFromBaseUrl(baseUrl);
            }
            String fallbackNote = (httpPort != 40080) ? " [HTTP已顺延，同机单机需释放40080]" : "";
            statusDetailTv.setText("HTTP :" + httpPort + fallbackNote + " · TCP :" + tcpPort + " · " + gmMode
                    + " | 广播: " + ServerService.getActiveHost()
                    + " | 热更 v" + probe.version + " (" + probe.latencyMs + "ms, " + cdnMode + ")");
            startStopBtn.setText("停止服务端");
            startStopBtn.setBackground(roundRect("#C62828", "#C62828", 8, 0));
            if (showingGmTab && !gmPageLoaded) {
                loadGmWebView(false);
            }
        } else if (running) {
            statusBadgeTv.setText("● 进程已拉起 (加载配表中)");
            statusBadgeTv.setTextColor(Color.parseColor("#1565C0"));
            statusDetailTv.setText("广播地址: " + ServerService.getActiveHost() + ":" + httpPort + " | 等待端口 " + httpPort + " 响应...");
            startStopBtn.setText("停止服务端");
            startStopBtn.setBackground(roundRect("#C62828", "#C62828", 8, 0));
        } else if (!portErr.isEmpty()) {
            String portErrLower = portErr.toLowerCase(Locale.US);
            boolean isPermErr = portErrLower.contains("operation not permitted")
                    || portErrLower.contains("permission denied");
            statusBadgeTv.setText(isPermErr ? "● 端口绑定被系统拒绝" : "● 端口启动失败");
            statusBadgeTv.setTextColor(Color.parseColor("#C62828"));
            statusDetailTv.setText(isPermErr
                    ? (portErr + "（系统拒绝绑定该端口/EPERM，非其他应用占用；请查看或导出诊断日志排查）")
                    : (portErr + "（请检查是否有其他应用长期占用该端口）"));
            startStopBtn.setText("启动服务端");
            startStopBtn.setBackground(roundRect("#2E7D32", "#2E7D32", 8, 0));
        } else if (probe != null && probe.alive) {
            statusBadgeTv.setText("● 检测到本地 " + httpPort + " 端口正在响应");
            statusBadgeTv.setTextColor(Color.parseColor("#2E7D32"));
            statusDetailTv.setText("热更版本 v" + probe.version + " (" + probe.latencyMs + "ms)");
            startStopBtn.setText("启动服务端");
            startStopBtn.setBackground(roundRect("#2E7D32", "#2E7D32", 8, 0));
        } else {
            statusBadgeTv.setText("○ 服务端未运行");
            statusBadgeTv.setTextColor(Color.parseColor("#757575"));
            statusDetailTv.setText("选择「本机单机」或「热点/Wi-Fi 联机」后点击下方启动。");
            startStopBtn.setText("启动服务端");
            startStopBtn.setBackground(roundRect("#2E7D32", "#2E7D32", 8, 0));
        }

        if (overlayBtn != null) {
            if (GmOverlayService.isGmBallMode()) {
                overlayBtn.setText("关闭 GM 悬浮窗");
                overlayBtn.setBackground(roundRect("#546E7A", "#546E7A", 8, 0));
            } else {
                overlayBtn.setText("GM 悬浮窗 (游戏中操作)");
                overlayBtn.setBackground(roundRect("#00897B", "#00897B", 8, 0));
            }
        }
        if (microDotBtn != null) {
            if (GmOverlayService.isMicroDotMode()) {
                microDotBtn.setText("关闭防杀微点 (保活中)");
                microDotBtn.setBackground(roundRect("#546E7A", "#546E7A", 8, 0));
            } else {
                microDotBtn.setText("防杀微点 (零内存保活)");
                microDotBtn.setBackground(roundRect("#00695C", "#00695C", 8, 0));
            }
        }

        long logSeq = ServerService.getLogSeq();
        if (logSeq != lastRenderedLogSeq || lastRenderedLog.isEmpty()) {
            lastRenderedLogSeq = logSeq;
            List<String> lines = ServerService.getLogSnapshot();
            String newLogText;
            if (lines.isEmpty()) {
                newLogText = "等待启动服务端...\n";
            } else {
                StringBuilder sb = new StringBuilder();
                for (String line : lines) {
                    sb.append(line).append('\n');
                }
                newLogText = sb.toString();
            }
            if (!newLogText.equals(lastRenderedLog)) {
                final boolean shouldScrollInner = logAutoScroll && isLogAtBottom();
                lastRenderedLog = newLogText;
                logTv.setText(newLogText);
                if (shouldScrollInner) {
                    logScrollView.post(new Runnable() {
                        @Override
                        public void run() {
                            scrollLogBoxToBottom();
                        }
                    });
                }
            }
        }
    }

    private boolean isLogAtBottom() {
        if (logScrollView == null || logTv == null || logScrollView.getHeight() <= 0) {
            return true;
        }
        int maxScrollY = Math.max(0, logTv.getBottom() + logScrollView.getPaddingBottom() - logScrollView.getHeight());
        return logScrollView.getScrollY() >= maxScrollY - dp(24);
    }

    private void scrollLogBoxToBottom() {
        if (logScrollView == null || logTv == null || logScrollView.getHeight() <= 0) {
            return;
        }
        int targetY = Math.max(0, logTv.getBottom() + logScrollView.getPaddingBottom() - logScrollView.getHeight());
        logScrollView.scrollTo(0, targetY);
    }

    private void loadInitialTrafficLogIfEmpty() {
        if (!ServerService.getLogSnapshot().isEmpty()) {
            return;
        }
        File traffic = new File(BundleExtractor.getServerRoot(getApplicationContext()), "logs/server_traffic.log");
        if (!traffic.isFile()) {
            return;
        }
        try (RandomAccessFile raf = new RandomAccessFile(traffic, "r")) {
            long len = raf.length();
            long start = Math.max(0L, len - 16384L);
            raf.seek(start);
            byte[] buf = new byte[(int) (len - start)];
            raf.readFully(buf);
            String txt = new String(buf, StandardCharsets.UTF_8);
            if (start > 0) {
                int nl = txt.indexOf('\n');
                if (nl >= 0) {
                    txt = txt.substring(nl + 1);
                }
            }
            for (String line : txt.split("\n")) {
                if (!line.isEmpty()) {
                    ServerService.appendLog(line);
                }
            }
        } catch (Exception ignored) {
        }
    }

    private void loadPrefs() {
        SharedPreferences p = getSharedPreferences(PREFS_NAME, MODE_PRIVATE);
        boolean lan = p.getBoolean(KEY_MODE_LAN, false);
        String savedHost = p.getString(KEY_LAN_HOST, "");
        boolean gmLan = p.getBoolean(KEY_GM_LAN, false);
        boolean accountFallback = p.getBoolean(KEY_ACCOUNT_FALLBACK, true);
        if (!savedHost.isEmpty()) {
            customIpInput.setText(savedHost);
        }
        if (lan) {
            radioLan.setChecked(true);
            lanPanel.setVisibility(View.VISIBLE);
        } else {
            radioLocal.setChecked(true);
            lanPanel.setVisibility(View.GONE);
        }
        if (cbGmLan != null) {
            cbGmLan.setChecked(gmLan);
        }
        if (cbAccountFallback != null) {
            cbAccountFallback.setChecked(accountFallback);
        }
    }

    private void savePrefs() {
        getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_MODE_LAN, radioLan.isChecked())
                .putString(KEY_LAN_HOST, customIpInput.getText().toString().trim())
                .putBoolean(KEY_GM_LAN, cbGmLan != null && cbGmLan.isChecked())
                .putBoolean(KEY_ACCOUNT_FALLBACK, cbAccountFallback == null || cbAccountFallback.isChecked())
                .apply();
    }

    private LinearLayout makeCard(LinearLayout parent) {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackground(roundRect("#FFFFFF", "#E0E6ED", 10, 1));
        card.setPadding(dp(14), dp(12), dp(14), dp(12));
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        lp.topMargin = dp(10);
        card.setLayoutParams(lp);
        parent.addView(card);
        return card;
    }

    private Button makeMainButton(String text, String colorHex) {
        Button b = new Button(this);
        b.setText(text);
        b.setTextColor(Color.WHITE);
        b.setTextSize(14f);
        b.setTypeface(Typeface.DEFAULT_BOLD);
        b.setAllCaps(false);
        b.setBackground(roundRect(colorHex, colorHex, 8, 0));
        b.setPadding(dp(12), dp(10), dp(12), dp(10));
        return b;
    }

    private Button makeHalfButton(String text, String colorHex) {
        Button b = new Button(this);
        b.setText(text);
        b.setTextColor(Color.WHITE);
        b.setTextSize(13f);
        b.setTypeface(Typeface.DEFAULT_BOLD);
        b.setAllCaps(false);
        b.setBackground(roundRect(colorHex, colorHex, 8, 0));
        b.setPadding(dp(8), dp(9), dp(8), dp(9));
        return b;
    }

    private Button makeSmallButton(String text, String bgHex, String fgHex) {
        Button b = new Button(this);
        b.setText(text);
        b.setTextColor(Color.parseColor(fgHex));
        b.setTextSize(11.5f);
        b.setAllCaps(false);
        b.setBackground(roundRect(bgHex, "#CFD8DC", 6, 1));
        b.setPadding(dp(10), dp(4), dp(10), dp(4));
        b.setMinHeight(0);
        b.setMinimumHeight(0);
        return b;
    }

    private LinearLayout.LayoutParams halfLp(int leftDp, int rightDp) {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        lp.leftMargin = dp(leftDp);
        lp.rightMargin = dp(rightDp);
        return lp;
    }

    private GradientDrawable roundRect(String fillHex, String strokeHex, int radiusDp, int strokeDp) {
        GradientDrawable gd = new GradientDrawable();
        gd.setColor(Color.parseColor(fillHex));
        gd.setCornerRadius(dp(radiusDp));
        if (strokeDp > 0) {
            gd.setStroke(dp(strokeDp), Color.parseColor(strokeHex));
        }
        return gd;
    }

    private int dp(int v) {
        float d = getResources().getDisplayMetrics().density;
        return Math.round(v * d);
    }
}
