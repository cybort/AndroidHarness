package com.androidharness.app.keelterm

import android.app.Service
import android.content.Intent
import android.os.*
import org.json.JSONObject
import org.keelterm.bridge.NativeCore
import java.io.File
import java.util.concurrent.Executors

/**
 * Private process hosting the same KeelTerm Go runtime used by the desktop GUI.
 * No external IPC and no shared DB with AndroidHarness. The loopback URL and
 * token go only to a bound in-app client. Closing the workspace stops its core.
 */
class KeelCoreService : Service() {
    private val worker = Executors.newSingleThreadExecutor()
    private var endpoint: String? = null // worker thread only
    private val messenger = Messenger(Handler(Looper.getMainLooper()) { msg ->
        if (msg.what != OPEN || msg.replyTo == null) return@Handler false
        val reply = msg.replyTo
        worker.execute {
            val result = try {
                endpoint ?: NativeCore.start(File(noBackupFilesDir, "keel-core").absolutePath).also {
                    val json = JSONObject(it)
                    check(!json.has("error")) { json.optString("error") }
                    endpoint = it
                }
            } catch (_: LinkageError) {
                JSONObject().put("error", "Embedded KeelTerm is not packaged for this ABI").toString()
            } catch (e: Exception) {
                JSONObject().put("error", e.message ?: "Core startup failed").toString()
            }
            runCatching { reply.send(Message.obtain(null, RESULT).apply { data = Bundle().apply { putString("endpoint", result) } }) }
        }
        true
    })
    override fun onBind(intent: Intent?): IBinder = messenger.binder
    override fun onDestroy() {
        worker.execute {
            if (endpoint != null) {
                runCatching { NativeCore.stop() }
                endpoint = null
            }
        }
        worker.shutdown()
        super.onDestroy()
    }
    companion object { const val OPEN = 1; const val RESULT = 2 }
}
