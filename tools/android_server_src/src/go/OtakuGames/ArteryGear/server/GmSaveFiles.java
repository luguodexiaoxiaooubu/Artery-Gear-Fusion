package go.OtakuGames.ArteryGear.server;

import android.app.Activity;
import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.os.ResultReceiver;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.system.ErrnoException;
import android.system.Os;
import android.webkit.CookieManager;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebMessage;
import android.webkit.WebMessagePort;
import android.webkit.WebView;
import android.widget.Toast;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.SocketTimeoutException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.function.Consumer;

final class GmSaveFiles {
    private static final String MESSAGE_CHANNEL = "agf-save-files";
    private static final String BINARY_MIME = "application/octet-stream";

    private final Context context;
    private final WebView webView;
    private final Consumer<Boolean> pickerVisibility;
    private final Handler ui = new Handler(Looper.getMainLooper());
    private WebMessagePort port;
    private boolean exporting;
    private ValueCallback<Uri[]> chooser;
    private boolean pickerOpened;
    private File selectedFile;

    GmSaveFiles(Context context, WebView webView, Consumer<Boolean> pickerVisibility) {
        this.context = context;
        this.webView = webView;
        this.pickerVisibility = pickerVisibility;
    }

    void resetPage() {
        closePort();
        finishChooser(null, null);
        discardPickerCache();
    }

    boolean isBusy() {
        return exporting || chooser != null;
    }

    private void discardPickerCache() {
        GmSaveDisk.deletePickerFile(selectedFile);
        selectedFile = null;
    }

    void connect(String url) {
        String origin = trustedOrigin(url);
        if (origin == null || !origin.equals(trustedOrigin(webView.getUrl()))) {
            return;
        }
        closePort();
        try {
            WebMessagePort[] channel = webView.createWebMessageChannel();
            port = channel[0];
            port.setWebMessageCallback(new WebMessagePort.WebMessageCallback() {
                @Override
                public void onMessage(WebMessagePort source, WebMessage message) {
                    requestExport(source, origin, message.getData());
                }
            }, ui);
            webView.postWebMessage(new WebMessage(MESSAGE_CHANNEL, new WebMessagePort[]{channel[1]}),
                    Uri.parse(origin));
        } catch (RuntimeException error) {
            closePort();
        }
    }

    private void closePort() {
        if (port != null) {
            try {
                port.close();
            } catch (IllegalStateException ignored) {
            }
            port = null;
        }
    }

    private static String trustedOrigin(String url) {
        if (url == null) {
            return null;
        }
        String origin = ServerService.getActiveGmBaseUrl();
        Uri expected = Uri.parse(origin);
        Uri page = Uri.parse(url);
        String host = expected.getHost();
        String path = page.getPath();
        if (!"http".equals(expected.getScheme()) || !"http".equals(page.getScheme())
                || (!"127.0.0.1".equals(host) && !"localhost".equals(host)
                    && !"::1".equals(host) && !"[::1]".equals(host))
                || !expected.getEncodedAuthority().equals(page.getEncodedAuthority())
                || (path != null && !path.isEmpty() && !"/".equals(path))) {
            return null;
        }
        return origin;
    }

    private void requestExport(WebMessagePort source, String origin, String data) {
        if (source != port || !origin.equals(trustedOrigin(webView.getUrl())) || data == null || data.length() > 120) {
            return;
        }
        if ("discard-picker-cache".equals(data)) {
            discardPickerCache();
            return;
        }
        int id;
        String uid;
        try {
            JSONObject request = new JSONObject(data);
            id = request.getInt("id");
            uid = request.getString("uid");
        } catch (JSONException error) {
            return;
        }
        if (id <= 0 || !uid.matches("[1-9][0-9]{0,15}")) {
            return;
        }
        if (exporting) {
            reply(source, id, 0, null, 0, "已有存档正在保存，请稍候。");
            return;
        }
        String cookie = CookieManager.getInstance().getCookie(origin);
        if (cookie == null || cookie.isEmpty()) {
            reply(source, id, 401, null, 0, "GM 会话已失效，请重新登录。");
            return;
        }
        exporting = true;
        new Thread(() -> saveExport(source, id, origin, uid, cookie), "gm-save-export").start();
    }

    private void saveExport(WebMessagePort source, int id, String origin, String uid, String cookie) {
        HttpURLConnection connection = null;
        File staged = null;
        int status = 0;
        try {
            URL url = new URL(origin + "/api/v2/players/" + uid + "/transfer/export");
            connection = (HttpURLConnection) url.openConnection(Proxy.NO_PROXY);
            connection.setInstanceFollowRedirects(false);
            connection.setConnectTimeout(5000);
            connection.setReadTimeout(20000);
            connection.setUseCaches(false);
            connection.setRequestMethod("POST");
            connection.setDoOutput(true);
            connection.setRequestProperty("Origin", origin);
            connection.setRequestProperty("X-GM-Request", "1");
            connection.setRequestProperty("Cookie", cookie);
            connection.setRequestProperty("Content-Type", "application/json");
            connection.setRequestProperty("Accept", BINARY_MIME);
            byte[] body = "{\"format\":\"file\"}".getBytes(StandardCharsets.UTF_8);
            connection.setFixedLengthStreamingMode(body.length);
            try (OutputStream output = connection.getOutputStream()) {
                output.write(body);
            }
            status = connection.getResponseCode();
            if (status != HttpURLConnection.HTTP_OK) {
                reply(source, id, status, null, 0, serverError(connection, status));
                return;
            }
            String type = connection.getContentType();
            if (type == null || !BINARY_MIME.equalsIgnoreCase(type.split(";", 2)[0].trim())) {
                reply(source, id, status, null, 0, "服务端返回的内容不是存档文件。");
                return;
            }
            long length = connection.getContentLengthLong();
            if (length > GmSaveDisk.MAX_BYTES) {
                reply(source, id, status, null, 0, "存档文件超过 16 MiB。");
                return;
            }
            String filename = GmSaveDisk.exportFilename(connection.getHeaderField("Content-Disposition"), uid);
            staged = File.createTempFile("gm-save-export-", ".part", context.getCacheDir());
            int bytes;
            try (InputStream input = connection.getInputStream(); OutputStream output = new FileOutputStream(staged)) {
                bytes = GmSaveDisk.copySave(input, output);
            }
            if (length >= 0 && length != bytes) {
                reply(source, id, status, null, 0, "保存失败，收到的存档文件不完整。");
                return;
            }
            String path = publishExport(staged, filename);
            reply(source, id, status, path, bytes, null);
        } catch (SocketTimeoutException error) {
            reply(source, id, status, null, 0, "保存存档超时，请检查服务端状态后重试。");
        } catch (IOException | RuntimeException error) {
            String message = error.getMessage();
            if (!"存档文件超过 16 MiB。".equals(message) && !"存档文件为空。".equals(message)) {
                message = status == HttpURLConnection.HTTP_OK
                        ? "保存存档失败，请检查手机存储空间和存储权限。"
                        : "无法连接本机 GM 服务，请重试。";
            }
            reply(source, id, status, null, 0, message);
        } finally {
            if (connection != null) {
                connection.disconnect();
            }
            if (staged != null) {
                staged.delete();
            }
            ui.post(() -> exporting = false);
        }
    }

    private static String serverError(HttpURLConnection connection, int status) {
        try (InputStream error = connection.getErrorStream()) {
            if (error != null) {
                ByteArrayOutputStream content = new ByteArrayOutputStream();
                byte[] buffer = new byte[1024];
                for (int read; content.size() < 4096
                        && (read = error.read(buffer, 0, Math.min(buffer.length, 4096 - content.size()))) != -1;) {
                    content.write(buffer, 0, read);
                }
                String message = new JSONObject(content.toString("UTF-8")).optString("error");
                if (!message.isEmpty()) {
                    return message;
                }
            }
        } catch (IOException | JSONException ignored) {
        }
        return status == 401 ? "GM 会话已失效，请重新登录。" : "生成存档失败（HTTP " + status + "）。";
    }

    private String publishExport(File source, String filename) throws IOException {
        File root = new File(Environment.getExternalStorageDirectory(), GmSaveDisk.DIRECTORY);
        try {
            File file = GmSaveDisk.publish(source, root, filename, (pending, destination) -> {
                try {
                    Os.rename(pending.getAbsolutePath(), destination.getAbsolutePath());
                } catch (ErrnoException error) {
                    throw new IOException("无法完成存档文件保存。", error);
                }
            });
            return "内部存储/" + GmSaveDisk.DIRECTORY + "/" + file.getName();
        } catch (IOException | SecurityException error) {
            if (Build.VERSION.SDK_INT < 29) {
                throw error;
            }
        }
        return publishDownload(source, filename);
    }

    private String publishDownload(File source, String filename) throws IOException {
        String folder = Environment.DIRECTORY_DOWNLOADS + "/" + GmSaveDisk.DIRECTORY;
        ContentValues values = new ContentValues();
        values.put(MediaStore.MediaColumns.DISPLAY_NAME, filename);
        values.put(MediaStore.MediaColumns.MIME_TYPE, BINARY_MIME);
        values.put(MediaStore.MediaColumns.RELATIVE_PATH, folder + "/");
        values.put(MediaStore.MediaColumns.IS_PENDING, 1);
        ContentResolver resolver = context.getContentResolver();
        Uri destination = resolver.insert(MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY), values);
        if (destination == null) {
            throw new IOException("无法创建下载文件。");
        }
        boolean published = false;
        try {
            try (InputStream input = new FileInputStream(source); OutputStream output = resolver.openOutputStream(destination)) {
                if (output == null) {
                    throw new IOException("无法写入下载文件。");
                }
                GmSaveDisk.copySave(input, output);
            }
            values.clear();
            values.put(MediaStore.MediaColumns.IS_PENDING, 0);
            if (resolver.update(destination, values, null, null) != 1) {
                throw new IOException("无法完成存档文件保存。");
            }
            published = true;
        } finally {
            if (!published) {
                resolver.delete(destination, null, null);
            }
        }
        String path = "内部存储/" + folder;
        try (Cursor cursor = resolver.query(destination, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (cursor != null && cursor.moveToFirst() && cursor.getString(0) != null) {
                return path + "/" + cursor.getString(0);
            }
        } catch (RuntimeException ignored) {
        }
        return path;
    }

    private void reply(WebMessagePort target, int id, int status, String path, int bytes, String error) {
        ui.post(() -> {
            if (target != port) {
                return;
            }
            try {
                JSONObject result = new JSONObject();
                result.put("id", id);
                result.put("status", status);
                result.put("path", path);
                result.put("bytes", bytes);
                result.put("error", error);
                target.postMessage(new WebMessage(result.toString()));
            } catch (JSONException | IllegalStateException ignored) {
            }
        });
    }

    boolean openChooser(ValueCallback<Uri[]> callback, WebChromeClient.FileChooserParams params) {
        if (chooser != null || trustedOrigin(webView.getUrl()) == null
                || params.getMode() != WebChromeClient.FileChooserParams.MODE_OPEN) {
            callback.onReceiveValue(null);
            return true;
        }
        chooser = callback;
        ResultReceiver receiver = new ResultReceiver(ui) {
            @Override
            protected void onReceiveResult(int code, Bundle data) {
                if (code == GmSaveFilePickerActivity.PICKER_OPENED) {
                    if (chooser == callback) {
                        pickerOpened = true;
                        if (pickerVisibility != null) {
                            pickerVisibility.accept(true);
                        }
                    }
                    return;
                }
                File file = cachedSelection(data);
                if (chooser != callback) {
                    GmSaveDisk.deletePickerFile(file);
                    return;
                }
                String error = data == null ? null : data.getString(GmSaveFilePickerActivity.ERROR);
                if (code == Activity.RESULT_OK && file == null) {
                    error = "读取所选存档失败，请重新选择。";
                }
                finishChooser(file, error);
            }
        };
        Intent intent = new Intent(context, GmSaveFilePickerActivity.class)
                .putExtra(GmSaveFilePickerActivity.RECEIVER, receiver);
        if (!(context instanceof Activity)) {
            intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        }
        try {
            context.startActivity(intent);
            ui.postDelayed(() -> {
                if (chooser == callback && !pickerOpened) {
                    finishChooser(null, "安卓文件选择器未打开，请重试。");
                }
            }, 6000);
        } catch (RuntimeException error) {
            finishChooser(null, "无法打开安卓文件选择器。");
        }
        return true;
    }

    private File cachedSelection(Bundle data) {
        String path = data == null ? null : data.getString(GmSaveFilePickerActivity.PATH);
        if (path == null) {
            return null;
        }
        try {
            File cache = new File(context.getCacheDir(), GmSaveDisk.PICKER_CACHE).getCanonicalFile();
            File file = new File(path).getCanonicalFile();
            File directory = file.getParentFile();
            if (directory != null && cache.equals(directory.getParentFile()) && file.isFile()) {
                return file;
            }
        } catch (IOException ignored) {
        }
        return null;
    }

    private void finishChooser(File file, String error) {
        ValueCallback<Uri[]> callback = chooser;
        chooser = null;
        if (pickerOpened) {
            pickerOpened = false;
            if (pickerVisibility != null) {
                pickerVisibility.accept(false);
            }
        }
        if (file != null) {
            GmSaveDisk.deletePickerFile(selectedFile);
            selectedFile = file;
        }
        if (callback != null) {
            // The proxy has already copied the approved document into our private cache.
            callback.onReceiveValue(file == null ? null : new Uri[]{Uri.fromFile(file)});
        }
        if (error != null) {
            Toast.makeText(context, error, Toast.LENGTH_LONG).show();
        }
    }
}
