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
