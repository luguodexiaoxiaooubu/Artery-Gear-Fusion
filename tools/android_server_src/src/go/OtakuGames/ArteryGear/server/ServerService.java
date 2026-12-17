package go.OtakuGames.ArteryGear.server;

import android.app.ActivityManager;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.ComponentCallbacks2;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.ServiceInfo;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.IBinder;
import android.os.PowerManager;

import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.CopyOnWriteArraySet;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

public class ServerService extends Service {
    public static final String ACTION_START = "go.OtakuGames.ArteryGear.server.ACTION_START";
    public static final String ACTION_STOP = "go.OtakuGames.ArteryGear.server.ACTION_STOP";
    public static final String EXTRA_HOST = "extra_host";
    public static final String EXTRA_GM_LAN = "extra_gm_lan";
    public static final String EXTRA_ACCOUNT_FALLBACK = "extra_account_fallback";

    private static final String CHANNEL_ID = "agf_server_channel_v2";
    private static final String SERVICE_PREFS = "agf_service_prefs";
    private static final int NOTIFICATION_ID = 40080;
    private static final int MAX_LOG_LINES = 600;
    private static final long WATCHDOG_INITIAL_DELAY_SEC = 25L;
    private static final long WATCHDOG_INTERVAL_SEC = 20L;
    private static final int WATCHDOG_PROBE_TIMEOUT_MS = 2500;
    private static final int WATCHDOG_FAIL_THRESHOLD = 2;
    private static final long TRIM_MEMORY_COOLDOWN_MS = 15000L;

    public interface StateListener {
        void onStateChanged();
    }

    private static final Object STATE_LOCK = new Object();
    private static final ArrayDeque<String> LOG_LINES = new ArrayDeque<>(MAX_LOG_LINES);
    private static final AtomicLong LOG_SEQ = new AtomicLong(0);
    private static final CopyOnWriteArraySet<StateListener> EXTRA_LISTENERS = new CopyOnWriteArraySet<>();
    private static volatile boolean running = false;
    private static volatile boolean starting = false;
    private static volatile boolean recovering = false;
    private static volatile String activeHost = "127.0.0.1";
    private static volatile boolean activeGmLan = false;
    private static volatile boolean activeAccountFallback = true;
    private static volatile String activeCdnPath = "";
    private static volatile boolean activeCdnExternal = false;
    private static volatile String activeCdnVersion = "";
    private static volatile String activeGmBaseUrl = "http://127.0.0.1:40090";
    private static volatile String activeGmError = "";
    private static volatile int activeHttpPort = 40080;
    private static volatile int activeTcpPort = 40007;
    private static volatile String activePortError = "";
    private static volatile String configuredMemLimit = "192MiB";
    private static final AtomicInteger CONSECUTIVE_WATCHDOG_FAILS = new AtomicInteger(0);
    private static volatile StateListener primaryListener;

    private final Object procLock = new Object();
    private final AtomicLong lifecycleGen = new AtomicLong(0);
    private final AtomicLong lastTrimMemoryMs = new AtomicLong(0);
    private final ExecutorService lifecycleExecutor = Executors.newSingleThreadExecutor(new ThreadFactory() {
        @Override
        public Thread newThread(Runnable r) {
            Thread t = new Thread(r, "AGF-Lifecycle");
            t.setDaemon(true);
            return t;
        }
    });
    private final ExecutorService trimExecutor = Executors.newSingleThreadExecutor(new ThreadFactory() {
        @Override
        public Thread newThread(Runnable r) {
            Thread t = new Thread(r, "AGF-MemTrim");
            t.setDaemon(true);
            return t;
        }
    });
    private final ScheduledExecutorService watchdogExecutor = Executors.newSingleThreadScheduledExecutor(new ThreadFactory() {
        @Override
        public Thread newThread(Runnable r) {
            Thread t = new Thread(r, "AGF-Watchdog");
            t.setDaemon(true);
            return t;
        }
    });

    private Thread workerThread;
    private ScheduledFuture<?> watchdogTask;
    private volatile boolean stopRequested = false;
    private volatile boolean watchdogRecoveryRequested = false;
    private PowerManager.WakeLock wakeLock;
    private WifiManager.WifiLock wifiLock;

    public static long getLogSeq() {
        return LOG_SEQ.get();
    }

    public static void setStateListener(StateListener l) {
        primaryListener = l;
    }

    public static void addStateListener(StateListener l) {
        if (l != null) {
            EXTRA_LISTENERS.add(l);
        }
    }

    public static void removeStateListener(StateListener l) {
        if (l != null) {
            EXTRA_LISTENERS.remove(l);
        }
    }

    public static boolean isRunning() {
        return running;
    }

    public static boolean isStarting() {
        return starting;
    }

    public static boolean isRecovering() {
        return recovering;
    }

    public static int getConsecutiveWatchdogFailures() {
        return CONSECUTIVE_WATCHDOG_FAILS.get();
    }

    public static String getConfiguredMemLimit() {
        String s = configuredMemLimit;
        return (s != null && !s.isEmpty()) ? s : "192MiB";
    }

    public static String getKernelVersion() {
        return NativeServer.getVersionSafe();
    }

    public static String getActiveHost() {
        return activeHost;
    }

    public static boolean isActiveGmLan() {
        return activeGmLan;
    }

    public static boolean isActiveAccountFallback() {
        return activeAccountFallback;
    }

    public static String getActiveCdnPath() {
        return activeCdnPath;
    }

    public static boolean isActiveCdnExternal() {
        return activeCdnExternal;
    }

    public static String getActiveCdnVersion() {
        return activeCdnVersion;
    }

    public static String getActiveGmBaseUrl() {
        String u = activeGmBaseUrl;
        return (u == null || u.isEmpty()) ? "http://127.0.0.1:40090" : u;
    }

    public static String getActiveGmError() {
        String e = activeGmError;
        return e != null ? e : "";
    }

    public static int getActiveHttpPort() {
        int p = activeHttpPort;
        return (p > 0 && p <= 65535) ? p : 40080;
    }

    public static int getActiveTcpPort() {
        int p = activeTcpPort;
        return (p > 0 && p <= 65535) ? p : 40007;
    }

    public static String getActivePortError() {
        String e = activePortError;
        return e != null ? e : "";
    }

    private static int extractTrailingPort(String token) {
        if (token == null || token.isEmpty()) {
            return -1;
        }
        String t = token.trim();
        int sp = t.indexOf(' ');
        if (sp > 0) {
            t = t.substring(0, sp).trim();
        }
        int colon = t.lastIndexOf(':');
        if (colon < 0 || colon >= t.length() - 1) {
            return -1;
        }
        try {
            int p = Integer.parseInt(t.substring(colon + 1).trim());
            return (p > 0 && p <= 65535) ? p : -1;
        } catch (NumberFormatException ignored) {
            return -1;
        }
    }

    private void updateServerStateFromLogLine(String line) {
        if (line == null) {
            return;
        }
        final String httpMarker = "[HTTP] Gateway listening on ";
        int hIdx = line.indexOf(httpMarker);
        if (hIdx >= 0) {
            int port = extractTrailingPort(line.substring(hIdx + httpMarker.length()));
            if (port > 0) {
                activeHttpPort = port;
                activePortError = "";
                recovering = false;
                updateNotification("运行中 (JNI) · " + activeHost + ":" + port + (activeCdnExternal ? " (叠层CDN)" : " (内置骨架)"));
                notifyListener();
            }
            return;
        }
        final String tcpMarker = "[TCP] Socket Server listening on ";
        int tIdx = line.indexOf(tcpMarker);
        if (tIdx >= 0) {
            int port = extractTrailingPort(line.substring(tIdx + tcpMarker.length()));
            if (port > 0) {
                activeTcpPort = port;
                notifyListener();
            }
            return;
        }
        final String portErrMarker = "[PORT_ERROR]";
        int pErrIdx = line.indexOf(portErrMarker);
        if (pErrIdx >= 0) {
            activePortError = line.substring(pErrIdx + portErrMarker.length()).trim();
            notifyListener();
            return;
        }
        final String listenMarker = "[GM] Web console listening on http://";
        int idx = line.indexOf(listenMarker);
        if (idx >= 0) {
            String hostPort = line.substring(idx + listenMarker.length()).trim();
            int sp = hostPort.indexOf(' ');
            if (sp > 0) {
                hostPort = hostPort.substring(0, sp);
            }
            String normalized = normalizeLocalGmHostPort(hostPort);
            if (!normalized.isEmpty()) {
                activeGmBaseUrl = "http://" + normalized;
                activeGmError = "";
                notifyListener();
            }
            return;
        }
        final String errMarker = "[GM] GM listen ";
        int eidx = line.indexOf(errMarker);
        if (eidx >= 0) {
            activeGmError = line.substring(eidx + "[GM] ".length()).trim();
            notifyListener();
            return;
        }
        final String initErrMarker = "[GM] initialization failed: ";
        int iidx = line.indexOf(initErrMarker);
        if (iidx >= 0) {
            activeGmError = line.substring(iidx + "[GM] ".length()).trim();
            notifyListener();
        }
    }

    private static String normalizeLocalGmHostPort(String hostPort) {
        if (hostPort == null || hostPort.isEmpty()) {
            return "";
        }
        int lastColon = hostPort.lastIndexOf(':');
        if (lastColon < 0 || lastColon == hostPort.length() - 1) {
            return hostPort;
        }
        String host = hostPort.substring(0, lastColon).trim();
        String port = hostPort.substring(lastColon + 1).trim();
        if (host.isEmpty() || "0.0.0.0".equals(host) || "[::]".equals(host) || "::".equals(host)) {
            return "127.0.0.1:" + port;
        }
        if ("::1".equals(host) || "[::1]".equals(host)) {
            return "[::1]:" + port;
        }
        return host + ":" + port;
    }

    public static List<String> getLogSnapshot() {
        synchronized (STATE_LOCK) {
            return new ArrayList<>(LOG_LINES);
        }
    }

    public static void clearLogs() {
        synchronized (STATE_LOCK) {
            LOG_LINES.clear();
            LOG_SEQ.incrementAndGet();
        }
        notifyListener();
    }

    public static void appendLog(String line) {
        if (line == null) {
            return;
        }
        String trimmed = line.replace("\r", "");
        synchronized (STATE_LOCK) {
            if (LOG_LINES.size() >= MAX_LOG_LINES) {
                LOG_LINES.removeFirst();
            }
            LOG_LINES.addLast(trimmed);
            LOG_SEQ.incrementAndGet();
        }
        notifyListener();
    }

    private static void appendUiLog(String msg) {
        String ts = new SimpleDateFormat("HH:mm:ss", Locale.US).format(new Date());
        appendLog("[" + ts + "] " + msg);
    }

    static void notifyListener() {
        StateListener l = primaryListener;
        if (l != null) {
            try {
                l.onStateChanged();
            } catch (Throwable ignored) {
            }
        }
        for (StateListener extra : EXTRA_LISTENERS) {
            try {
                extra.onStateChanged();
            } catch (Throwable ignored) {
            }
        }
    }

    @Override
    public void onCreate() {
        super.onCreate();
        ensureNotificationChannel();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : ACTION_START;
        if (ACTION_STOP.equals(action)) {
            saveServiceRestartState(false, activeHost, activeGmLan, activeAccountFallback);
            appendUiLog("[SERVICE] 收到停止服务端指令，正在优雅保存存档...");
            stopServerAsync(true);
            return START_NOT_STICKY;
        }

        String host;
        boolean gmLan;
        boolean accountFallback;
        SharedPreferences prefs = getSharedPreferences(SERVICE_PREFS, MODE_PRIVATE);
        if (intent == null) {
            if (!prefs.getBoolean("auto_restart", false)) {
                stopSelf();
                return START_NOT_STICKY;
            }
            host = prefs.getString("host", "127.0.0.1");
            gmLan = prefs.getBoolean("gm_lan", false);
            accountFallback = prefs.getBoolean("account_fallback", true);
            appendUiLog("[WATCHDOG] 检测到系统重启服务，正在自动恢复 AGF 服务端 (" + host + ")...");
        } else {
            host = intent.getStringExtra(EXTRA_HOST);
            if (host == null || !NetUtils.isValidHostString(host)) {
                host = "127.0.0.1";
            } else {
                host = host.trim();
            }
            gmLan = intent.getBooleanExtra(EXTRA_GM_LAN, false);
            accountFallback = intent.getBooleanExtra(EXTRA_ACCOUNT_FALLBACK, true);
            saveServiceRestartState(true, host, gmLan, accountFallback);
        }

        startForegroundCompat(buildNotification("正在启动 AGF 服务端 (" + host + ")..."));
        startServerAsync(host, gmLan, accountFallback);
        return START_STICKY;
    }

    @Override
    public void onTaskRemoved(Intent rootIntent) {
        super.onTaskRemoved(rootIntent);
        if (running && !stopRequested) {
            appendUiLog("[KEEPALIVE] 控制台界面已从多任务移除，进程内 JNI 服务端继续常驻运行");
            updateNotification("后台持续运行中 (JNI) · " + activeHost + ":" + getActiveHttpPort());
        }
    }

    @Override
    public void onTrimMemory(int level) {
        super.onTrimMemory(level);
        if (level >= ComponentCallbacks2.TRIM_MEMORY_RUNNING_MODERATE
                || level >= ComponentCallbacks2.TRIM_MEMORY_BACKGROUND) {
            triggerNativeTrimMemoryAsync("onTrimMemory(level=" + level + ")");
        }
    }

    @Override
    public void onLowMemory() {
        super.onLowMemory();
        triggerNativeTrimMemoryAsync("onLowMemory");
    }

    private void triggerNativeTrimMemoryAsync(final String reason) {
        if (!NativeServer.isLibraryLoaded()) {
            return;
        }
        long now = System.currentTimeMillis();
        long prev = lastTrimMemoryMs.get();
        if (now - prev < TRIM_MEMORY_COOLDOWN_MS) {
            return;
        }
        if (!lastTrimMemoryMs.compareAndSet(prev, now)) {
            return;
        }
        try {
            trimExecutor.execute(new Runnable() {
                @Override
                public void run() {
                    NativeServer.trimMemorySafe();
                    appendUiLog("[MEM] " + reason + " -> 已触发 Go GC + FreeOSMemory 主动归还内存");
                }
            });
        } catch (Throwable ignored) {
        }
    }

    private void saveServiceRestartState(boolean autoRestart, String host, boolean gmLan, boolean accountFallback) {
        try {
            getSharedPreferences(SERVICE_PREFS, MODE_PRIVATE)
                    .edit()
                    .putBoolean("auto_restart", autoRestart)
                    .putString("host", host != null ? host : "127.0.0.1")
                    .putBoolean("gm_lan", gmLan)
                    .putBoolean("account_fallback", accountFallback)
                    .apply();
        } catch (Throwable ignored) {
        }
    }

    private void startForegroundCompat(Notification notification) {
        if (Build.VERSION.SDK_INT >= 29) {
            try {
                startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
                return;
            } catch (Throwable ignored) {
            }
        }
        startForeground(NOTIFICATION_ID, notification);
    }

    @Override
    public void onDestroy() {
        lifecycleGen.incrementAndGet();
        stopHealthWatchdog();
        boolean hadStopRequested;
        synchronized (procLock) {
            hadStopRequested = stopRequested;
            stopRequested = true;
            if (workerThread != null && workerThread.isAlive()) {
                workerThread.interrupt();
            }
        }
        lifecycleExecutor.shutdown();
        if (hadStopRequested) {
            try {
                lifecycleExecutor.awaitTermination(3200, TimeUnit.MILLISECONDS);
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
            }
        }
        stopNativeServerSync(hadStopRequested ? 600L : 3500L);
        lifecycleExecutor.shutdownNow();
        trimExecutor.shutdownNow();
        watchdogExecutor.shutdownNow();
        releaseWakeLock();
        running = false;
        starting = false;
        recovering = false;
        notifyListener();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    private void startServerAsync(final String selectedHost, final boolean gmLan, final boolean accountFallback) {
        final long gen = lifecycleGen.incrementAndGet();
        stopHealthWatchdog();
        synchronized (procLock) {
            stopRequested = true;
            watchdogRecoveryRequested = false;
            if (workerThread != null && workerThread.isAlive()) {
                workerThread.interrupt();
            }
            starting = true;
            running = false;
            recovering = false;
            activeHost = selectedHost;
            activeGmLan = gmLan;
            activeAccountFallback = accountFallback;
            activeGmBaseUrl = "http://127.0.0.1:40090";
            activeGmError = "";
            activeHttpPort = 40080;
            activeTcpPort = 40007;
            activePortError = "";
        }
        CONSECUTIVE_WATCHDOG_FAILS.set(0);
        acquireWakeLock();
        notifyListener();

        lifecycleExecutor.execute(new Runnable() {
            @Override
            public void run() {
                stopNativeServerSync(5000L);
                Thread prevWorker;
                synchronized (procLock) {
                    prevWorker = workerThread;
                }
                if (prevWorker != null && prevWorker.isAlive()) {
                    try {
                        prevWorker.join(2500);
                    } catch (InterruptedException ignored) {
                        Thread.currentThread().interrupt();
                    }
                }
                synchronized (procLock) {
                    if (lifecycleGen.get() != gen) {
                        return;
                    }
                    stopRequested = false;
                    workerThread = new Thread(new Runnable() {
                        @Override
                        public void run() {
                            runServerLoop(selectedHost, gmLan, accountFallback, gen);
                        }
                    }, "AGF-ServerJNI");
                    workerThread.start();
                }
            }
        });
    }

    private void stopServerAsync(final boolean stopServiceAfter) {
        final long gen = lifecycleGen.incrementAndGet();
        stopHealthWatchdog();
        synchronized (procLock) {
            stopRequested = true;
            watchdogRecoveryRequested = false;
            if (workerThread != null && workerThread.isAlive()) {
                workerThread.interrupt();
            }
        }
        lifecycleExecutor.execute(new Runnable() {
            @Override
            public void run() {
                stopNativeServerSync(6500L);
                Thread prevWorker;
                synchronized (procLock) {
                    prevWorker = workerThread;
                }
                if (prevWorker != null && prevWorker.isAlive()) {
                    try {
                        prevWorker.join(2000);
                    } catch (InterruptedException ignored) {
                        Thread.currentThread().interrupt();
                    }
                }
                if (lifecycleGen.get() != gen) {
                    return;
                }
                releaseWakeLock();
                synchronized (procLock) {
                    if (lifecycleGen.get() != gen) {
                        return;
                    }
                    running = false;
                    starting = false;
                    recovering = false;
                    activeGmBaseUrl = "http://127.0.0.1:40090";
                    activeGmError = "";
                    activeHttpPort = 40080;
                    activeTcpPort = 40007;
                    activePortError = "";
                }
                CONSECUTIVE_WATCHDOG_FAILS.set(0);
                notifyListener();
                if (stopServiceAfter && lifecycleGen.get() == gen) {
                    if (Build.VERSION.SDK_INT >= 24) {
                        stopForeground(STOP_FOREGROUND_REMOVE);
                    } else {
                        stopForeground(true);
                    }
                    stopSelf();
                }
            }
        });
    }

    private void startHealthWatchdog(final long runGen, final String selectedHost) {
        stopHealthWatchdog();
        CONSECUTIVE_WATCHDOG_FAILS.set(0);
        try {
            watchdogTask = watchdogExecutor.scheduleWithFixedDelay(new Runnable() {
                @Override
                public void run() {
                    if (stopRequested || lifecycleGen.get() != runGen || !running) {
                        return;
                    }
                    int port = getActiveHttpPort();
                    NetUtils.ProbeStatus st = NetUtils.probeLocalServer(port, WATCHDOG_PROBE_TIMEOUT_MS);
                    if (stopRequested || lifecycleGen.get() != runGen) {
                        return;
                    }
                    if (st.alive) {
                        int prevFails = CONSECUTIVE_WATCHDOG_FAILS.getAndSet(0);
                        if (prevFails > 0 || recovering) {
                            recovering = false;
                            appendUiLog("[WATCHDOG] 健康探针恢复正常 (127.0.0.1:" + port + ", " + st.latencyMs + "ms)");
                            updateNotification("运行中 (JNI) · " + selectedHost + ":" + port
                                    + (activeCdnExternal ? " (叠层CDN)" : " (内置骨架)"));
                            notifyListener();
                        }
                        return;
                    }
                    int fails = CONSECUTIVE_WATCHDOG_FAILS.incrementAndGet();
                    recovering = true;
                    notifyListener();
                    if (fails < WATCHDOG_FAIL_THRESHOLD) {
                        appendUiLog("[WATCHDOG] 健康探针第 " + fails + " 次失败 (127.0.0.1:" + port + " · "
                                + st.error + ")，20 秒后复检...");
                        updateNotification("探针异常，正在复检 · " + selectedHost + ":" + port);
                        return;
                    }
                    appendUiLog("[WATCHDOG] 连续 " + fails + " 次健康探针失败 (127.0.0.1:" + port
                            + ")，触发进程内内核自动恢复（锁定端口 :40080/:40007）...");
                    updateNotification("正在自动恢复服务端 · " + selectedHost + ":40080");
                    watchdogRecoveryRequested = true;
                    CONSECUTIVE_WATCHDOG_FAILS.set(0);
                    NativeServer.stopSafe(4500L);
                }
            }, WATCHDOG_INITIAL_DELAY_SEC, WATCHDOG_INTERVAL_SEC, TimeUnit.SECONDS);
        } catch (Throwable ignored) {
        }
    }

    private void stopHealthWatchdog() {
        ScheduledFuture<?> f = watchdogTask;
        watchdogTask = null;
        if (f != null) {
            f.cancel(false);
        }
    }

    private void runServerLoop(String selectedHost, boolean gmLan, boolean accountFallback, long runGen) {
        try {
            if (!NativeServer.isLibraryLoaded()) {
                throw new IOException("无法加载进程内 Go 内核 (libagfserver.so): " + NativeServer.getLoadError());
            }

            BundleExtractor.ensureExtracted(getApplicationContext(), new BundleExtractor.LogSink() {
                @Override
                public void log(String line) {
                    appendUiLog(line);
                }
            });

            BundleExtractor.CdnResolution cdn = BundleExtractor.resolveCdnDir(getApplicationContext());
            activeCdnPath = cdn.stubDir.getAbsolutePath();
            activeCdnExternal = cdn.isExternal;
            activeCdnVersion = cdn.version;

            StringBuilder fallbackList = new StringBuilder();
            if (cdn.externalDir != null) {
                fallbackList.append(cdn.externalDir.getAbsolutePath());
            }
            StringBuilder archiveList = new StringBuilder();
            if (cdn.archiveDirs != null) {
                for (File ad : cdn.archiveDirs) {
                    if (archiveList.length() > 0) {
                        archiveList.append(File.pathSeparator);
                    }
                    archiveList.append(ad.getAbsolutePath());
                }
            }

            if (cdn.zipCount > 0 || cdn.externalDir != null) {
                appendUiLog("[CDN] 叠层热更已启用：上层内置骨架 (" + activeCdnPath + ", v"
                        + (cdn.version.isEmpty() ? "未知" : cdn.version) + ")"
                        + (cdn.zipCount > 0 ? " + 外置 STORE 包 (" + cdn.zipCount + " 个 / "
                        + String.format(Locale.US, "%.2f", cdn.zipTotalBytes / (1024.0 * 1024.0 * 1024.0)) + " GB)" : "")
                        + (cdn.externalDir != null ? " + 外置目录 (" + cdn.externalDir.getAbsolutePath() + ")" : ""));
            } else {
                appendUiLog("[CDN] 未检测到外置 CDN/STORE 包，使用内置热更骨架+UI图集: "
                        + activeCdnPath + " (版本=" + (cdn.version.isEmpty() ? "未知" : cdn.version) + ")");
                File nested = BundleExtractor.findDoubleNestedCdnDir(getApplicationContext());
                if (nested != null) {
                    appendUiLog("[CDN] 警告：检测到多套了一层目录 (" + nested.getAbsolutePath()
                            + ")！请把 go.OtakuGames.ArteryGear.bilibili 上移到 /sdcard/AGFServer/cdn/ 下！");
                }
            }

            File serverRoot = BundleExtractor.getServerRoot(getApplicationContext());
            File dataDir = new File(serverRoot, "data");
            File configDir = new File(dataDir, "config");
            File logDir = new File(serverRoot, "logs");
            File tmpDir = new File(serverRoot, "tmp");
            dataDir.mkdirs();
            logDir.mkdirs();
            tmpDir.mkdirs();

            String memLimit = computeAndroidGoMemLimit();
            configuredMemLimit = memLimit;
            String gmBindAddr = gmLan ? ":40090" : "127.0.0.1:40090";

            // Clean up any stray child libagfserver.so process left over from a legacy non-JNI APK version.
            cleanupLegacyOrphanProcesses(getApplicationInfo().nativeLibraryDir + "/libagfserver.so");

            String kernelVer = NativeServer.getVersionSafe();
            appendUiLog("[JNI] 启动进程内 Go 内核 (零子进程 · " + (kernelVer.isEmpty() ? "dev" : kernelVer)
                    + " | GOMEMLIMIT=" + memLimit
                    + " | 游戏=" + selectedHost + ":40080/40007 | GM=" + gmBindAddr
                    + " | 防误报异地登录=" + (accountFallback ? "开" : "关") + ")");

            long windowStartMs = System.currentTimeMillis();
            int windowRestarts = 0;
            // Pin :40080 by default; allow HTTP fallback ONLY on cold start if primary port fails.
            boolean allowPortFallbackThisRun = false;
            boolean everReadyOnPinnedPorts = false;
            boolean loggedBindDiag = false;

            while (!stopRequested) {
                activePortError = "";
                final CountDownLatch exitLatch = new CountDownLatch(1);
                final int[] exitCodeBox = new int[]{0};
                final String[] exitErrBox = new String[]{""};
                final int[] boundHttpPortThisRun = new int[]{0};
                final int[] boundTcpPortThisRun = new int[]{0};

                NativeServer.setCallback(new NativeServer.Callback() {
                    @Override
                    public void onLogLine(String line) {
                        if (line != null) {
                            final String httpMarker = "[HTTP] Gateway listening on ";
                            int hIdx = line.indexOf(httpMarker);
                            if (hIdx >= 0) {
                                int p = extractTrailingPort(line.substring(hIdx + httpMarker.length()));
                                if (p > 0) {
                                    boundHttpPortThisRun[0] = p;
                                }
                            } else {
                                final String tcpMarker = "[TCP] Socket Server listening on ";
                                int tIdx = line.indexOf(tcpMarker);
                                if (tIdx >= 0) {
                                    int p = extractTrailingPort(line.substring(tIdx + tcpMarker.length()));
                                    if (p > 0) {
                                        boundTcpPortThisRun[0] = p;
                                    }
                                }
                            }
                        }
                        updateServerStateFromLogLine(line);
                        appendLog(line);
                    }

                    @Override
                    public void onServerStopped(int exitCode, String errMsg) {
                        exitCodeBox[0] = exitCode;
                        exitErrBox[0] = errMsg != null ? errMsg : "";
                        exitLatch.countDown();
                    }
                });

                boolean isLoopbackHost = "127.0.0.1".equals(selectedHost)
                        || "localhost".equalsIgnoreCase(selectedHost);

                List<String> envList = new ArrayList<>();
                envList.add("AGF_WORKDIR=" + serverRoot.getAbsolutePath());
                envList.add("AGF_DATA_DIR=" + dataDir.getAbsolutePath());
                envList.add("AGF_CONFIG_DIR=" + configDir.getAbsolutePath());
                envList.add("AGF_LOG_DIR=" + logDir.getAbsolutePath());
                envList.add("AGF_CDN_DIR=" + activeCdnPath);
                if (fallbackList.length() > 0) {
                    envList.add("AGF_CDN_FALLBACK_DIRS=" + fallbackList.toString());
                }
                if (archiveList.length() > 0) {
                    envList.add("AGF_CDN_ARCHIVE_DIRS=" + archiveList.toString());
                }
                envList.add("AGF_ENABLE_ADB_BRIDGE=0");
                envList.add("AGF_PORT_FALLBACK=" + (allowPortFallbackThisRun ? "1" : "0"));
                envList.add("AGF_TCP_PORT_FALLBACK=" + ((watchdogRecoveryRequested && everReadyOnPinnedPorts) ? "0" : "1"));
                envList.add("AGF_ALLOW_LOOPBACK_FALLBACK=" + (isLoopbackHost ? "1" : "0"));
                envList.add("AGF_HTTP_ADDR=:40080");
                envList.add("AGF_TCP_ADDR=:40007");
                envList.add("AGF_GM_ADDR=" + gmBindAddr);
                envList.add("AGF_GM_ALLOW_LAN=" + (gmLan ? "1" : "0"));
                envList.add("AGF_ALLOW_ACCOUNT_FALLBACK=" + (accountFallback ? "1" : "0"));
                envList.add("AGF_PUBLIC_HOST=" + selectedHost + ":40080");
                envList.add("AGF_TCP_HOST=" + selectedHost);
                envList.add("AGF_TCP_PORT=40007");
                envList.add("AGF_IDLE_RECLAIM_SEC=45");
                envList.add("GOMEMLIMIT=" + memLimit);
                envList.add("TMPDIR=" + tmpDir.getAbsolutePath());
                envList.add("HOME=" + serverRoot.getAbsolutePath());

                watchdogRecoveryRequested = false;
                int startRc = NativeServer.startSafe(envList.toArray(new String[0]));
                if (startRc != 0) {
                    if (startRc == -1) {
                        appendUiLog("[JNI] 检测到上一轮内核仍在收尾，等待释放后重试...");
                        NativeServer.stopSafe(4000L);
                        try {
                            Thread.sleep(300L);
                        } catch (InterruptedException ie) {
                            Thread.currentThread().interrupt();
                            break;
                        }
                        continue;
                    }
                    throw new IOException("NativeServer.nativeStart 返回失败 (rc=" + startRc + ")");
                }

                synchronized (procLock) {
                    if (stopRequested) {
                        NativeServer.stopSafe(4000L);
                        return;
                    }
                    running = true;
                    starting = false;
                    recovering = false;
                }
                updateNotification("运行中 (JNI) · " + selectedHost + ":" + getActiveHttpPort() + " ("
                        + (cdn.isExternal ? "叠层CDN" : "内置骨架") + ")");
                notifyListener();
                startHealthWatchdog(runGen, selectedHost);

                try {
                    exitLatch.await();
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    stopHealthWatchdog();
                    NativeServer.stopSafe(4000L);
                    break;
                }
                stopHealthWatchdog();

                int exitCode = exitCodeBox[0];
                String exitErr = exitErrBox[0];

                if (stopRequested) {
                    appendUiLog("[JNI] 进程内服务端已保存存档并退出 (code=" + exitCode + ")");
                    break;
                }

                if (exitErr != null && !exitErr.isEmpty()) {
                    updateServerStateFromLogLine(exitErr);
                    appendUiLog("[JNI] 内核退出: " + exitErr);
                }

                boolean readyOnPinnedThisRun = boundHttpPortThisRun[0] == 40080
                        && boundTcpPortThisRun[0] == 40007
                        && (exitErr == null || !exitErr.contains("[PORT_ERROR]"));
                if (readyOnPinnedThisRun) {
                    everReadyOnPinnedPorts = true;
                }

                String exitErrLower = exitErr != null ? exitErr.toLowerCase(Locale.US) : "";
                boolean isPermErr = exitErrLower.contains("operation not permitted")
                        || exitErrLower.contains("permission denied");
                if (!loggedBindDiag && isPermErr) {
                    loggedBindDiag = true;
                    appendUiLog("[DIAG][BIND] Java ServerSocket 探测: " + probeJavaBindDiagnostics());
                }

                // Cold-start port error fallback: if primary :40080/:40007 fails on cold start
                // and we weren't doing a pinned watchdog recovery, fall back once so the user can still inspect/run.
                if (!watchdogRecoveryRequested
                        && !everReadyOnPinnedPorts
                        && !allowPortFallbackThisRun
                        && exitErr != null
                        && exitErr.contains("[PORT_ERROR]")) {
                    appendUiLog(isPermErr
                            ? "[PORT] 默认端口 :40080/:40007 被系统拒绝绑定 (EPERM)，尝试启用顺延端口启动..."
                            : "[PORT] 默认端口 :40080/:40007 不可用，尝试启用顺延端口启动...");
                    allowPortFallbackThisRun = true;
                    synchronized (procLock) {
                        running = false;
                        starting = true;
                        recovering = true;
                    }
                    notifyListener();
                    continue;
                }

                long now = System.currentTimeMillis();
                if (now - windowStartMs > 30000L) {
                    windowStartMs = now;
                    windowRestarts = 0;
                }
                windowRestarts++;
                if (windowRestarts > 5) {
                    appendUiLog("[WATCHDOG] 进程内内核 30 秒内连续重启超过 5 次 (code=" + exitCode + ")，停止自动恢复");
                    break;
                }

                // Watchdog recovery ALWAYS pins :40080/:40007 so the game client never loses its port.
                allowPortFallbackThisRun = false;
                String reasonLabel = watchdogRecoveryRequested ? "健康探针触发自动恢复" : ("异常退出 code=" + exitCode);
                appendUiLog("[WATCHDOG] " + reasonLabel + "，1 秒后自动重新拉起（锁定 :40080/:40007）...");
                synchronized (procLock) {
                    running = false;
                    starting = true;
                    recovering = true;
                }
                updateNotification("正在自动恢复服务端 · " + selectedHost + ":40080");
                notifyListener();
                try {
                    Thread.sleep(1000L);
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
        } catch (Throwable t) {
            appendUiLog("[ERROR] 服务端启动失败: " + t.getClass().getSimpleName() + ": " + t.getMessage());
        } finally {
            stopHealthWatchdog();
            boolean isCurrentGen = (lifecycleGen.get() == runGen);
            synchronized (procLock) {
                if (isCurrentGen) {
                    NativeServer.setCallback(null);
                    running = false;
                    starting = false;
                    recovering = false;
                }
            }
            if (isCurrentGen) {
                notifyListener();
                if (!stopRequested) {
                    releaseWakeLock();
                    updateNotification("服务端已停止，点击返回控制台");
                }
            }
        }
    }

    /**
     * Conservative Android GOMEMLIMIT (160MiB..256MiB) based on device total RAM.
     * Paired with GOGC=35 and 45s idle FreeOSMemory reclaimer to keep PSS low and avoid LMK kills.
     */
    private String computeAndroidGoMemLimit() {
        try {
            ActivityManager am = (ActivityManager) getSystemService(Context.ACTIVITY_SERVICE);
            if (am != null) {
                ActivityManager.MemoryInfo mi = new ActivityManager.MemoryInfo();
                am.getMemoryInfo(mi);
                if (mi.totalMem > 0) {
                    long totalMb = mi.totalMem / (1024L * 1024L);
                    long targetMb;
                    if (totalMb < 4096L) {
                        targetMb = 160L;
                    } else if (totalMb < 6144L) {
                        targetMb = 192L;
                    } else if (totalMb < 8192L) {
                        targetMb = 224L;
                    } else {
                        targetMb = 256L;
                    }
                    return targetMb + "MiB";
                }
            }
        } catch (Throwable ignored) {
        }
        return "192MiB";
    }

    private static String probeJavaBindDiagnostics() {
        StringBuilder sb = new StringBuilder();
        sb.append("0.0.0.0:40007=").append(probeSingleJavaBind("0.0.0.0", 40007));
        sb.append(", 127.0.0.1:40007=").append(probeSingleJavaBind("127.0.0.1", 40007));
        sb.append(", 127.0.0.1:40008=").append(probeSingleJavaBind("127.0.0.1", 40008));
        sb.append(", 127.0.0.1:40080=").append(probeSingleJavaBind("127.0.0.1", 40080));
        sb.append(", 127.0.0.1:0=").append(probeSingleJavaBind("127.0.0.1", 0));
        return sb.toString();
    }

    private static String probeSingleJavaBind(String host, int port) {
        ServerSocket ss = null;
        try {
            ss = new ServerSocket();
            ss.setReuseAddress(true);
            ss.bind(new InetSocketAddress(InetAddress.getByName(host), port), 4);
            return "OK(" + ss.getLocalPort() + ")";
        } catch (Throwable t) {
            String msg = t.getMessage();
            return "ERR(" + t.getClass().getSimpleName() + (msg != null && !msg.isEmpty() ? ":" + msg : "") + ")";
        } finally {
            if (ss != null) {
                try {
                    ss.close();
                } catch (Throwable ignored) {
                }
            }
        }
    }

    private void stopNativeServerSync(long waitMs) {
        if (!NativeServer.isLibraryLoaded()) {
            return;
        }
        if (!NativeServer.isRunningSafe()) {
            return;
        }
        NativeServer.stopSafe(waitMs);
    }

    /**
     * 清理从老版子进程 APK 覆盖升级时可能遗留的孤儿 libagfserver.so 子进程（仅限本 UID，绝不触碰当前进程或其他应用）。
     */
    private void cleanupLegacyOrphanProcesses(String binPath) {
        File procDir = new File("/proc");
        File[] entries = procDir.listFiles();
        if (entries == null) {
            return;
        }
        int myPid = android.os.Process.myPid();
        for (File entry : entries) {
            if (!entry.isDirectory()) {
                continue;
            }
            String name = entry.getName();
            if (!isAllDigits(name)) {
                continue;
            }
            int pid;
            try {
                pid = Integer.parseInt(name);
            } catch (NumberFormatException ignored) {
                continue;
            }
            if (pid <= 0 || pid == myPid) {
                continue;
            }
            String cmd0 = readProcCmdlineArg0(entry);
            if (cmd0 == null) {
                continue;
            }
            boolean isLegacyChildKernel = cmd0.equals(binPath)
                    || (cmd0.contains("go.OtakuGames.ArteryGear.server") && cmd0.endsWith("/libagfserver.so"));
            if (!isLegacyChildKernel) {
                continue;
            }

            appendUiLog("[MIGRATE] 检测到旧版残留子进程内核 (pid=" + pid + ")，正在优雅停止并释放端口...");
            try {
                android.os.Process.sendSignal(pid, 15); // SIGTERM
            } catch (Throwable ignored) {
                continue;
            }
            boolean exited = waitProcExit(entry, 3000L);
            if (!exited) {
                try {
                    android.os.Process.sendSignal(pid, 9); // SIGKILL
                } catch (Throwable ignored) {
                }
                waitProcExit(entry, 1000L);
            }
        }
    }

    private static boolean isAllDigits(String s) {
        if (s == null || s.isEmpty()) {
            return false;
        }
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c < '0' || c > '9') {
                return false;
            }
        }
        return true;
    }

    private static String readProcCmdlineArg0(File procEntry) {
        File cmdFile = new File(procEntry, "cmdline");
        try (FileInputStream fis = new FileInputStream(cmdFile)) {
            byte[] buf = new byte[512];
            int n = fis.read(buf);
            if (n <= 0) {
                return null;
            }
            int end = 0;
            while (end < n && buf[end] != 0) {
                end++;
            }
            if (end <= 0) {
                return null;
            }
            return new String(buf, 0, end, StandardCharsets.UTF_8);
        } catch (Throwable ignored) {
            return null;
        }
    }

    private static boolean waitProcExit(File procEntry, long timeoutMs) {
        long deadline = System.currentTimeMillis() + timeoutMs;
        while (procEntry.exists()) {
            if (System.currentTimeMillis() >= deadline) {
                return false;
            }
            try {
                Thread.sleep(100L);
            } catch (InterruptedException ie) {
                Thread.currentThread().interrupt();
                return !procEntry.exists();
            }
        }
        return true;
    }

    private void acquireWakeLock() {
        try {
            if (wakeLock == null) {
                PowerManager pm = (PowerManager) getSystemService(Context.POWER_SERVICE);
                if (pm != null) {
                    wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "AGFServer::WakeLock");
                    wakeLock.setReferenceCounted(false);
                }
            }
            if (wakeLock != null && !wakeLock.isHeld()) {
                wakeLock.acquire();
            }
        } catch (Throwable ignored) {
        }
        try {
            if (wifiLock == null) {
                WifiManager wm = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
                if (wm != null) {
                    wifiLock = wm.createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "AGFServer::WifiLock");
                    wifiLock.setReferenceCounted(false);
                }
            }
            if (wifiLock != null && !wifiLock.isHeld()) {
                wifiLock.acquire();
            }
        } catch (Throwable ignored) {
        }
    }

    private void releaseWakeLock() {
        try {
            if (wakeLock != null && wakeLock.isHeld()) {
                wakeLock.release();
            }
        } catch (Throwable ignored) {
        }
        try {
            if (wifiLock != null && wifiLock.isHeld()) {
                wifiLock.release();
            }
        } catch (Throwable ignored) {
        }
    }

    private void ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= 26) {
            NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null && nm.getNotificationChannel(CHANNEL_ID) == null) {
                NotificationChannel ch = new NotificationChannel(
                        CHANNEL_ID,
                        "AGF 安卓服务端保活服务",
                        NotificationManager.IMPORTANCE_DEFAULT
                );
                ch.setDescription("保持机动战姬本地服务端在后台持续运行，避免热更下载中断");
                ch.setSound(null, null);
                ch.enableVibration(false);
                ch.setShowBadge(false);
                nm.createNotificationChannel(ch);
            }
        }
    }

    private Notification buildNotification(String text) {
        Intent openIntent = new Intent(this, MainActivity.class);
        openIntent.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        PendingIntent pi = PendingIntent.getActivity(this, 0, openIntent, piFlags);

        Notification.Builder builder = Build.VERSION.SDK_INT >= 26
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        builder.setContentTitle("AGF 安卓服务端")
                .setContentText(text)
                .setSmallIcon(R.drawable.ic_stat_server)
                .setContentIntent(pi)
                .setCategory(Notification.CATEGORY_SERVICE)
                .setOngoing(true);
        if (Build.VERSION.SDK_INT >= 31) {
            try {
                builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
            } catch (Throwable ignored) {
            }
        }
        return builder.build();
    }

    private void updateNotification(String text) {
        try {
            NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null) {
                nm.notify(NOTIFICATION_ID, buildNotification(text));
            }
        } catch (Throwable ignored) {
        }
    }
}
