package org.keelterm.bridge

import org.json.JSONObject

/** Call from a Service-owned IO dispatcher, never the main thread. */
object NativeCore {
    init { System.loadLibrary("keel_jni") }
    @JvmStatic external fun start(dataDir: String): String
    @JvmStatic external fun stop(): String
    @JvmStatic external fun installSaf(callback: Any?)
    @JvmStatic external fun safWorkspaces(): String
    @JvmStatic external fun checkSafOperation(id: String): Boolean
    @JvmStatic external fun useSafDescriptor(id: String, fd: Int): Boolean
    fun open(dataDir: String): CoreClient {
        val result = JSONObject(start(dataDir))
        check(!result.has("error")) { result.optString("error") }
        return CoreClient(result.getString("url"), result.getString("token"))
    }
}
