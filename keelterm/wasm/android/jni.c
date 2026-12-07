#include <jni.h>
#include <string.h>
#include "libkeel_wazero.h"

JNIEXPORT jlong JNICALL Java_com_androidharness_app_keelterm_WazeroNative_newJob(JNIEnv *e,jobject self){return (jlong)WasmNewJob();}
JNIEXPORT void JNICALL Java_com_androidharness_app_keelterm_WazeroNative_cancelJob(JNIEnv *e,jobject self,jlong id){WasmCancel(id);}
JNIEXPORT void JNICALL Java_com_androidharness_app_keelterm_WazeroNative_releaseJob(JNIEnv *e,jobject self,jlong id){WasmRelease(id);}
JNIEXPORT jbyteArray JNICALL Java_com_androidharness_app_keelterm_WazeroNative_runJob(JNIEnv *e,jobject self,jlong id,jbyteArray wasm,jbyteArray request){
 if(!wasm||!request)return NULL;
 jsize n=(*e)->GetArrayLength(e,wasm), k=(*e)->GetArrayLength(e,request);
 if(n<8||n>8388608||k<2||k>524288)return NULL;
 jbyte *b=(*e)->GetByteArrayElements(e,wasm,NULL);if(!b)return NULL;
 jbyte *q=(*e)->GetByteArrayElements(e,request,NULL);
 if(!q){(*e)->ReleaseByteArrayElements(e,wasm,b,JNI_ABORT);return NULL;}
 char *s=WasmRun(id,b,n,q,k);
 (*e)->ReleaseByteArrayElements(e,request,q,JNI_ABORT);
 (*e)->ReleaseByteArrayElements(e,wasm,b,JNI_ABORT);
 if(!s)return NULL;
 size_t len=strlen(s);
 jbyteArray result=(*e)->NewByteArray(e,(jsize)len);
 if(result)(*e)->SetByteArrayRegion(e,result,0,(jsize)len,(const jbyte*)s);
 WasmFree(s);return result;
}
