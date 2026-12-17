package go.OtakuGames.ArteryGear.server;

import java.nio.charset.StandardCharsets;

/**
 * In-process JNI bridge to libagfserver.so (-buildmode=c-shared).
 * Runs the Go server inside the Android ForegroundService process with zero child processes,
 * making it immune to Android 12-15 PhantomProcessKiller and OEM child-process freezers.
 */
public final class NativeServer {
    public interface Callback {
        void onLogLine(String line);

        void onServerStopped(int exitCode, String errMsg);
    }

    private static volatile boolean libraryLoaded = false;
    private static volatile String loadError = "";
    private static volatile Callback callback;

    static {
        try {
            System.loadLibrary("agfserver");
            libraryLoaded = true;
            loadError = "";
        } catch (Throwable t) {
            libraryLoaded = false;
            loadError = t.getClass().getSimpleName() + ": " + (t.getMessage() != null ? t.getMessage() : "");
        }
    }

    private NativeServer() {}

    public static boolean isLibraryLoaded() {
        return libraryLoaded;
    }

    public static String getLoadError() {
        String e = loadError;
        return e != null ? e : "";
    }

    public static void setCallback(Callback cb) {
        callback = cb;
    }

    // Exported JNI methods implemented in server/android_jni.c + server/android_jni.go
    public static native int nativeStart(String[] envPairs);

    public static native boolean nativeStop(long timeoutMs);

    public static native boolean nativeIsRunning();

    public static native void nativeTrimMemory();

    public static native String nativeGetVersion();

    /**
     * Public callback invoked when a UTF-8 log line arrives from the Go runtime.
     */
    public static void onLogLine(String line) {
        if (line == null) {
            return;
        }
        Callback cb = callback;
        if (cb != null) {
            try {
                cb.onLogLine(line);
                return;
            } catch (Throwable ignored) {
            }
        }
        ServerService.appendLog(line);
    }

    /**
     * Called directly from JNI C glue with standard UTF-8 bytes to avoid ART Modified UTF-8
     * crashes on 4-byte Unicode characters (emoji).
     */
    static void onLogBytes(byte[] utf8) {
        if (utf8 == null || utf8.length == 0) {
            return;
        }
        onLogLine(new String(utf8, StandardCharsets.UTF_8));
    }

    /**
     * Called directly from JNI C glue when RunServer exits cleanly or with an error.
     */
    static void onServerStoppedBytes(int exitCode, byte[] errUtf8) {
        String errMsg = (errUtf8 != null && errUtf8.length > 0)
                ? new String(errUtf8, StandardCharsets.UTF_8)
                : "";
        Callback cb = callback;
        if (cb != null) {
            try {
                cb.onServerStopped(exitCode, errMsg);
            } catch (Throwable ignored) {
            }
        }
    }

    public static int startSafe(String[] envPairs) {
        if (!libraryLoaded) {
            return -2;
        }
        return nativeStart(envPairs);
    }

    public static boolean stopSafe(long timeoutMs) {
        if (!libraryLoaded) {
            return true;
        }
        try {
            return nativeStop(timeoutMs);
        } catch (Throwable ignored) {
            return false;
        }
    }

    public static boolean isRunningSafe() {
        if (!libraryLoaded) {
            return false;
        }
        try {
            return nativeIsRunning();
        } catch (Throwable ignored) {
            return false;
        }
    }

    public static void trimMemorySafe() {
        if (!libraryLoaded) {
            return;
        }
        try {
            nativeTrimMemory();
        } catch (Throwable ignored) {
        }
    }

    public static String getVersionSafe() {
        if (!libraryLoaded) {
            return "";
        }
        try {
            String v = nativeGetVersion();
            return v != null ? v.trim() : "";
        } catch (Throwable ignored) {
            return "";
        }
    }
}
