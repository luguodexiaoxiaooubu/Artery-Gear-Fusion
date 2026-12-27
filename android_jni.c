//go:build android && cgo

#include <jni.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

extern void agfJniClearEnvStaging(void);
extern void agfJniStageEnvPair(char *pair);
extern int agfJniStartServer(void);
extern int agfJniStopServer(long long timeoutMs);
extern int agfJniIsRunning(void);
extern void agfJniTrimMemory(void);
extern char *agfJniGetVersion(void);
extern char *agfJniCheckUpdate(char *reqJson, int reqLen);
extern char *agfJniStageUpdate(char *reqJson, int reqLen);
extern char *agfJniCommitUpdate(char *reqJson, int reqLen);
extern void agfJniCancelUpdate(void);

static pthread_mutex_t g_jni_mu = PTHREAD_MUTEX_INITIALIZER;
static JavaVM *g_jvm = NULL;
static jclass g_native_server_cls = NULL;
static jmethodID g_on_log_bytes = NULL;
static jmethodID g_on_server_stopped_bytes = NULL;
static jmethodID g_on_update_progress_bytes = NULL;

static void agf_cache_callbacks(JNIEnv *env, jclass clazz) {
    if (env == NULL || clazz == NULL) {
        return;
    }
    pthread_mutex_lock(&g_jni_mu);
    if (g_native_server_cls == NULL) {
        g_native_server_cls = (jclass)(*env)->NewGlobalRef(env, clazz);
        if (g_native_server_cls != NULL) {
            g_on_log_bytes = (*env)->GetStaticMethodID(env, g_native_server_cls, "onLogBytes", "([B)V");
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
                g_on_log_bytes = NULL;
            }
            g_on_server_stopped_bytes = (*env)->GetStaticMethodID(
                env, g_native_server_cls, "onServerStoppedBytes", "(I[B)V");
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
                g_on_server_stopped_bytes = NULL;
            }
            g_on_update_progress_bytes = (*env)->GetStaticMethodID(
                env, g_native_server_cls, "onUpdateProgressBytes", "([B)V");
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
                g_on_update_progress_bytes = NULL;
            }
        }
    }
    pthread_mutex_unlock(&g_jni_mu);
}

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm, void *reserved) {
    (void)reserved;
    pthread_mutex_lock(&g_jni_mu);
    g_jvm = vm;
    pthread_mutex_unlock(&g_jni_mu);

    JNIEnv *env = NULL;
    if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK || env == NULL) {
        return JNI_VERSION_1_6;
    }
    jclass local_cls = (*env)->FindClass(env, "go/OtakuGames/ArteryGear/server/NativeServer");
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        return JNI_VERSION_1_6;
    }
    if (local_cls != NULL) {
        agf_cache_callbacks(env, local_cls);
        (*env)->DeleteLocalRef(env, local_cls);
    }
    return JNI_VERSION_1_6;
}

void *agf_jni_attach_current_thread(int *did_attach) {
    if (did_attach != NULL) {
        *did_attach = 0;
    }
    pthread_mutex_lock(&g_jni_mu);
    JavaVM *vm = g_jvm;
    pthread_mutex_unlock(&g_jni_mu);
    if (vm == NULL) {
        return NULL;
    }
    JNIEnv *env = NULL;
    jint rc = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    if (rc == JNI_OK && env != NULL) {
        return (void *)env;
    }
    if (rc == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) == JNI_OK && env != NULL) {
            if (did_attach != NULL) {
                *did_attach = 1;
            }
            return (void *)env;
        }
    }
    return NULL;
}

void agf_jni_detach_current_thread(int did_attach) {
    if (!did_attach) {
        return;
    }
    pthread_mutex_lock(&g_jni_mu);
    JavaVM *vm = g_jvm;
    pthread_mutex_unlock(&g_jni_mu);
    if (vm != NULL) {
        (*vm)->DetachCurrentThread(vm);
    }
}

void agf_jni_emit_log_bytes(void *env_ptr, const char *data, int len) {
    if (env_ptr == NULL || data == NULL || len <= 0) {
        return;
    }
    pthread_mutex_lock(&g_jni_mu);
    jclass cls = g_native_server_cls;
    jmethodID mid = g_on_log_bytes;
    pthread_mutex_unlock(&g_jni_mu);
    if (cls == NULL || mid == NULL) {
        return;
    }
    JNIEnv *env = (JNIEnv *)env_ptr;
    jbyteArray arr = (*env)->NewByteArray(env, (jsize)len);
    if (arr == NULL) {
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
        return;
    }
    (*env)->SetByteArrayRegion(env, arr, 0, (jsize)len, (const jbyte *)data);
    (*env)->CallStaticVoidMethod(env, cls, mid, arr);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    }
    (*env)->DeleteLocalRef(env, arr);
}

void agf_jni_notify_stopped(int exit_code, const char *err_msg, int err_len) {
    int did_attach = 0;
    JNIEnv *env = (JNIEnv *)agf_jni_attach_current_thread(&did_attach);
    if (env == NULL) {
        return;
    }
    pthread_mutex_lock(&g_jni_mu);
    jclass cls = g_native_server_cls;
    jmethodID mid = g_on_server_stopped_bytes;
    pthread_mutex_unlock(&g_jni_mu);
    if (cls != NULL && mid != NULL) {
        jbyteArray err_arr = NULL;
        if (err_msg != NULL && err_len > 0) {
            err_arr = (*env)->NewByteArray(env, (jsize)err_len);
            if (err_arr != NULL) {
                (*env)->SetByteArrayRegion(env, err_arr, 0, (jsize)err_len, (const jbyte *)err_msg);
            } else if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
            }
        }
        (*env)->CallStaticVoidMethod(env, cls, mid, (jint)exit_code, err_arr);
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
        if (err_arr != NULL) {
            (*env)->DeleteLocalRef(env, err_arr);
        }
    }
    agf_jni_detach_current_thread(did_attach);
}

void agf_jni_emit_update_progress_bytes(const char *data, int len) {
    if (data == NULL || len <= 0) {
        return;
    }
    int did_attach = 0;
    JNIEnv *env = (JNIEnv *)agf_jni_attach_current_thread(&did_attach);
    if (env == NULL) {
        return;
    }
    pthread_mutex_lock(&g_jni_mu);
    jclass cls = g_native_server_cls;
    jmethodID mid = g_on_update_progress_bytes;
    pthread_mutex_unlock(&g_jni_mu);
    if (cls != NULL && mid != NULL) {
        jbyteArray arr = (*env)->NewByteArray(env, (jsize)len);
        if (arr != NULL) {
            (*env)->SetByteArrayRegion(env, arr, 0, (jsize)len, (const jbyte *)data);
            (*env)->CallStaticVoidMethod(env, cls, mid, arr);
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
            }
            (*env)->DeleteLocalRef(env, arr);
        } else if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
    }
    agf_jni_detach_current_thread(did_attach);
}

static jbyteArray agf_jni_call_json_bytes(
    JNIEnv *env, jclass clazz, jbyteArray reqBytes,
    char *(*fn)(char *, int)) {
    if (env != NULL) {
        pthread_mutex_lock(&g_jni_mu);
        int need_vm = (g_jvm == NULL);
        pthread_mutex_unlock(&g_jni_mu);
        if (need_vm) {
            JavaVM *vm = NULL;
            if ((*env)->GetJavaVM(env, &vm) == JNI_OK && vm != NULL) {
                pthread_mutex_lock(&g_jni_mu);
                if (g_jvm == NULL) {
                    g_jvm = vm;
                }
                pthread_mutex_unlock(&g_jni_mu);
            }
        }
    }
    agf_cache_callbacks(env, clazz);

    jbyte *reqPtr = NULL;
    jsize reqLen = 0;
    if (reqBytes != NULL) {
        reqLen = (*env)->GetArrayLength(env, reqBytes);
        if (reqLen > 0) {
            reqPtr = (*env)->GetByteArrayElements(env, reqBytes, NULL);
        }
    }
    char *resp = fn((char *)reqPtr, (int)reqLen);
    if (reqPtr != NULL) {
        (*env)->ReleaseByteArrayElements(env, reqBytes, reqPtr, JNI_ABORT);
    }
    if (resp == NULL) {
        return NULL;
    }
    size_t respLen = strlen(resp);
    jbyteArray out = (*env)->NewByteArray(env, (jsize)respLen);
    if (out != NULL) {
        (*env)->SetByteArrayRegion(env, out, 0, (jsize)respLen, (const jbyte *)resp);
    } else if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    }
    free(resp);
    return out;
}

JNIEXPORT jint JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStart(
    JNIEnv *env, jclass clazz, jobjectArray envPairs) {
    if (env != NULL) {
        pthread_mutex_lock(&g_jni_mu);
        int need_vm = (g_jvm == NULL);
        pthread_mutex_unlock(&g_jni_mu);
        if (need_vm) {
            JavaVM *vm = NULL;
            if ((*env)->GetJavaVM(env, &vm) == JNI_OK && vm != NULL) {
                pthread_mutex_lock(&g_jni_mu);
                if (g_jvm == NULL) {
                    g_jvm = vm;
                }
                pthread_mutex_unlock(&g_jni_mu);
            }
        }
    }
    agf_cache_callbacks(env, clazz);
    agfJniClearEnvStaging();
    if (envPairs != NULL) {
        jsize count = (*env)->GetArrayLength(env, envPairs);
        for (jsize i = 0; i < count; i++) {
            jstring jpair = (jstring)(*env)->GetObjectArrayElement(env, envPairs, i);
            if (jpair == NULL) {
                continue;
            }
            const char *utf = (*env)->GetStringUTFChars(env, jpair, NULL);
            if (utf != NULL) {
                agfJniStageEnvPair((char *)utf);
                (*env)->ReleaseStringUTFChars(env, jpair, utf);
            }
            (*env)->DeleteLocalRef(env, jpair);
        }
    }
    return (jint)agfJniStartServer();
}

JNIEXPORT jboolean JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStop(
    JNIEnv *env, jclass clazz, jlong timeoutMs) {
    (void)env;
    (void)clazz;
    return agfJniStopServer((long long)timeoutMs) != 0 ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jboolean JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeIsRunning(
    JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    return agfJniIsRunning() != 0 ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeTrimMemory(
    JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    agfJniTrimMemory();
}

JNIEXPORT jstring JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeGetVersion(
    JNIEnv *env, jclass clazz) {
    (void)clazz;
    char *ver = agfJniGetVersion();
    if (ver == NULL) {
        return (*env)->NewStringUTF(env, "dev");
    }
    jstring res = (*env)->NewStringUTF(env, ver);
    free(ver);
    return res;
}

JNIEXPORT jbyteArray JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCheckUpdate(
    JNIEnv *env, jclass clazz, jbyteArray reqJsonUtf8) {
    return agf_jni_call_json_bytes(env, clazz, reqJsonUtf8, agfJniCheckUpdate);
}

JNIEXPORT jbyteArray JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStageUpdate(
    JNIEnv *env, jclass clazz, jbyteArray reqJsonUtf8) {
    return agf_jni_call_json_bytes(env, clazz, reqJsonUtf8, agfJniStageUpdate);
}

JNIEXPORT jbyteArray JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCommitUpdate(
    JNIEnv *env, jclass clazz, jbyteArray reqJsonUtf8) {
    return agf_jni_call_json_bytes(env, clazz, reqJsonUtf8, agfJniCommitUpdate);
}

JNIEXPORT void JNICALL
Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCancelUpdate(
    JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    agfJniCancelUpdate();
}
