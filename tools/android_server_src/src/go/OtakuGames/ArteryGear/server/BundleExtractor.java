package go.OtakuGames.ArteryGear.server;

import android.content.Context;
import android.os.Environment;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;

public final class BundleExtractor {
    private static final String BUNDLE_ASSET = "server_bundle.zip";
    private static final String MARKER_FILE = "bundle_version.txt";
    private static final String BUNDLE_VERSION_ENTRY = "BUNDLE_VERSION";
    private static final String LAYER_VERSIONS_ENTRY = "LAYER_VERSIONS";
    private static final String LAYER_CONFIG = "config";
    private static final String LAYER_ICONS = "icons";
    private static final String LAYER_CDN = "cdn";
    private static final String LAYER_SHARED = "shared";
    private static final String BUNDLE_SUBDIR = "agf_server";

    public interface LogSink {
        void log(String line);
    }

    public static final class CdnResolution {
        public final File dir;
        public final File stubDir;
        public final File externalDir;
        public final List<File> archiveDirs;
        public final int zipCount;
        public final long zipTotalBytes;
        public final boolean isExternal;
        public final String version;

        CdnResolution(
                File dir,
                File stubDir,
                File externalDir,
                List<File> archiveDirs,
                int zipCount,
                long zipTotalBytes,
                boolean isExternal,
                String version) {
            this.dir = dir;
            this.stubDir = stubDir;
            this.externalDir = externalDir;
            this.archiveDirs = archiveDirs;
            this.zipCount = zipCount;
            this.zipTotalBytes = zipTotalBytes;
            this.isExternal = isExternal;
            this.version = version;
        }
    }

    public static final class ArchiveDiscovery {
        public final List<File> archiveDirs;
        public final int zipCount;
        public final long totalBytes;

        ArchiveDiscovery(List<File> archiveDirs, int zipCount, long totalBytes) {
            this.archiveDirs = archiveDirs;
            this.zipCount = zipCount;
            this.totalBytes = totalBytes;
        }
    }

    private BundleExtractor() {}

    public static File getServerRoot(Context ctx) {
        return new File(ctx.getFilesDir(), BUNDLE_SUBDIR);
    }

    public static File getStubCdnDir(Context ctx) {
        return new File(getServerRoot(ctx), "cdn_stub/go.OtakuGames.ArteryGear.bilibili");
    }

    private static boolean isProtectedUserPath(String relPath) {
        String p = relPath.replace('\\', '/');
        while (p.startsWith("/")) {
            p = p.substring(1);
        }
        if (p.equals("data/agf_save.db")
                || p.startsWith("data/agf_save.db-")
                || p.startsWith("data/agf_save.shards/")
                || p.equals("data/gm/password.json")
                || p.equals("data/gm/operations.json")
                || p.equals("data/gm/audit.jsonl")
                || p.startsWith("data/gm/backups/")
                || p.startsWith("logs/")
                || p.startsWith("tmp/")) {
            return true;
        }
        return false;
    }

    private static final class BundleMetadata {
        final String bundleVersion;
        final Map<String, String> layerVersions;

        BundleMetadata(String bundleVersion, Map<String, String> layerVersions) {
            this.bundleVersion = bundleVersion;
            this.layerVersions = layerVersions;
        }
    }

    private static BundleMetadata readBundleMetadataFromAsset(Context ctx) throws IOException {
        String bundleVer = "";
        Map<String, String> layers = new HashMap<>();
        try (InputStream raw = ctx.getAssets().open(BUNDLE_ASSET);
             ZipInputStream zis = new ZipInputStream(new BufferedInputStream(raw, 65536))) {
            ZipEntry entry;
            int scanned = 0;
            while ((entry = zis.getNextEntry()) != null) {
                scanned++;
                String name = entry.getName();
                if (BUNDLE_VERSION_ENTRY.equals(name)) {
                    bundleVer = readStreamUtf8(zis).trim();
                } else if (LAYER_VERSIONS_ENTRY.equals(name)) {
                    String body = readStreamUtf8(zis);
                    for (String line : body.split("\n")) {
                        String trimmed = line.trim();
                        int eq = trimmed.indexOf('=');
                        if (eq > 0 && eq < trimmed.length() - 1) {
                            layers.put(trimmed.substring(0, eq).trim(), trimmed.substring(eq + 1).trim());
                        }
                    }
                }
                if (!bundleVer.isEmpty() && (!layers.isEmpty() || scanned >= 8)) {
                    break;
                }
            }
        }
        return new BundleMetadata(bundleVer, layers);
    }

    private static File layerMarkerFile(File root, String layer) {
        return new File(root, "layer_" + layer + "_version.txt");
    }

    private static boolean needsLayerExtract(File root, String layer, Map<String, String> layerVersions, File sentinel) {
        if (!sentinel.isFile()) {
            return true;
        }
        if (layerVersions.isEmpty()) {
            return true;
        }
        String target = layerVersions.get(layer);
        if (target == null || target.isEmpty()) {
            return true;
        }
        String disk = readSmallFileUtf8(layerMarkerFile(root, layer));
        return !target.equals(disk);
    }

    private static String classifyEntryLayer(String normPath) {
        if ("data/gm/icons.zip".equals(normPath) || normPath.startsWith("data/gm/icons/")) {
            return LAYER_ICONS;
        }
        if (normPath.startsWith("data/config/")) {
            return LAYER_CONFIG;
        }
        if (normPath.startsWith("cdn_stub/go.OtakuGames.ArteryGear.bilibili/files/UnityCache/Shared/")) {
            return LAYER_SHARED;
        }
        if (normPath.startsWith("cdn_stub/go.OtakuGames.ArteryGear.bilibili/files/ag_game/")) {
            return LAYER_CDN;
        }
        return "";
    }

    private static boolean shouldExtractEntry(
            String layer, boolean exCfg, boolean exIcons, boolean exCdn, boolean exShared) {
        if (LAYER_CONFIG.equals(layer)) {
            return exCfg;
        }
        if (LAYER_ICONS.equals(layer)) {
            return exIcons;
        }
        if (LAYER_CDN.equals(layer)) {
            return exCdn;
        }
        if (LAYER_SHARED.equals(layer)) {
            return exShared;
        }
        return true;
    }

    private static void writeSmallFileUtf8(File f, String content) throws IOException {
        try (FileOutputStream fos = new FileOutputStream(f, false)) {
            fos.write((content + "\n").getBytes(StandardCharsets.UTF_8));
        }
    }

    private static String readSmallFileUtf8(File f) {
        if (f == null || !f.isFile()) {
            return "";
        }
        try (FileInputStream fis = new FileInputStream(f)) {
            return readStreamUtf8(fis).trim();
        } catch (IOException ignored) {
            return "";
        }
    }

    private static String readStreamUtf8(InputStream in) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[4096];
        int n;
        while ((n = in.read(buf)) != -1) {
            out.write(buf, 0, n);
            if (out.size() > 64 * 1024) {
                break;
            }
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
    }

    public static synchronized void ensureExtracted(Context ctx, LogSink sink) throws IOException {
        File root = getServerRoot(ctx);
        File marker = new File(root, MARKER_FILE);
        File sentinelCfg = new File(root, "data/config/ArmorgirlData_Xls.json");
        File sentinelIcons = new File(root, "data/gm/icons.zip");
        File sentinelStub = new File(getStubCdnDir(ctx), "files/ag_game/version");
        File sentinelShared = new File(getStubCdnDir(ctx), "files/UnityCache/Shared/__info");

        BundleMetadata meta = readBundleMetadataFromAsset(ctx);
        String assetVer = meta.bundleVersion;
        String diskVer = readSmallFileUtf8(marker);

        boolean fastOk = !assetVer.isEmpty()
                && assetVer.equals(diskVer)
                && sentinelCfg.isFile()
                && sentinelIcons.isFile()
                && sentinelStub.isFile()
                && sentinelShared.isFile();

        if (fastOk) {
            ensureRuntimeDirs(root);
            return;
        }

        boolean exCfg = needsLayerExtract(root, LAYER_CONFIG, meta.layerVersions, sentinelCfg);
        boolean exIcons = needsLayerExtract(root, LAYER_ICONS, meta.layerVersions, sentinelIcons);
        boolean exCdn = needsLayerExtract(root, LAYER_CDN, meta.layerVersions, sentinelStub);
        boolean exShared = needsLayerExtract(root, LAYER_SHARED, meta.layerVersions, sentinelShared);

        if (!exCfg && !exIcons && !exCdn && !exShared) {
            if (!root.exists() && !root.mkdirs()) {
                throw new IOException("无法创建服务端目录: " + root.getAbsolutePath());
            }
            ensureRuntimeDirs(root);
            writeSmallFileUtf8(marker, assetVer);
            if (sink != null) {
                sink.log("[BUNDLE] 配表与图标层均未变化，跳过解压 (" + assetVer + ")");
            }
            return;
        }

        if (sink != null) {
            sink.log("[BUNDLE] 正在按层更新服务端资源 (" + assetVer
                    + " | 配置=" + (exCfg ? "更新" : "跳过")
                    + " 图标=" + (exIcons ? "更新" : "跳过")
                    + " 热更=" + (exCdn ? "更新" : "跳过")
                    + " 图集=" + (exShared ? "更新" : "跳过") + ")...");
        }
        if (!root.exists() && !root.mkdirs()) {
            throw new IOException("无法创建服务端目录: " + root.getAbsolutePath());
        }

        String rootCanonical = root.getCanonicalPath();
        int count = 0;
        int skipped = 0;
        byte[] buf = new byte[65536];
        try (InputStream raw = ctx.getAssets().open(BUNDLE_ASSET);
             ZipInputStream zis = new ZipInputStream(new BufferedInputStream(raw, 65536))) {
            ZipEntry entry;
            while ((entry = zis.getNextEntry()) != null) {
                String name = entry.getName();
                if (name == null || name.isEmpty()
                        || BUNDLE_VERSION_ENTRY.equals(name)
                        || LAYER_VERSIONS_ENTRY.equals(name)) {
                    continue;
                }
                String norm = name.replace('\\', '/');
                while (norm.startsWith("/")) {
                    norm = norm.substring(1);
                }
                if (norm.isEmpty() || norm.contains("..")) {
                    continue;
                }
                if (isProtectedUserPath(norm)) {
                    continue;
                }
                String layer = classifyEntryLayer(norm);
                if (!shouldExtractEntry(layer, exCfg, exIcons, exCdn, exShared)) {
                    skipped++;
                    continue;
                }
                File outFile = new File(root, norm);
                String outCanonical = outFile.getCanonicalPath();
                if (!outCanonical.startsWith(rootCanonical + File.separator) && !outCanonical.equals(rootCanonical)) {
                    throw new IOException("非法压缩包路径: " + norm);
                }
                if (entry.isDirectory()) {
                    if (!outFile.exists() && !outFile.mkdirs()) {
                        throw new IOException("无法创建目录: " + outFile);
                    }
                    continue;
                }
                File parent = outFile.getParentFile();
                if (parent != null && !parent.exists() && !parent.mkdirs()) {
                    throw new IOException("无法创建父目录: " + parent);
                }
                try (FileOutputStream fos = new FileOutputStream(outFile, false)) {
                    int n;
                    while ((n = zis.read(buf)) != -1) {
                        fos.write(buf, 0, n);
                    }
                }
                count++;
            }
        }

        ensureRuntimeDirs(root);
        // After data/gm/icons.zip is cleanly extracted, remove legacy loose data/gm/icons/ files to reclaim flash space.
        if (exIcons && sentinelIcons.isFile() && sentinelIcons.length() > 1024) {
            cleanupLegacyLooseIconsDir(new File(root, "data/gm/icons"));
        }
        if (!meta.layerVersions.isEmpty()) {
            if (exCfg && meta.layerVersions.containsKey(LAYER_CONFIG)) {
                writeSmallFileUtf8(layerMarkerFile(root, LAYER_CONFIG), meta.layerVersions.get(LAYER_CONFIG));
            }
            if (exIcons && meta.layerVersions.containsKey(LAYER_ICONS)) {
                writeSmallFileUtf8(layerMarkerFile(root, LAYER_ICONS), meta.layerVersions.get(LAYER_ICONS));
            }
            if (exCdn && meta.layerVersions.containsKey(LAYER_CDN)) {
                writeSmallFileUtf8(layerMarkerFile(root, LAYER_CDN), meta.layerVersions.get(LAYER_CDN));
            }
            if (exShared && meta.layerVersions.containsKey(LAYER_SHARED)) {
                writeSmallFileUtf8(layerMarkerFile(root, LAYER_SHARED), meta.layerVersions.get(LAYER_SHARED));
            }
        }
        writeSmallFileUtf8(marker, assetVer);
        if (sink != null) {
            sink.log("[BUNDLE] 资源更新完成：写入 " + count + " 个文件，跳过未变更层 " + skipped
                    + " 个文件（已保护存档与 GM 配置不被覆盖）");
        }
    }

    private static void cleanupLegacyLooseIconsDir(File iconsDir) {
        if (iconsDir == null || !iconsDir.isDirectory()) {
            return;
        }
        File[] files = iconsDir.listFiles();
        if (files != null) {
            for (File f : files) {
                if (f != null && f.isFile()) {
                    String name = f.getName().toLowerCase(Locale.US);
                    if ("manifest.json".equals(name) || name.endsWith(".webp") || name.endsWith(".png")) {
                        //noinspection ResultOfMethodCallIgnored
                        f.delete();
                    }
                }
            }
        }
        File[] remaining = iconsDir.listFiles();
        if (remaining != null && remaining.length == 0) {
            //noinspection ResultOfMethodCallIgnored
            iconsDir.delete();
        }
    }

    private static void ensureRuntimeDirs(File root) {
        new File(root, "data").mkdirs();
        new File(root, "data/gm").mkdirs();
        new File(root, "data/gm/backups").mkdirs();
        new File(root, "logs").mkdirs();
        new File(root, "tmp").mkdirs();
    }

    private static List<File> externalBaseRoots(Context ctx) {
        List<File> roots = new ArrayList<>();
        roots.add(new File("/sdcard/AGFServer"));
        File ext = Environment.getExternalStorageDirectory();
        if (ext != null) {
            roots.add(new File(ext, "AGFServer"));
        }
        if (ctx != null) {
            try {
                File appExt = ctx.getExternalFilesDir(null);
                if (appExt != null) {
                    roots.add(new File(appExt, "AGFServer"));
                }
            } catch (Throwable ignored) {
            }
        }
        return roots;
    }

    public static String getAppExternalBaseHintPath(Context ctx) {
        if (ctx == null) {
            return "";
        }
        try {
            File appExt = ctx.getExternalFilesDir(null);
            if (appExt != null) {
                return new File(appExt, "AGFServer").getAbsolutePath();
            }
        } catch (Throwable ignored) {
        }
        return "";
    }

    public static File findExternalCdnDir() {
        return findExternalCdnDir(null);
    }

    public static File findExternalCdnDir(Context ctx) {
        List<File> candidates = new ArrayList<>();
        for (File base : externalBaseRoots(ctx)) {
            candidates.add(new File(base, "cdn/go.OtakuGames.ArteryGear.bilibili"));
            candidates.add(new File(base, "cdn"));
        }
        for (File dir : candidates) {
            File verFile = new File(dir, "files/ag_game/version");
            if (verFile.isFile() && verFile.canRead()) {
                return dir;
            }
        }
        return null;
    }

    public static File findDoubleNestedCdnDir() {
        return findDoubleNestedCdnDir(null);
    }

    public static File findDoubleNestedCdnDir(Context ctx) {
        List<File> bad = new ArrayList<>();
        for (File base : externalBaseRoots(ctx)) {
            bad.add(new File(base, "cdn/cdn/go.OtakuGames.ArteryGear.bilibili"));
            bad.add(new File(base, "AGFServer/cdn/go.OtakuGames.ArteryGear.bilibili"));
        }
        for (File d : bad) {
            if (new File(d, "files/ag_game/version").isFile()) {
                return d;
            }
        }
        return null;
    }

    public static ArchiveDiscovery findExternalArchives() {
        return findExternalArchives(null);
    }

    public static ArchiveDiscovery findExternalArchives(Context ctx) {
        List<File> candidates = new ArrayList<>();
        for (File base : externalBaseRoots(ctx)) {
            candidates.add(base);
            candidates.add(new File(base, "cdn"));
            candidates.add(new File(base, "cdn/go.OtakuGames.ArteryGear.bilibili"));
        }

        List<File> activeDirs = new ArrayList<>();
        List<String> seenDirs = new ArrayList<>();
        List<String> seenZips = new ArrayList<>();
        int count = 0;
        long total = 0L;

        for (File dir : candidates) {
            if (dir == null || !dir.isDirectory() || !dir.canRead()) {
                continue;
            }
            String canonicalDir;
            try {
                canonicalDir = dir.getCanonicalPath();
            } catch (IOException e) {
                canonicalDir = dir.getAbsolutePath();
            }
            if (seenDirs.contains(canonicalDir)) {
                continue;
            }
            seenDirs.add(canonicalDir);

            File[] files = dir.listFiles();
            if (files == null || files.length == 0) {
                continue;
            }
            boolean hasZip = false;
            for (File f : files) {
                if (f != null && f.isFile() && f.canRead()) {
                    String name = f.getName();
                    if (!name.startsWith(".") && name.toLowerCase(Locale.US).endsWith(".zip") && f.length() > 0) {
                        String zkey;
                        try {
                            zkey = f.getCanonicalPath();
                        } catch (IOException e) {
                            zkey = f.getAbsolutePath();
                        }
                        if (!seenZips.contains(zkey)) {
                            seenZips.add(zkey);
                            count++;
                            total += f.length();
                            hasZip = true;
                        }
                    }
                }
            }
            if (hasZip) {
                activeDirs.add(dir);
            }
        }
        return new ArchiveDiscovery(activeDirs, count, total);
    }

    public static CdnResolution resolveCdnDir(Context ctx) {
        File stub = getStubCdnDir(ctx);
        File ext = findExternalCdnDir(ctx);
        ArchiveDiscovery arch = findExternalArchives(ctx);

        String ver = readSmallFileUtf8(new File(stub, "files/ag_game/version"));
        if (ver.isEmpty() && ext != null) {
            ver = readSmallFileUtf8(new File(ext, "files/ag_game/version"));
        }
        boolean hasExternal = (ext != null) || (arch.zipCount > 0);
        return new CdnResolution(
                stub,
                stub,
                ext,
                arch.archiveDirs,
                arch.zipCount,
                arch.totalBytes,
                hasExternal,
                ver);
    }

    public static String syncHotfixToExternalCdn(Context ctx, File externalCdnRoot) throws IOException {
        if (externalCdnRoot == null) {
            throw new IOException("未检测到外置 CDN 目录");
        }
        File srcAgGame = new File(getStubCdnDir(ctx), "files/ag_game");
        File dstAgGame = new File(externalCdnRoot, "files/ag_game");
        if (!new File(srcAgGame, "version").isFile() || !new File(srcAgGame, "files").isFile()) {
            throw new IOException("内置热更骨架尚未解压，请先启动一次服务端或重试");
        }
        if (!dstAgGame.isDirectory()) {
            throw new IOException("外置 CDN 目录结构无效: " + dstAgGame.getAbsolutePath());
        }
        if (!dstAgGame.canWrite()) {
            throw new IOException("外置 CDN 目录不可写，请先点击「申请存储权限」并授予所有文件访问权限");
        }

        String stamp = new SimpleDateFormat("yyyyMMdd_HHmmss", Locale.US).format(new Date());
        File backupDir = new File(dstAgGame, ".hotfix_backup_" + stamp);
        int copied = 0;

        copied += backupAndCopyFile(new File(srcAgGame, "version"), new File(dstAgGame, "version"), new File(backupDir, "version"));
        copied += backupAndCopyFile(new File(srcAgGame, "files"), new File(dstAgGame, "files"), new File(backupDir, "files"));
        File[] rootFiles = srcAgGame.listFiles();
        if (rootFiles != null) {
            for (File rf : rootFiles) {
                String rname = rf.getName();
                if (rf.isFile() && !"version".equals(rname) && !"files".equals(rname)) {
                    copied += backupAndCopyFile(rf, new File(dstAgGame, rname), new File(backupDir, rname));
                }
            }
        }

        File srcData = new File(srcAgGame, "Data");
        File dstData = new File(dstAgGame, "Data");
        if (srcData.isDirectory()) {
            if (!dstData.exists() && !dstData.mkdirs()) {
                throw new IOException("无法创建外置 CDN Data 目录: " + dstData.getAbsolutePath());
            }
            File[] scripts = srcData.listFiles();
            if (scripts != null) {
                for (File f : scripts) {
                    if (f.isFile()) {
                        File target = new File(dstData, f.getName());
                        File bak = new File(backupDir, "Data/" + f.getName());
                        copied += backupAndCopyFile(f, target, bak);
                    }
                }
            }
        }
        String newVer = readSmallFileUtf8(new File(dstAgGame, "version"));
        return "已同步 " + copied + " 个热更文件到外置 CDN（当前版本 " + newVer + "），旧文件已备份至 " + backupDir.getName();
    }

    private static int backupAndCopyFile(File src, File dst, File bak) throws IOException {
        if (!src.isFile()) {
            return 0;
        }
        if (dst.exists()) {
            File bakParent = bak.getParentFile();
            if (bakParent != null && !bakParent.exists()) {
                bakParent.mkdirs();
            }
            copyFile(dst, bak);
        }
        File parent = dst.getParentFile();
        if (parent != null && !parent.exists() && !parent.mkdirs()) {
            throw new IOException("无法创建目录: " + parent.getAbsolutePath());
        }
        File tmp = new File(parent, "." + dst.getName() + ".tmp");
        copyFile(src, tmp);
        if (dst.exists() && !dst.delete()) {
            tmp.delete();
            throw new IOException("无法覆盖文件: " + dst.getAbsolutePath());
        }
        if (!tmp.renameTo(dst)) {
            copyFile(tmp, dst);
            tmp.delete();
        }
        return 1;
    }

    private static void copyFile(File src, File dst) throws IOException {
        byte[] buf = new byte[65536];
        try (FileInputStream in = new FileInputStream(src);
             FileOutputStream out = new FileOutputStream(dst, false)) {
            int n;
            while ((n = in.read(buf)) != -1) {
                out.write(buf, 0, n);
            }
        }
    }
}
