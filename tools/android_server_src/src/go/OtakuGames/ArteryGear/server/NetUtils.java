package go.OtakuGames.ArteryGear.server;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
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
import java.util.List;
import java.util.Locale;

public final class NetUtils {
    private NetUtils() {}

    public static final class IpOption {
        public final String ip;
        public final String ifaceName;
        public final String label;
        public final int priority;

        IpOption(String ip, String ifaceName, String label, int priority) {
            this.ip = ip;
            this.ifaceName = ifaceName;
            this.label = label;
            this.priority = priority;
        }
    }

    public static final class ProbeStatus {
        public final boolean alive;
        public final String version;
        public final long latencyMs;
        public final String error;

        ProbeStatus(boolean alive, String version, long latencyMs, String error) {
            this.alive = alive;
            this.version = version;
            this.latencyMs = latencyMs;
            this.error = error;
        }
    }

    public static List<IpOption> getLocalIPv4Addresses() {
        List<IpOption> out = new ArrayList<>();
        try {
            Enumeration<NetworkInterface> ifaces = NetworkInterface.getNetworkInterfaces();
            while (ifaces != null && ifaces.hasMoreElements()) {
                NetworkInterface nif = ifaces.nextElement();
                if (!nif.isUp() || nif.isLoopback()) {
                    continue;
                }
                String ifName = nif.getName() == null ? "" : nif.getName().toLowerCase(Locale.US);
                Enumeration<InetAddress> addrs = nif.getInetAddresses();
                while (addrs.hasMoreElements()) {
                    InetAddress addr = addrs.nextElement();
                    if (!(addr instanceof Inet4Address) || addr.isLoopbackAddress()) {
                        continue;
                    }
                    String ip = addr.getHostAddress();
                    if (ip == null || ip.startsWith("169.254.")) {
                        continue;
                    }
                    boolean dup = false;
                    for (IpOption existing : out) {
                        if (existing.ip.equals(ip)) {
                            dup = true;
                            break;
                        }
                    }
                    if (dup) {
                        continue;
                    }
                    String tag;
                    int prio;
                    if (ifName.startsWith("ap") || ifName.contains("softap") || ifName.startsWith("swlan")
                            || "192.168.43.1".equals(ip) || "192.168.137.1".equals(ip)) {
                        tag = "热点 (" + ifName + ")";
                        prio = 0;
                    } else if (ifName.startsWith("wlan") || ifName.startsWith("eth")) {
                        tag = "Wi-Fi (" + ifName + ")";
                        prio = 1;
                    } else if (ip.startsWith("192.168.") || ip.startsWith("10.") || ip.startsWith("172.")) {
                        tag = "局域网 (" + ifName + ")";
                        prio = 2;
                    } else {
                        tag = ifName.isEmpty() ? "网卡" : ifName;
                        prio = 3;
                    }
                    out.add(new IpOption(ip, ifName, ip + " [" + tag + "]", prio));
                }
            }
        } catch (Exception ignored) {
        }
        Collections.sort(out, new Comparator<IpOption>() {
            @Override
            public int compare(IpOption a, IpOption b) {
                if (a.priority != b.priority) {
                    return Integer.compare(a.priority, b.priority);
                }
                return a.ip.compareTo(b.ip);
            }
        });
        return out;
    }

    public static ProbeStatus probeLocalServer(int timeoutMs) {
        return probeLocalServer(40080, timeoutMs);
    }

    public static ProbeStatus probeLocalServer(int port, int timeoutMs) {
        long start = System.currentTimeMillis();
        HttpURLConnection conn = null;
        try {
            int p = (port > 0 && port <= 65535) ? port : 40080;
            URL url = new URL("http://127.0.0.1:" + p + "/files/ag_game/version");
            conn = (HttpURLConnection) url.openConnection();
            conn.setConnectTimeout(timeoutMs);
            conn.setReadTimeout(timeoutMs);
            conn.setRequestMethod("GET");
            conn.setUseCaches(false);
            conn.setRequestProperty("Connection", "close");
            int code = conn.getResponseCode();
            if (code != 200) {
                return new ProbeStatus(false, "", 0, "HTTP " + code);
            }
            InputStream in = conn.getInputStream();
            ByteArrayOutputStream bufOut = new ByteArrayOutputStream();
            byte[] buf = new byte[256];
            int n;
            while ((n = in.read(buf)) != -1) {
                bufOut.write(buf, 0, n);
                if (bufOut.size() > 256) {
                    break;
                }
            }
            String ver = new String(bufOut.toByteArray(), StandardCharsets.UTF_8).trim();
            if (ver.isEmpty() || ver.length() > 32) {
                return new ProbeStatus(false, "", 0, "非 AGF 响应");
            }
            return new ProbeStatus(true, ver, System.currentTimeMillis() - start, "");
        } catch (Exception e) {
            return new ProbeStatus(false, "", 0, e.getClass().getSimpleName());
        } finally {
            if (conn != null) {
                conn.disconnect();
            }
        }
    }

    public static boolean isValidHostString(String s) {
        if (s == null) {
            return false;
        }
        String t = s.trim();
        if (t.isEmpty() || t.length() > 128) {
            return false;
        }
        for (int i = 0; i < t.length(); i++) {
            char c = t.charAt(i);
            boolean ok = (c >= '0' && c <= '9')
                    || (c >= 'a' && c <= 'z')
                    || (c >= 'A' && c <= 'Z')
                    || c == '.' || c == '-' || c == ':' || c == '[' || c == ']';
            if (!ok) {
                return false;
            }
        }
        return true;
    }
}
