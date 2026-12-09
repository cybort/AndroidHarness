package com.androidharness.app.keelterm

import org.json.JSONObject
import org.keelterm.bridge.NativeCore

/** One owner and JNI resolver per process, including Android Service recreation. */
internal class KeelCoreHost {
    private var owner: Any? = null
    private var endpoint: String? = null
    private var draining = false

    @Synchronized
    fun open(caller: Any, dir: String, callback: Any): String {
        if (owner === caller) return checkNotNull(endpoint)
        if (owner != null) return JSONObject().put("error", "KeelTerm already has an active workspace").toString()
        if (draining) {
            val result = stopNative()
            if (draining) return result
        }
        NativeCore.installSaf(callback)
        val response = NativeCore.start(dir)
        val json = JSONObject(response)
        if (json.has("error")) {
            draining = json.optBoolean("stopping")
            if (!draining) NativeCore.installSaf(null)
        } else {
            endpoint = response
            owner = caller
        }
        return response
    }

    @Synchronized
    fun owns(caller: Any): Boolean = owner === caller

    @Synchronized
    fun close(caller: Any): String {
        if (owner !== caller) return JSONObject().put("ok", true).toString()
        owner = null
        endpoint = null
        draining = true
        return stopNative()
    }

    private fun stopNative(): String {
        val result = NativeCore.stop()
        if (JSONObject(result).optBoolean("ok")) {
            // The native server and all provider callbacks have fully drained.
            // Never replace/null a process-global resolver from a stale owner.
            NativeCore.installSaf(null)
            draining = false
        }
        return result
    }
}
