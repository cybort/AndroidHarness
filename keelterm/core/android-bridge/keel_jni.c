#include <jni.h>
#include "libkeelterm.h"
JNIEXPORT jstring JNICALL Java_org_keelterm_bridge_NativeCore_start(JNIEnv *env,jclass cls,jstring dir) {
    (void)cls;
    if (!dir) return (*env)->NewStringUTF(env,"{\"error\":\"data directory required\"}");
    const char *path=(*env)->GetStringUTFChars(env,dir,NULL);
    if (!path) return NULL;
    char *result=KeelStart((char*)path);
    (*env)->ReleaseStringUTFChars(env,dir,path);
    jstring out=(*env)->NewStringUTF(env,result);
    KeelFree(result);
    return out;
}
JNIEXPORT jstring JNICALL Java_org_keelterm_bridge_NativeCore_stop(JNIEnv *env,jclass cls) {
    (void)cls;
    char *result=KeelStop();
    jstring out=(*env)->NewStringUTF(env,result);
    KeelFree(result);
    return out;
}

#include <stdint.h>
#include <stdlib.h>
#include <pthread.h>
#include <string.h>

static pthread_mutex_t saf_lock = PTHREAD_MUTEX_INITIALIZER;
static JavaVM *saf_vm;
static jobject saf_resolver;
static jmethodID saf_method;

static char *resolve_saf(const char *data, uintptr_t len) {
    JNIEnv *env = NULL;
    jint status = (*saf_vm)->GetEnv(saf_vm, (void **)&env, JNI_VERSION_1_6);
    int attached = status == JNI_EDETACHED;
    if (attached && (*saf_vm)->AttachCurrentThread(saf_vm, &env, NULL) != JNI_OK) return NULL;
    if (env == NULL) return NULL;
    pthread_mutex_lock(&saf_lock);
    jobject resolver = (*env)->NewLocalRef(env, saf_resolver);
    jmethodID method = saf_method;
    pthread_mutex_unlock(&saf_lock);
    char *result = NULL;
    jbyteArray input = NULL, output = NULL;
    if (resolver == NULL || len > 16384) goto done;
    input = (*env)->NewByteArray(env, (jsize)len);
    if (input == NULL) goto done;
    (*env)->SetByteArrayRegion(env, input, 0, (jsize)len, (const jbyte *)data);
    if ((*env)->ExceptionCheck(env)) goto done;
    output = (jbyteArray)(*env)->CallObjectMethod(env, resolver, method, input);
    if ((*env)->ExceptionCheck(env) || output == NULL) goto done;
    jsize outlen = (*env)->GetArrayLength(env, output);
    if (outlen > 16384) goto done;
    result = malloc((size_t)outlen + 1);
    if (result == NULL) goto done;
    (*env)->GetByteArrayRegion(env, output, 0, outlen, (jbyte *)result);
    result[outlen] = 0;
done:
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        free(result);
        result = NULL;
    }
    if (output != NULL) (*env)->DeleteLocalRef(env, output);
    if (input != NULL) (*env)->DeleteLocalRef(env, input);
    if (resolver != NULL) (*env)->DeleteLocalRef(env, resolver);
    if (attached) (*saf_vm)->DetachCurrentThread(saf_vm);
    return result;
}

JNIEXPORT void JNICALL Java_org_keelterm_bridge_NativeCore_installSaf(JNIEnv *env,jclass cls,jobject resolver) {
    (void)cls;
    jobject ref = NULL;
    jmethodID method = NULL;
    JavaVM *vm = NULL;
    if ((*env)->GetJavaVM(env, &vm) != JNI_OK) return;
    if (resolver != NULL) {
        jclass cls = (*env)->GetObjectClass(env, resolver);
        method = (*env)->GetMethodID(env, cls, "resolve", "([B)[B");
        if (method == NULL) return;
        ref = (*env)->NewGlobalRef(env, resolver);
        if (ref == NULL) return;
    }
    pthread_mutex_lock(&saf_lock);
    if (saf_vm == NULL) saf_vm = vm;
    jobject old = saf_resolver;
    saf_resolver = ref;
    saf_method = method;
    pthread_mutex_unlock(&saf_lock);
    if (old != NULL) (*env)->DeleteGlobalRef(env, old);
    KeelInstallSaf(resolver == NULL ? NULL : (void *)resolve_saf);
}

JNIEXPORT jstring JNICALL Java_org_keelterm_bridge_NativeCore_safWorkspaces(JNIEnv *env,jclass cls) {
    (void)cls;
    char *result = KeelSafWorkspaceList();
    // Convert via Java UTF-8 to preserve non-BMP workspace names.
    size_t len = strlen(result);
    jbyteArray bytes = (*env)->NewByteArray(env, (jsize)len);
    if (bytes != NULL) (*env)->SetByteArrayRegion(env, bytes, 0, (jsize)len, (const jbyte *)result);
    KeelFree(result);
    if ((*env)->ExceptionCheck(env) || bytes == NULL) return NULL;
    jclass string = (*env)->FindClass(env, "java/lang/String");
    if (string == NULL) return NULL;
    jmethodID ctor = (*env)->GetMethodID(env, string, "<init>", "([BLjava/lang/String;)V");
    if (ctor == NULL) return NULL;
    jstring encoding = (*env)->NewStringUTF(env, "UTF-8");
    if (encoding == NULL) return NULL;
    return (jstring)(*env)->NewObject(env, string, ctor, bytes, encoding);
}

JNIEXPORT jboolean JNICALL Java_org_keelterm_bridge_NativeCore_checkSafOperation(JNIEnv *env,jclass cls,jstring id) {
    (void)cls;
    if (id == NULL) return JNI_FALSE;
    const char *key = (*env)->GetStringUTFChars(env,id,NULL);
    if (key == NULL) return JNI_FALSE;
    int result = KeelSafCheck((char *)key);
    (*env)->ReleaseStringUTFChars(env,id,key);
    return result ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jboolean JNICALL Java_org_keelterm_bridge_NativeCore_useSafDescriptor(JNIEnv *env,jclass cls,jstring id,jint fd) {
    (void)cls;
    if (id == NULL) return JNI_FALSE;
    const char *key = (*env)->GetStringUTFChars(env,id,NULL);
    if (key == NULL) return JNI_FALSE;
    int result = KeelSafUseFD((char *)key, fd);
    (*env)->ReleaseStringUTFChars(env,id,key);
    return result ? JNI_TRUE : JNI_FALSE;
}
