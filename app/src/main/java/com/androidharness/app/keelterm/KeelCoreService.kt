package com.androidharness.app.keelterm

import android.app.Service
import android.content.Intent
import android.os.*
import android.net.Uri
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
    private val saf by lazy { SafWorkspaceBroker(applicationContext) }
    private var endpoint: String? = null // worker thread only
    private val messenger = Messenger(Handler(Looper.getMainLooper()) { msg ->
        if (msg.sendingUid != android.os.Process.myUid() || msg.replyTo == null) return@Handler false
        val action = msg.what
        if (action !in setOf(OPEN, LIST_FOLDERS, SELECT_FOLDER, CLEAR_FOLDER)) return@Handler false
        val reply = msg.replyTo
        val data = Bundle(msg.data)
        worker.execute {
            val result = try {
                when (action) {
                    OPEN -> endpoint ?: run {
                        NativeCore.installSaf(KeelSafCallbacks(saf))
                        NativeCore.start(File(noBackupFilesDir, "keel-core").absolutePath).also {
                            val json = JSONObject(it)
                            check(!json.has("error")) { json.optString("error") }
                            endpoint = it
                        }
                    }
                    LIST_FOLDERS -> {
                        val list = JSONObject(NativeCore.safWorkspaces())
                        val workspaces = list.getJSONArray("workspaces")
                        for (i in 0 until workspaces.length()) {
                            val w = workspaces.getJSONObject(i)
                            val selection = saf.current(w.getString("key"))
                            w.put("bound", selection != null)
                            w.put("writable", selection?.writable == true)
                        }
                        list.toString()
                    }
                    else -> {
                        val key = data.getString("workspace").orEmpty()
                        val list = JSONObject(NativeCore.safWorkspaces()).getJSONArray("workspaces")
                        require((0 until list.length()).any { list.getJSONObject(it).getString("key") == key })
                        if (action == CLEAR_FOLDER) saf.clear(key)
                        else saf.select(key, Uri.parse(data.getString("uri").orEmpty()), data.getInt("flags"))
                        JSONObject().put("ok", true).toString()
                    }
                }
            } catch (_: LinkageError) {
                JSONObject().put("error", "Embedded KeelTerm is not packaged for this ABI").toString()
            } catch (_: Exception) {
                JSONObject().put("error", if (action == OPEN) "Core startup failed" else "Folder operation failed").toString()
            }
            runCatching {
                reply.send(Message.obtain(null, if (action == OPEN) RESULT else FOLDER_RESULT).apply {
                    this.data = Bundle().apply {
                        putString(if (action == OPEN) "endpoint" else "result", result)
                        putInt("action", action)
                    }
                })
            }
        }
        true
    })
    override fun onBind(intent: Intent?): IBinder = messenger.binder
    override fun onDestroy() {
        worker.execute {
            if (endpoint != null) {
                runCatching { NativeCore.stop() }
                runCatching { NativeCore.installSaf(null) }
                endpoint = null
            }
        }
        worker.shutdown()
        super.onDestroy()
    }
    companion object {
        const val OPEN = 1
        const val RESULT = 2
        const val LIST_FOLDERS = 3
        const val SELECT_FOLDER = 4
        const val CLEAR_FOLDER = 5
        const val FOLDER_RESULT = 6
    }
}
