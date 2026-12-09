package org.keelterm.bridge

/** Loaded only in the private :keelcore service process. */
object NativeCore {
    init { System.loadLibrary("keelterm"); System.loadLibrary("keel_jni") }
    @JvmStatic external fun start(dataDir: String): String
    @JvmStatic external fun stop(): String
    @JvmStatic external fun installSaf(callback: Any?)
    @JvmStatic external fun safWorkspaces(): String
    @JvmStatic external fun checkSafOperation(id: String): Boolean
    @JvmStatic external fun useSafDescriptor(id: String, fd: Int): Boolean
}
