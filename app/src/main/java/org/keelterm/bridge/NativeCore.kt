package org.keelterm.bridge

/** Loaded only in the private :keelcore service process. */
object NativeCore {
    init { System.loadLibrary("keelterm"); System.loadLibrary("keel_jni") }
    @JvmStatic external fun start(dataDir: String): String
    @JvmStatic external fun stop(): String
}
