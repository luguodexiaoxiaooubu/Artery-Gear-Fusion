package go.OtakuGames.ArteryGear;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.BindException;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.Collections;
import java.util.Deque;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.SynchronousQueue;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

/**
 * Lightweight localhost HTTP bridge (127.0.0.1:40080 -> LAN/WAN host:port).
 * Handles initial /api/get + /hotfix/get + /path/get + Bilibili SDK calls as well
 * as proxied /files/ CDN downloads when TLS tunneling is active.
 * Reuses HTTP/1.1 Keep-Alive connections on both client and upstream sides so
 * multi-thousand-file CDN pulls avoid per-file TCP/TLS handshakes.
 */
public final class LocalHttpProxy {
    public static final int LOCAL_PORT = 40080;

    private static final int STREAM_BUF_BYTES = 65536;
    private static final int MAX_IDLE_UPSTREAM = 16;
    private static final long UPSTREAM_IDLE_TTL_MS = 30000L;
    private static final int PROXY_CORE_THREADS = 4;
    private static final int PROXY_MAX_THREADS = 32;
    private static final long PROXY_THREAD_KEEPALIVE_SEC = 30L;

    /**
     * Exact server stub responses verified against server/network/http_cdn.go handleFallback (L333-L393).
     * Short-circuited locally only while LocalHttpProxy is actively proxying LAN/WAN traffic,
     * never matching real game/login/CDN endpoints (/AppInterface, /api/get, /path/get, /hotfix/get, /files/, /__agf_cdn_*).
     */
    private static final Map<String, byte[]> DEAD_SDK_STUB_RESPONSES;
    static {
        byte[] apiConfigInit = "{\"code\":0,\"message\":\"success\",\"status\":1,\"data\":{\"is_force_update\":0,\"config\":{\"notice_status\":0,\"agreement_status\":1,\"auth_status\":0}}}"
                .getBytes(StandardCharsets.UTF_8);
        byte[] apiAgreement = "{\"code\":0,\"message\":\"success\",\"status\":1,\"data\":{\"status\":1,\"agreement_list\":[]}}"
                .getBytes(StandardCharsets.UTF_8);
        byte[] apiForceUpdate = "{\"code\":0,\"message\":\"success\",\"status\":1,\"data\":{\"is_force_update\":0}}"
                .getBytes(StandardCharsets.UTF_8);
        byte[] apiVerifyChannel = "{\"code\":0,\"message\":\"success\",\"status\":1,\"data\":{\"status\":1}}"
                .getBytes(StandardCharsets.UTF_8);
        byte[] apiDefault = "{\"code\":0,\"message\":\"success\",\"status\":1,\"data\":{}}"
                .getBytes(StandardCharsets.UTF_8);
        byte[] fallbackDefault = "{\"code\":0,\"status\":1,\"data\":{}}"
                .getBytes(StandardCharsets.UTF_8);

        Map<String, byte[]> m = new HashMap<String, byte[]>(24);
        m.put("/sdk-hot-deploy/businessPath/client/config", fallbackDefault);
        m.put("/sdk-hot-deploy/routerPackage/client/config", fallbackDefault);
        m.put("/sdk-hot-deploy/featureFlag/client/config", fallbackDefault);
        m.put("/sdk-hot-deploy/patchPackage/client/config", fallbackDefault);
        m.put("/api/agreement/config", apiAgreement);
        m.put("/api/external/config/v3", apiDefault);
        m.put("/gamesdk/sdkHotConfig_v2.json", fallbackDefault);
        m.put("/cloud-storage/config/getConfig", fallbackDefault);
        m.put("/api/package/force_update", apiForceUpdate);
        m.put("/game-marketing/notice/game/list", fallbackDefault);
        m.put("/api/client/notify.zone", apiDefault);
        m.put("/api/client/verify_channel", apiVerifyChannel);
        m.put("/api/client/share", apiDefault);
        m.put("/api/client/country.list", apiDefault);
        m.put("/api/config/init", apiConfigInit);
        DEAD_SDK_STUB_RESPONSES = Collections.unmodifiableMap(m);
    }

    private static final Object LOCK = new Object();
    private static final Object POOL_LOCK = new Object();
    private static final Deque<UpstreamConn> UPSTREAM_POOL = new ArrayDeque<>();
    private static final AtomicInteger WORKER_SEQ = new AtomicInteger(0);

    private static volatile boolean started = false;
    private static volatile boolean skippedForLocalServer = false;
    private static volatile String targetHost = "127.0.0.1";
    private static volatile int targetPort = 40080;
    private static volatile boolean useTls = false;
    private static ServerSocket serverSocket;
    private static ExecutorService pool;
    private static volatile Thread acceptLoopThread;
    private static volatile SSLSocketFactory trustAllSslFactory;

    private LocalHttpProxy() {}

    private static final class UpstreamConn {
        final String host;
        final int port;
        final boolean tls;
        final Socket socket;
        final BufferedInputStream in;
        final OutputStream out;
        long lastUsedMs;

        UpstreamConn(String host, int port, boolean tls, Socket socket) throws IOException {
            this.host = host;
            this.port = port;
            this.tls = tls;
            this.socket = socket;
            this.in = new BufferedInputStream(socket.getInputStream(), STREAM_BUF_BYTES);
            this.out = socket.getOutputStream();
            this.lastUsedMs = System.currentTimeMillis();
        }

        void closeQuietly() {
            safeClose(socket);
        }
    }

    public static SSLSocketFactory getTrustAllSslSocketFactory() {
        SSLSocketFactory f = trustAllSslFactory;
        if (f != null) {
            return f;
        }
        synchronized (LocalHttpProxy.class) {
            if (trustAllSslFactory != null) {
                return trustAllSslFactory;
            }
            try {
                TrustManager[] trustAll = new TrustManager[]{
                        new X509TrustManager() {
                            @Override public java.security.cert.X509Certificate[] getAcceptedIssuers() { return new java.security.cert.X509Certificate[0]; }
                            @Override public void checkClientTrusted(java.security.cert.X509Certificate[] certs, String authType) {}
                            @Override public void checkServerTrusted(java.security.cert.X509Certificate[] certs, String authType) {}
                        }
                };
                SSLContext sc = SSLContext.getInstance("TLS");
                sc.init(null, trustAll, new java.security.SecureRandom());
                trustAllSslFactory = sc.getSocketFactory();
                return trustAllSslFactory;
            } catch (Exception e) {
                throw new RuntimeException("Init SSL context failed", e);
            }
        }
    }

    public static boolean isLocalLoopbackHost(String host) {
        if (host == null) {
            return false;
        }
        String h = host.trim().toLowerCase(Locale.US);
        return "127.0.0.1".equals(h)
                || "localhost".equals(h)
                || "::1".equals(h)
                || "[::1]".equals(h);
    }

    public static boolean isSkippedForLocalServer() {
        return skippedForLocalServer;
    }

    public static void updateTarget(String host, int port) {
        updateTarget(host, port, false);
    }

    public static void updateTarget(String host, int port, boolean tls) {
        updateTargetInternal(host, port, tls, false);
    }

    private static void updateTargetInternal(String host, int port, boolean tls, boolean allowLoopbackTls) {
        skippedForLocalServer = false;
        String prevHost = targetHost;
        int prevPort = targetPort;
        boolean prevTls = useTls;
        if (host != null) {
            String h = host.trim();
            if (!h.isEmpty()) {
                targetHost = h;
            }
        }
        if (port > 0 && port <= 65535) {
            targetPort = port;
        }
        useTls = tls && (allowLoopbackTls || !isLocalLoopbackHost(targetHost));
        if (!prevHost.equals(targetHost) || prevPort != targetPort || prevTls != useTls) {
            clearUpstreamPool();
        }
    }

    public static String getTargetHost() {
        return targetHost;
    }

    public static int getTargetPort() {
        return targetPort;
    }

    public static boolean isUseTls() {
        return useTls;
    }

    public static void start(String host, int port) throws IOException {
        start(host, port, false);
    }

    public static void start(String host, int port, boolean tls) throws IOException {
        startOnPortInternal(LOCAL_PORT, host, port, tls, false);
    }

    public static void startOnPort(int listenPort, String host, int port, boolean tls, boolean allowLoopbackTls) throws IOException {
        startOnPortInternal(listenPort, host, port, tls, allowLoopbackTls);
    }

    public static void stop() {
        synchronized (LOCK) {
            stopLocked();
        }
    }

    private static void startOnPortInternal(int listenPort, String host, int port, boolean tls, boolean allowLoopbackTls) throws IOException {
        updateTargetInternal(host, port, tls, allowLoopbackTls);
        synchronized (LOCK) {
            if (started) {
                if (!allowLoopbackTls && listenPort == LOCAL_PORT && isLocalLoopbackHost(targetHost) && targetPort == LOCAL_PORT) {
                    stopLocked();
                    skippedForLocalServer = true;
                }
                return;
            }
            skippedForLocalServer = false;
            if (!allowLoopbackTls && listenPort == LOCAL_PORT && isLocalLoopbackHost(targetHost) && targetPort == LOCAL_PORT) {
                skippedForLocalServer = true;
                return;
            }
            if (!allowLoopbackTls && listenPort == LOCAL_PORT && isLocalAgfServerRunning()) {
                skippedForLocalServer = true;
                return;
            }
            final ServerSocket[] box = new ServerSocket[1];
            final IOException[] errBox = new IOException[1];
            final CountDownLatch bound = new CountDownLatch(1);
            Thread acceptThread = new Thread(() -> {
                ServerSocket ss = null;
                try {
                    ss = new ServerSocket();
                    ss.setReuseAddress(true);
                    ss.bind(new InetSocketAddress(InetAddress.getByAddress(new byte[]{127, 0, 0, 1}), listenPort), 128);
                    box[0] = ss;
                } catch (IOException e) {
                    errBox[0] = e;
                } finally {
                    bound.countDown();
                }
                if (ss != null) {
                    acceptLoop(ss);
                }
            }, "AGF-LanHttpBridge");
            acceptThread.setDaemon(true);
            acceptLoopThread = acceptThread;
            pool = createProxyExecutor();
            acceptThread.start();
            try {
                bound.await();
            } catch (InterruptedException ie) {
                Thread.currentThread().interrupt();
            }
            if (errBox[0] != null) {
                acceptLoopThread = null;
                if (pool != null) {
                    pool.shutdownNow();
                    pool = null;
                }
                if (errBox[0] instanceof BindException && listenPort == LOCAL_PORT && !allowLoopbackTls) {
                    if (isLocalAgfServerRunning()) {
                        skippedForLocalServer = true;
                        return;
                    }
                    if (isLocalLoopbackHost(targetHost) && targetPort != LOCAL_PORT) {
                        throw new IOException("同机单机模式需占住 127.0.0.1:" + LOCAL_PORT
                                + " 作为本地入口（当前被其他程序占用），即使服务端回退到 :" + targetPort
                                + " 也无法本机直连；请释放 40080 端口或改用另一台设备连 局域网IP:" + targetPort, errBox[0]);
                    }
                    throw new IOException("本地端口 127.0.0.1:" + LOCAL_PORT + " 已被其他非 AGF 程序占用 (" + errBox[0].getMessage() + ")", errBox[0]);
                }
                throw errBox[0];
            }
            serverSocket = box[0];
            started = true;
        }
    }

    private static void stopLocked() {
        ServerSocket ss = serverSocket;
        serverSocket = null;
        if (ss != null) {
            try {
                ss.close();
            } catch (IOException ignored) {
            }
        }
        clearUpstreamPool();
        acceptLoopThread = null;
        ExecutorService p = pool;
        pool = null;
        if (p != null) {
            p.shutdownNow();
        }
        started = false;
    }

    private static ExecutorService createProxyExecutor() {
        ThreadFactory daemonFactory = r -> {
            Thread t = new Thread(r, "AGF-ProxyWorker-" + WORKER_SEQ.incrementAndGet());
            t.setDaemon(true);
            return t;
        };
        ThreadPoolExecutor executor = new ThreadPoolExecutor(
                PROXY_CORE_THREADS,
                PROXY_MAX_THREADS,
                PROXY_THREAD_KEEPALIVE_SEC,
                TimeUnit.SECONDS,
                new SynchronousQueue<Runnable>(),
                daemonFactory,
                new ThreadPoolExecutor.CallerRunsPolicy()
        );
        executor.allowCoreThreadTimeOut(true);
        return executor;
    }

    static void clearIdlePool() {
        clearUpstreamPool();
    }

    private static void clearUpstreamPool() {
        synchronized (POOL_LOCK) {
            while (!UPSTREAM_POOL.isEmpty()) {
                UPSTREAM_POOL.removeFirst().closeQuietly();
            }
        }
    }

    private static UpstreamConn pollPooledUpstream(String host, int port, boolean tls) {
        long now = System.currentTimeMillis();
        synchronized (POOL_LOCK) {
            int n = UPSTREAM_POOL.size();
            for (int i = 0; i < n; i++) {
                UpstreamConn candidate = UPSTREAM_POOL.removeFirst();
                if (candidate.socket.isClosed() || (now - candidate.lastUsedMs) > UPSTREAM_IDLE_TTL_MS) {
                    candidate.closeQuietly();
                    continue;
                }
                if (candidate.tls == tls && candidate.port == port && candidate.host.equals(host)) {
                    return candidate;
                }
                UPSTREAM_POOL.addLast(candidate);
            }
        }
        return null;
    }

    private static void releaseUpstream(UpstreamConn conn) {
        if (conn == null) {
            return;
        }
        if (!started || conn.socket.isClosed()) {
            conn.closeQuietly();
            return;
        }
        conn.lastUsedMs = System.currentTimeMillis();
        UpstreamConn evicted = null;
        synchronized (POOL_LOCK) {
            if (!started) {
                conn.closeQuietly();
                return;
            }
            while (UPSTREAM_POOL.size() >= MAX_IDLE_UPSTREAM) {
                evicted = UPSTREAM_POOL.removeFirst();
                if (evicted != null) {
                    evicted.closeQuietly();
                }
            }
            UPSTREAM_POOL.addLast(conn);
        }
    }

    private static boolean isLocalAgfServerRunning() {
        final boolean[] result = new boolean[1];
        final CountDownLatch done = new CountDownLatch(1);
        Thread t = new Thread(() -> {
            HttpURLConnection conn = null;
            try {
                URL url = new URL("http://127.0.0.1:" + LOCAL_PORT + "/files/ag_game/version");
                conn = (HttpURLConnection) url.openConnection();
                conn.setConnectTimeout(300);
                conn.setReadTimeout(300);
                conn.setRequestMethod("GET");
                conn.setUseCaches(false);
                conn.setRequestProperty("Connection", "close");
                if (conn.getResponseCode() == 200) {
                    InputStream in = conn.getInputStream();
                    ByteArrayOutputStream out = new ByteArrayOutputStream();
                    byte[] buf = new byte[256];
                    int n;
                    while ((n = in.read(buf)) != -1) {
                        out.write(buf, 0, n);
                        if (out.size() > 256) break;
                    }
                    String ver = new String(out.toByteArray(), StandardCharsets.UTF_8).trim();
                    if (!ver.isEmpty() && ver.length() <= 32) {
                        boolean digitsOnly = true;
                        for (int i = 0; i < ver.length(); i++) {
                            char c = ver.charAt(i);
                            if (c < '0' || c > '9') {
                                digitsOnly = false;
                                break;
                            }
                        }
                        result[0] = digitsOnly;
                    }
                }
            } catch (Exception ignored) {
            } finally {
                if (conn != null) {
                    conn.disconnect();
                }
                done.countDown();
            }
        }, "AGF-LocalServerProbe");
        t.setDaemon(true);
        t.start();
        try {
            done.await(500, TimeUnit.MILLISECONDS);
        } catch (InterruptedException ie) {
            Thread.currentThread().interrupt();
        }
        return result[0];
    }

    private static void acceptLoop(ServerSocket ss) {
        while (!ss.isClosed()) {
            try {
                final Socket client = ss.accept();
                ExecutorService p = pool;
                if (p != null) {
                    try {
                        p.execute(() -> handleClient(client));
                    } catch (RuntimeException ignored) {
                        safeClose(client);
                    }
                } else {
                    safeClose(client);
                }
            } catch (IOException ignored) {
                if (ss.isClosed()) {
                    break;
                }
            }
        }
    }

    private static void handleClient(Socket client) {
        try {
            boolean callerRunsFallback = (Thread.currentThread() == acceptLoopThread);
            client.setTcpNoDelay(true);
            client.setSoTimeout(callerRunsFallback ? 10000 : 60000);
            BufferedInputStream cin = new BufferedInputStream(client.getInputStream(), STREAM_BUF_BYTES);
            OutputStream cout = client.getOutputStream();
            byte[] streamBuf = new byte[STREAM_BUF_BYTES];

            while (!client.isClosed()) {
                byte[] reqHdrBytes = readHeaderBlock(cin);
                if (reqHdrBytes == null || reqHdrBytes.length == 0) {
                    return;
                }
                String reqStr = new String(reqHdrBytes, StandardCharsets.ISO_8859_1);
                String[] lines = reqStr.split("\r\n");
                if (lines.length == 0 || lines[0].trim().isEmpty()) {
                    return;
                }
                String requestLine = lines[0];
                if (requestLine.toUpperCase(Locale.US).startsWith("CONNECT ")) {
                    cout.write("HTTP/1.1 405 Method Not Allowed\r\nConnection: close\r\n\r\n".getBytes(StandardCharsets.ISO_8859_1));
                    cout.flush();
                    return;
                }

                String reqMethod = extractMethod(requestLine);
                String reqPath = extractRequestPath(requestLine);
                boolean reqHttp10 = requestLine.contains("HTTP/1.0");
                boolean clientRequestedClose = reqHttp10 || callerRunsFallback;
                boolean clientRequestedKeepAlive = false;

                final String dstHost = targetHost;
                final int dstPort = targetPort;
                final boolean initialDstTls = useTls;
                long reqContentLength = -1;
                boolean reqChunked = false;

                StringBuilder outReqHead = new StringBuilder(reqStr.length() + 64);
                outReqHead.append(requestLine).append("\r\n");
                for (int i = 1; i < lines.length; i++) {
                    String line = lines[i];
                    if (line.isEmpty()) {
                        continue;
                    }
                    int colon = line.indexOf(':');
                    if (colon > 0) {
                        String name = line.substring(0, colon).trim().toLowerCase(Locale.US);
                        String val = line.substring(colon + 1).trim();
                        if ("host".equals(name) || "connection".equals(name) || "proxy-connection".equals(name) || "x-agf-proxy".equals(name)) {
                            if ("connection".equals(name) || "proxy-connection".equals(name)) {
                                String lv = val.toLowerCase(Locale.US);
                                if (lv.contains("close")) {
                                    clientRequestedClose = true;
                                } else if (lv.contains("keep-alive")) {
                                    clientRequestedKeepAlive = true;
                                }
                            }
                            continue;
                        }
                        if ("content-length".equals(name)) {
                            try {
                                reqContentLength = Long.parseLong(val);
                            } catch (NumberFormatException ignored) {
                            }
                        } else if ("transfer-encoding".equals(name) && val.toLowerCase(Locale.US).contains("chunked")) {
                            reqChunked = true;
                        }
                    }
                    outReqHead.append(line).append("\r\n");
                }
                if (reqHttp10 && clientRequestedKeepAlive && !callerRunsFallback) {
                    clientRequestedClose = false;
                }
                outReqHead.append("Host: ").append(dstHost).append(":").append(dstPort).append("\r\n");

                boolean canBufferSmallReq = !reqChunked && reqContentLength <= 1048576L;
                boolean canAutoRetryTls = !initialDstTls && canBufferSmallReq && !isLocalLoopbackHost(dstHost);
                byte[] bufferedReqBody = null;
                if (canBufferSmallReq) {
                    if (reqContentLength > 0) {
                        bufferedReqBody = readExactBytes(cin, (int) reqContentLength);
                    } else {
                        bufferedReqBody = new byte[0];
                    }
                    byte[] sdkStubBody = matchDeadSdkStub(reqPath);
                    if (sdkStubBody != null) {
                        boolean shortBody = reqContentLength > 0 && bufferedReqBody.length < reqContentLength;
                        boolean keepClientAlive = !clientRequestedClose && !reqChunked && !shortBody;
                        boolean noBody = "HEAD".equalsIgnoreCase(reqMethod);
                        String respHdr = "HTTP/1.1 200 OK\r\n"
                                + "Content-Type: application/json; charset=utf-8\r\n"
                                + "Content-Length: " + sdkStubBody.length + "\r\n"
                                + "Connection: " + (keepClientAlive ? "keep-alive" : "close") + "\r\n\r\n";
                        cout.write(respHdr.getBytes(StandardCharsets.ISO_8859_1));
                        if (!noBody && sdkStubBody.length > 0) {
                            cout.write(sdkStubBody);
                        }
                        cout.flush();
                        if (!keepClientAlive) {
                            return;
                        }
                        continue;
                    }
                }

                boolean upstreamPoolEligible = canBufferSmallReq;
                boolean attemptTls = initialDstTls;
                UpstreamConn up = null;
                byte[] respHdrBytes = null;

                // Retry loop handles: (1) stale pooled upstream socket closed by server,
                // and (2) HTTP 501 / EOF plain-to-TLS auto-upgrade.
                for (int attempt = 0; attempt < 3; attempt++) {
                    boolean fromPool = false;
                    if (upstreamPoolEligible) {
                        up = pollPooledUpstream(dstHost, dstPort, attemptTls);
                        fromPool = (up != null);
                    }
                    if (up == null) {
                        up = connectUpstream(dstHost, dstPort, attemptTls);
                    }

                    StringBuilder reqBuf = new StringBuilder(outReqHead);
                    if (attemptTls) {
                        reqBuf.append("X-AGF-Proxy: tls\r\n");
                    }
                    reqBuf.append(upstreamPoolEligible ? "Connection: keep-alive\r\n\r\n" : "Connection: close\r\n\r\n");

                    try {
                        up.out.write(reqBuf.toString().getBytes(StandardCharsets.ISO_8859_1));
                        if (bufferedReqBody != null) {
                            if (bufferedReqBody.length > 0) {
                                up.out.write(bufferedReqBody);
                            }
                        } else {
                            long rem = reqContentLength;
                            if (rem > 0) {
                                copyExact(cin, up.out, rem, streamBuf);
                            } else if (reqChunked) {
                                copyUntilDoneAsync(cin, up.out, up.socket);
                            }
                        }
                        up.out.flush();
                        respHdrBytes = readHeaderBlock(up.in);
                    } catch (IOException ioe) {
                        up.closeQuietly();
                        up = null;
                        if (fromPool && canBufferSmallReq) {
                            continue;
                        }
                        throw ioe;
                    }

                    if (respHdrBytes == null || respHdrBytes.length == 0) {
                        up.closeQuietly();
                        up = null;
                        if (fromPool && canBufferSmallReq) {
                            continue;
                        }
                        if (canAutoRetryTls && !attemptTls) {
                            attemptTls = true;
                            useTls = true;
                            continue;
                        }
                        return;
                    }

                    String firstRespLine = extractFirstLine(respHdrBytes);
                    if (canAutoRetryTls && !attemptTls && isHttp501Status(firstRespLine)) {
                        up.closeQuietly();
                        up = null;
                        attemptTls = true;
                        useTls = true;
                        continue;
                    }
                    break;
                }

                if (respHdrBytes == null || up == null) {
                    if (up != null) {
                        up.closeQuietly();
                    }
                    return;
                }

                try {
                    String respStr = new String(respHdrBytes, StandardCharsets.ISO_8859_1);
                    String[] respLines = respStr.split("\r\n");
                    int statusCode = respLines.length > 0 ? parseStatusCode(respLines[0]) : 200;
                    boolean respHttp10 = respLines.length > 0 && respLines[0].contains("HTTP/1.0");
                    boolean upstreamClose = respHttp10;
                    boolean upstreamKeepAlive = false;
                    long respContentLength = -1;
                    boolean respChunked = false;
                    boolean isJsonOrText = false;

                    for (int i = 1; i < respLines.length; i++) {
                        String line = respLines[i];
                        int colon = line.indexOf(':');
                        if (colon > 0) {
                            String name = line.substring(0, colon).trim().toLowerCase(Locale.US);
                            String val = line.substring(colon + 1).trim();
                            if ("content-length".equals(name)) {
                                try {
                                    respContentLength = Long.parseLong(val);
                                } catch (NumberFormatException ignored) {
                                }
                            } else if ("transfer-encoding".equals(name) && val.toLowerCase(Locale.US).contains("chunked")) {
                                respChunked = true;
                            } else if ("content-type".equals(name)) {
                                String lv = val.toLowerCase(Locale.US);
                                if (lv.contains("application/json") || lv.contains("text/")) {
                                    isJsonOrText = true;
                                }
                            } else if ("connection".equals(name)) {
                                String lv = val.toLowerCase(Locale.US);
                                if (lv.contains("close")) {
                                    upstreamClose = true;
                                } else if (lv.contains("keep-alive")) {
                                    upstreamKeepAlive = true;
                                }
                            }
                        }
                    }
                    if (respHttp10 && upstreamKeepAlive) {
                        upstreamClose = false;
                    }

                    boolean noBody = "HEAD".equalsIgnoreCase(reqMethod)
                            || statusCode == 204
                            || statusCode == 304
                            || (statusCode >= 100 && statusCode < 200);

                    boolean keepClientAlive;
                    boolean keepUpstreamAlive;

                    // Safety rewrite: if upstream accidentally returned 10.0.2.2 in a small JSON payload,
                    // rewrite it to the active LAN PC host so Unity C# switches straight to LAN IP.
                    if (!noBody && isJsonOrText && !respChunked && respContentLength >= 0 && respContentLength <= 512 * 1024) {
                        byte[] body = readExactBytes(up.in, (int) respContentLength);
                        String text = new String(body, StandardCharsets.UTF_8);
                        String emuHost = new StringBuilder().append("10.0.").append("2.2").toString();
                        if (text.contains(emuHost)) {
                            text = text.replace(emuHost, dstHost);
                            body = text.getBytes(StandardCharsets.UTF_8);
                        }
                        keepUpstreamAlive = upstreamPoolEligible && !upstreamClose;
                        keepClientAlive = !clientRequestedClose && !reqChunked;

                        StringBuilder outResp = new StringBuilder(respStr.length() + 64);
                        if (respLines.length > 0) {
                            outResp.append(respLines[0]).append("\r\n");
                        }
                        for (int i = 1; i < respLines.length; i++) {
                            String line = respLines[i];
                            if (line.isEmpty()) continue;
                            int colon = line.indexOf(':');
                            if (colon > 0) {
                                String name = line.substring(0, colon).trim().toLowerCase(Locale.US);
                                if ("content-length".equals(name) || "connection".equals(name) || "proxy-connection".equals(name)) {
                                    continue;
                                }
                            }
                            outResp.append(line).append("\r\n");
                        }
                        outResp.append("Content-Length: ").append(body.length).append("\r\n");
                        outResp.append("Connection: ").append(keepClientAlive ? "keep-alive" : "close").append("\r\n\r\n");
                        cout.write(outResp.toString().getBytes(StandardCharsets.ISO_8859_1));
                        if (body.length > 0) {
                            cout.write(body);
                        }
                        cout.flush();
                    } else {
                        boolean knownBoundary = noBody || (!respChunked && respContentLength >= 0);
                        keepUpstreamAlive = upstreamPoolEligible && knownBoundary && !upstreamClose;
                        keepClientAlive = (knownBoundary || respChunked) && !clientRequestedClose && !reqChunked;

                        StringBuilder outResp = new StringBuilder(respStr.length() + 48);
                        if (respLines.length > 0) {
                            outResp.append(respLines[0]).append("\r\n");
                        }
                        for (int i = 1; i < respLines.length; i++) {
                            String line = respLines[i];
                            if (line.isEmpty()) continue;
                            int colon = line.indexOf(':');
                            if (colon > 0) {
                                String name = line.substring(0, colon).trim().toLowerCase(Locale.US);
                                if ("connection".equals(name) || "proxy-connection".equals(name)) {
                                    continue;
                                }
                            }
                            outResp.append(line).append("\r\n");
                        }
                        outResp.append("Connection: ").append(keepClientAlive ? "keep-alive" : "close").append("\r\n\r\n");
                        cout.write(outResp.toString().getBytes(StandardCharsets.ISO_8859_1));

                        if (!noBody) {
                            if (!respChunked && respContentLength >= 0) {
                                copyExact(up.in, cout, respContentLength, streamBuf);
                            } else if (respChunked) {
                                if (!pumpChunkedBody(up.in, cout, streamBuf)) {
                                    keepUpstreamAlive = false;
                                    keepClientAlive = false;
                                }
                            } else {
                                keepUpstreamAlive = false;
                                keepClientAlive = false;
                                int n;
                                while ((n = up.in.read(streamBuf)) != -1) {
                                    cout.write(streamBuf, 0, n);
                                }
                            }
                        }
                        cout.flush();
                    }

                    if (keepUpstreamAlive) {
                        releaseUpstream(up);
                    } else {
                        up.closeQuietly();
                    }
                    up = null;

                    if (!keepClientAlive) {
                        return;
                    }
                } catch (IOException e) {
                    if (up != null) {
                        up.closeQuietly();
                        up = null;
                    }
                    throw e;
                }
            }
        } catch (IOException e) {
            try {
                OutputStream cout = client.getOutputStream();
                byte[] errBody = ("AGF LAN Proxy error: " + e.getMessage()).getBytes(StandardCharsets.UTF_8);
                String hdr = "HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\nContent-Length: " + errBody.length + "\r\n\r\n";
                cout.write(hdr.getBytes(StandardCharsets.ISO_8859_1));
                cout.write(errBody);
                cout.flush();
            } catch (IOException ignored) {
            }
        } finally {
            safeClose(client);
        }
    }

    private static byte[] readHeaderBlock(InputStream in) throws IOException {
        ByteArrayOutputStream buf = new ByteArrayOutputStream(512);
        int state = 0;
        while (buf.size() < 65536) {
            int b = in.read();
            if (b == -1) {
                return buf.size() == 0 ? null : buf.toByteArray();
            }
            buf.write(b);
            if ((state == 0 || state == 2) && b == '\r') {
                state++;
            } else if (state == 1 && b == '\n') {
                state = 2;
            } else if (state == 3 && b == '\n') {
                byte[] all = buf.toByteArray();
                int hdrLen = all.length - 4;
                byte[] hdr = new byte[hdrLen];
                System.arraycopy(all, 0, hdr, 0, hdrLen);
                return hdr;
            } else {
                state = (b == '\r') ? 1 : 0;
            }
        }
        return null;
    }

    private static boolean pumpChunkedBody(InputStream in, OutputStream out, byte[] buf) throws IOException {
        while (true) {
            String sizeLine = readCrLfLine(in);
            if (sizeLine == null) {
                return false;
            }
            out.write(sizeLine.getBytes(StandardCharsets.ISO_8859_1));
            out.write('\r');
            out.write('\n');
            int semi = sizeLine.indexOf(';');
            String hex = (semi >= 0 ? sizeLine.substring(0, semi) : sizeLine).trim();
            long chunkSize;
            try {
                chunkSize = Long.parseLong(hex, 16);
            } catch (NumberFormatException e) {
                return false;
            }
            if (chunkSize == 0) {
                while (true) {
                    String trailer = readCrLfLine(in);
                    if (trailer == null) {
                        return false;
                    }
                    out.write(trailer.getBytes(StandardCharsets.ISO_8859_1));
                    out.write('\r');
                    out.write('\n');
                    if (trailer.isEmpty()) {
                        return true;
                    }
                }
            }
            copyExact(in, out, chunkSize, buf);
            int cr = in.read();
            int lf = in.read();
            if (cr != '\r' || lf != '\n') {
                return false;
            }
            out.write('\r');
            out.write('\n');
        }
    }

    private static String readCrLfLine(InputStream in) throws IOException {
        ByteArrayOutputStream line = new ByteArrayOutputStream(32);
        int prev = -1;
        while (line.size() < 8192) {
            int b = in.read();
            if (b == -1) {
                return null;
            }
            if (b == '\n' && prev == '\r') {
                byte[] arr = line.toByteArray();
                return new String(arr, 0, Math.max(0, arr.length - 1), StandardCharsets.ISO_8859_1);
            }
            line.write(b);
            prev = b;
        }
        return null;
    }

    private static String extractMethod(String requestLine) {
        int sp = requestLine.indexOf(' ');
        return sp > 0 ? requestLine.substring(0, sp).trim() : "GET";
    }

    private static String extractRequestPath(String requestLine) {
        if (requestLine == null) {
            return "";
        }
        int sp1 = requestLine.indexOf(' ');
        if (sp1 < 0) {
            return "";
        }
        int start = sp1 + 1;
        while (start < requestLine.length() && requestLine.charAt(start) == ' ') {
            start++;
        }
        int sp2 = requestLine.indexOf(' ', start);
        String target = (sp2 > start) ? requestLine.substring(start, sp2) : requestLine.substring(start);
        target = target.trim();
        if (target.startsWith("http://") || target.startsWith("https://")) {
            int schemeEnd = target.indexOf("://") + 3;
            int slash = target.indexOf('/', schemeEnd);
            target = (slash >= 0) ? target.substring(slash) : "/";
        }
        int q = target.indexOf('?');
        if (q >= 0) {
            target = target.substring(0, q);
        }
        int h = target.indexOf('#');
        if (h >= 0) {
            target = target.substring(0, h);
        }
        return target;
    }

    private static byte[] matchDeadSdkStub(String reqPath) {
        if (reqPath == null || reqPath.isEmpty()) {
            return null;
        }
        return DEAD_SDK_STUB_RESPONSES.get(reqPath);
    }

    private static int parseStatusCode(String statusLine) {
        if (statusLine == null) {
            return 200;
        }
        int sp1 = statusLine.indexOf(' ');
        if (sp1 < 0) {
            return 200;
        }
        int sp2 = statusLine.indexOf(' ', sp1 + 1);
        String codeStr = sp2 > sp1 ? statusLine.substring(sp1 + 1, sp2).trim() : statusLine.substring(sp1 + 1).trim();
        try {
            return Integer.parseInt(codeStr);
        } catch (NumberFormatException e) {
            return 200;
        }
    }

    private static void copyExact(InputStream in, OutputStream out, long remaining, byte[] buf) throws IOException {
        while (remaining > 0) {
            int toRead = (int) Math.min(buf.length, remaining);
            int n = in.read(buf, 0, toRead);
            if (n == -1) {
                throw new IOException("Unexpected EOF while streaming HTTP body");
            }
            out.write(buf, 0, n);
            remaining -= n;
        }
    }

    private static byte[] readExactBytes(InputStream in, int total) throws IOException {
        byte[] out = new byte[total];
        int pos = 0;
        while (pos < total) {
            int n = in.read(out, pos, total - pos);
            if (n == -1) {
                break;
            }
            pos += n;
        }
        if (pos < total) {
            byte[] shrunk = new byte[pos];
            System.arraycopy(out, 0, shrunk, 0, pos);
            return shrunk;
        }
        return out;
    }

    private static UpstreamConn connectUpstream(String dstHost, int dstPort, boolean tls) throws IOException {
        Socket raw = new Socket();
        raw.setTcpNoDelay(true);
        raw.connect(new InetSocketAddress(dstHost, dstPort), 6000);
        raw.setSoTimeout(60000);
        if (!tls) {
            return new UpstreamConn(dstHost, dstPort, false, raw);
        }
        try {
            SSLSocket ssl = (SSLSocket) getTrustAllSslSocketFactory().createSocket(raw, dstHost, dstPort, true);
            ssl.setUseClientMode(true);
            ssl.setSoTimeout(60000);
            ssl.startHandshake();
            return new UpstreamConn(dstHost, dstPort, true, ssl);
        } catch (IOException e) {
            safeClose(raw);
            throw e;
        } catch (RuntimeException e) {
            safeClose(raw);
            throw new IOException("TLS handshake failed: " + e.getMessage(), e);
        }
    }

    private static String extractFirstLine(byte[] headerBytes) {
        String s = new String(headerBytes, StandardCharsets.ISO_8859_1);
        int idx = s.indexOf("\r\n");
        return idx >= 0 ? s.substring(0, idx) : s;
    }

    private static boolean isHttp501Status(String statusLine) {
        if (statusLine == null) {
            return false;
        }
        String t = statusLine.trim();
        return t.startsWith("HTTP/1.1 501") || t.startsWith("HTTP/1.0 501") || t.contains(" 501 ");
    }

    private static void copyUntilDoneAsync(final InputStream in, final OutputStream out, final Socket upstream) {
        Thread t = new Thread(() -> {
            byte[] buf = new byte[16384];
            try {
                int n;
                while ((n = in.read(buf)) != -1) {
                    out.write(buf, 0, n);
                    out.flush();
                }
                if (!(upstream instanceof SSLSocket)) {
                    try {
                        upstream.shutdownOutput();
                    } catch (Exception ignored) {
                    }
                }
            } catch (IOException ignored) {
            }
        }, "AGF-LanBodyPump");
        t.setDaemon(true);
        t.start();
    }

    private static void safeClose(Socket s) {
        if (s != null) {
            try {
                s.close();
            } catch (IOException ignored) {
            }
        }
    }
}
