package go.OtakuGames.ArteryGear.server;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Process;
import android.os.ResultReceiver;
import android.provider.DocumentsContract;
import android.provider.OpenableColumns;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.UUID;

public final class GmSaveFilePickerActivity extends Activity {
    static final String RECEIVER = "gmFilePickerReceiver";
    static final String PATH = "path";
    static final String ERROR = "error";
    static final int PICKER_OPENED = 1;
    private static final int OPEN_SAVE = 100;

    private ResultReceiver receiver;
    private boolean delivered;

    @Override
    @SuppressWarnings("deprecation")
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        receiver = getIntent().getParcelableExtra(RECEIVER);
        if (receiver == null) {
            finish();
            return;
        }
        if (savedInstanceState != null) {
            return;
        }
        Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT)
                .addCategory(Intent.CATEGORY_OPENABLE)
                .setType("*/*")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        if (Build.VERSION.SDK_INT >= 26) {
            File storage = Environment.getExternalStorageDirectory();
            String root = new File(storage, GmSaveDisk.DIRECTORY).isDirectory()
                    ? GmSaveDisk.DIRECTORY : Environment.DIRECTORY_DOWNLOADS;
            intent.putExtra(DocumentsContract.EXTRA_INITIAL_URI, DocumentsContract.buildDocumentUri(
                    "com.android.externalstorage.documents", "primary:" + root));
        }
        try {
            startActivityForResult(intent, OPEN_SAVE);
            receiver.send(PICKER_OPENED, null);
        } catch (ActivityNotFoundException | SecurityException error) {
            complete(null, "无法打开安卓文件选择器。");
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode != OPEN_SAVE) {
            return;
        }
        Uri uri = data == null ? null : data.getData();
        if (resultCode != RESULT_OK) {
            complete(null, null);
        } else if (uri == null || !"content".equals(uri.getScheme())
                || checkUriPermission(uri, Process.myPid(), Process.myUid(),
                Intent.FLAG_GRANT_READ_URI_PERMISSION) != PackageManager.PERMISSION_GRANTED) {
            complete(null, "安卓未授予读取所选文件的权限，请重新选择。");
        } else {
            new Thread(() -> cacheSelection(uri), "gm-save-picker").start();
        }
    }

    private void cacheSelection(Uri uri) {
        File directory = new File(new File(getCacheDir(), GmSaveDisk.PICKER_CACHE), UUID.randomUUID().toString());
        File cached = null;
        try {
            String name = null;
            try (Cursor cursor = getContentResolver().query(uri,
                    new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
                if (cursor != null && cursor.moveToFirst()) {
                    name = cursor.getString(0);
                }
            }
            GmSaveDisk.ensureDirectory(directory);
            cached = new File(directory, GmSaveDisk.importFilename(name));
            try (InputStream input = getContentResolver().openInputStream(uri);
                    OutputStream output = new FileOutputStream(cached)) {
                if (input == null) {
                    throw new IOException("无法打开所选存档文件。");
                }
                GmSaveDisk.copySave(input, output);
            }
            File result = cached;
            runOnUiThread(() -> complete(result, null));
        } catch (IOException | RuntimeException error) {
            GmSaveDisk.deletePickerFile(cached);
            directory.delete();
            String message = "读取所选存档失败，请确认文件可在手机上打开。";
            if ("存档文件超过 16 MiB。".equals(error.getMessage()) || "存档文件为空。".equals(error.getMessage())) {
                message = error.getMessage();
            }
            String feedback = message;
            runOnUiThread(() -> complete(null, feedback));
        }
    }

    private void complete(File cached, String message) {
        if (delivered || receiver == null || isFinishing()) {
            GmSaveDisk.deletePickerFile(cached);
            return;
        }
        delivered = true;
        Bundle result = new Bundle();
        if (cached != null) {
            result.putString(PATH, cached.getAbsolutePath());
        }
        if (message != null) {
            result.putString(ERROR, message);
        }
        receiver.send(cached == null ? RESULT_CANCELED : RESULT_OK, result);
        finish();
    }

    @Override
    protected void onDestroy() {
        if (isFinishing() && !delivered && receiver != null) {
            delivered = true;
            receiver.send(RESULT_CANCELED, null);
        }
        super.onDestroy();
    }
}
