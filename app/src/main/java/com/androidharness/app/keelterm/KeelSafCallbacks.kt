package com.androidharness.app.keelterm

import android.os.CancellationSignal
import org.json.JSONObject
import org.keelterm.bridge.NativeCore
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap

/** Not exposed to the WebView or Android IPC. Called synchronously by the private JNI core. */
internal class KeelSafCallbacks(private val broker: SafWorkspaceBroker) {
    private val operations = ConcurrentHashMap<String, CancellationSignal>()

    @androidx.annotation.Keep
    @Suppress("unused") // JNI byte arrays preserve UTF-8 rather than JNI's modified UTF-8.
    fun resolve(request: ByteArray): ByteArray {
        val result = try {
            val j = JSONObject(request.toString(Charsets.UTF_8))
            val action = j.getString("action")
            when (action) {
                "cancel" -> {
                    operations[j.getString("id")]?.cancel()
                    JSONObject()
                }
                "current" -> {
                    val current = broker.current(j.getString("workspace"))
                    JSONObject().apply {
                        if (current != null) put("token", current.token).put("writable", current.writable)
                    }
                }
                "workspace_read", "workspace_create" -> resolveFile(j, action)
                else -> JSONObject().put("error", "Unknown SAF operation")
            }
        } catch (_: SecurityException) {
            JSONObject().put("error", "Folder permission or tool authorization changed")
        } catch (_: android.os.OperationCanceledException) {
            JSONObject().put("error", "Document operation cancelled")
        } catch (e: SafCreateNameException) {
            // The broker constructs this static message itself; it contains no provider data.
            JSONObject().put("error", e.message)
        } catch (_: IOException) {
            // Do not propagate provider-generated messages containing document URIs.
            JSONObject().put("error", "Document unavailable or provider operation failed")
        } catch (_: Exception) {
            JSONObject().put("error", "SAF provider operation failed")
        }
        return result.toString().toByteArray(Charsets.UTF_8)
    }

    private fun resolveFile(j: JSONObject, action: String): JSONObject {
        val id = j.getString("id")
        val workspace = j.getString("workspace")
        val token = j.getString("token")
        val segments = j.getString("path").split('/')
        val cancel = CancellationSignal()
        check(operations.putIfAbsent(id, cancel) == null)
        try {
            fun authorize() {
                cancel.throwIfCanceled()
                if (!NativeCore.checkSafOperation(id)) throw SecurityException("Tool approval revoked")
            }
            fun consume(fd: Int) {
                if (!NativeCore.useSafDescriptor(id, fd)) throw IOException("Native descriptor operation failed")
            }
            authorize() // also closes the race with cancellation before registration
            if (action == "workspace_read") broker.read(workspace, token, segments, cancel, ::authorize, ::consume)
            else broker.create(workspace, token, segments, cancel, ::authorize, ::consume)
            return JSONObject()
        } finally {
            operations.remove(id)
        }
    }
}
