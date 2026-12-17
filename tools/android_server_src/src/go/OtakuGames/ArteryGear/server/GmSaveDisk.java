package go.OtakuGames.ArteryGear.server;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

final class GmSaveDisk {
    static final int MAX_BYTES = 16 * 1024 * 1024;
    static final String DIRECTORY = "AGFServer";
    static final String PICKER_CACHE = "gm-save-picker";
    private static final Pattern EXPORT_FILENAME = Pattern.compile(
            "(?i)(?:^|;)\\s*filename\\s*=\\s*\"?([^\";]+)");

    private GmSaveDisk() {}

    interface FileReplacer {
        void replace(File source, File target) throws IOException;
    }

    static String exportFilename(String disposition, String uid) {
        String stem = "agf_save_" + uid;
        Matcher match = EXPORT_FILENAME.matcher(disposition == null ? "" : disposition);
        if (match.find()) {
            String filename = match.group(1).trim();
            if (filename.matches(Pattern.quote(stem) + "_[0-9]{8}\\.agfsave")) {
                return filename;
            }
        }
        return stem + ".agfsave";
    }

    static String importFilename(String name) {
        String cleaned = name == null ? "" : name.replaceAll("[\\\\/:*?\"<>|\\p{Cntrl}]", "_").trim();
        return cleaned.isEmpty() || cleaned.equals(".") || cleaned.equals("..") || cleaned.length() > 96
                ? "导入存档.agfsave" : cleaned;
    }

    static void ensureDirectory(File directory) throws IOException {
        if (!directory.isDirectory() && !directory.mkdirs() && !directory.isDirectory()) {
            throw new IOException("无法创建存档目录。");
        }
    }

    static int copySave(InputStream source, OutputStream target) throws IOException {
        byte[] buffer = new byte[32768];
        int total = 0;
        for (int read; (read = source.read(buffer)) != -1;) {
            total += read;
            if (total > MAX_BYTES) {
                throw new IOException("存档文件超过 16 MiB。");
            }
            target.write(buffer, 0, read);
        }
        if (total == 0) {
            throw new IOException("存档文件为空。");
        }
        return total;
    }

    static File publish(File source, File directory, String filename, FileReplacer replacer) throws IOException {
        ensureDirectory(directory);
        File pending = File.createTempFile(".agf-save-", ".part", directory);
        try {
            try (InputStream in = new FileInputStream(source); OutputStream out = new FileOutputStream(pending)) {
                copySave(in, out);
            }
            int extension = filename.lastIndexOf('.');
            for (int attempt = 1; attempt <= 1000; attempt++) {
                String candidate = attempt == 1 ? filename
                        : filename.substring(0, extension) + " (" + attempt + ")" + filename.substring(extension);
                File result = new File(directory, candidate);
                if (!result.createNewFile()) {
                    continue;
                }
                try {
                    replacer.replace(pending, result);
                    return result;
                } catch (IOException | RuntimeException error) {
                    result.delete();
                    throw error;
                }
            }
            throw new IOException("存档目录中有太多同名文件。");
        } finally {
            pending.delete();
        }
    }

    static void deletePickerFile(File file) {
        if (file != null) {
            file.delete();
            file.getParentFile().delete();
        }
    }
}
