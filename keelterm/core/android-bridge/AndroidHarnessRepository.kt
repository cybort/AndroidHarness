package org.keelterm.bridge

import android.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.collect
import kotlinx.coroutines.flow.flow
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException

/** Adapter seam for AndroidHarness RunManager/ViewModel. Not an upstream patch. */
class AndroidHarnessRepository(private val core: CoreClient) {
    data class SessionFrame(val id: String, val title: String, val busy: Boolean,
        val events: List<JSONObject>, val deleted: Boolean = false)
    private fun id(value: String): String = value.also { require(it.matches(Regex("[a-zA-Z0-9_-]+"))) }
    private fun obj(vararg pairs: Pair<String, Any>): JSONObject = JSONObject().apply {
        pairs.forEach { (k, v) -> put(k, v) }
    }
    private fun JSONArray.objects(): List<JSONObject> = (0 until length()).map { getJSONObject(it) }
    suspend fun state(): JSONObject = core.get("/api/state")
    suspend fun create(cwd: String, title: String, agent: String, skills: List<String>): String =
        core.post("/api/new", obj("cwd" to cwd, "title" to title, "agent" to agent,
            "skills" to JSONArray(skills))).getString("id")
    suspend fun prompt(session: String, text: String) = core.post("/api/prompt", obj("id" to id(session), "prompt" to text))
    suspend fun cancel(session: String) = core.post("/api/cancel", obj("id" to id(session)))
    suspend fun rename(session: String, title: String) = core.post("/api/rename", obj("id" to id(session), "title" to title))
    suspend fun delete(session: String) = core.post("/api/delete", obj("id" to id(session)))
    suspend fun permissions(): List<JSONObject> = state().getJSONArray("permissions").objects()
    // Use request.id (not session ID). UI must render the exact upstream optionId.
    suspend fun answer(requestId: String, optionId: String?) = core.post("/api/permission",
        obj("id" to id(requestId), "optionId" to (optionId ?: "")))
    suspend fun startTerminal(session: String): String = core.post("/api/terminal/start", obj("id" to id(session))).getString("id")
    suspend fun terminalInput(terminal: String, bytes: ByteArray) = core.post("/api/terminal/input",
        obj("id" to id(terminal), "data" to Base64.encodeToString(bytes, Base64.NO_WRAP)))
    suspend fun terminalResize(terminal: String, cols: Int, rows: Int) = core.post("/api/terminal/resize",
        obj("id" to id(terminal), "cols" to cols, "rows" to rows))
    suspend fun terminalClose(terminal: String) = core.post("/api/terminal/close", obj("id" to id(terminal)))
    data class TerminalFrame(val bytes: ByteArray, val next: Long, val lost: Boolean, val done: Boolean, val exit: String)
    suspend fun terminalOutput(terminal: String, cursor: Long): TerminalFrame {
        require(cursor >= 0)
        val v = core.get("/api/terminal/output?id=${id(terminal)}&cursor=$cursor")
        return TerminalFrame(Base64.decode(v.getString("data"), Base64.DEFAULT), v.getLong("next"),
            v.getBoolean("lost"), v.getBoolean("done"), v.optString("exit"))
    }
    // Refresh on global changes to surface approval requests/clears even if no session event changes.
    fun states(): Flow<JSONObject> = flow {
        while (true) {
            emit(state())
            try {
                core.events("", 0).collect { emit(state()) }
            } catch (e: CancellationException) { throw e }
              catch (_: IOException) { /* retry transport failure; never retry a mutation */ }
            delay(1000)
        }
    }
    // Reconnect from cursor; only replay from snapshot after a discontinuity. No auto-resubmit.
    fun session(sessionId: String): Flow<SessionFrame> = flow {
        val sid = id(sessionId)
        val snapshot = core.get("/api/session?id=$sid")
        var events = snapshot.getJSONArray("events").objects()
        var title = snapshot.getString("title")
        var busy = snapshot.getBoolean("busy")
        emit(SessionFrame(sid, title, busy, events))
        var deleted = false
        while (!deleted) {
            try {
                core.events(sid, events.size).collect { update ->
                    if (update.optBoolean("deleted")) {
                        deleted = true
                        emit(SessionFrame(sid, title, false, events, true))
                    } else {
                        val cursor = update.getInt("cursor")
                        val next = update.getInt("next")
                        val delta = update.getJSONArray("events").objects()
                        check(next == cursor + delta.size) { "Core event cursor mismatch" }
                        if (cursor != events.size) {
                            val fresh = core.get("/api/session?id=$sid")
                            events = fresh.getJSONArray("events").objects()
                            title = fresh.getString("title")
                            busy = fresh.getBoolean("busy")
                            // Reconnect from the refreshed cursor rather than append a stale delta.
                            throw CursorReset()
                        }
                        events = events + delta
                        title = update.getString("title")
                        busy = update.getBoolean("busy")
                        emit(SessionFrame(sid, title, busy, events))
                    }
                }
            } catch (e: CancellationException) { throw e }
              catch (_: CursorReset) { emit(SessionFrame(sid, title, busy, events)) }
              catch (_: IOException) { /* reconnect from the last delivered cursor */ }
            if (!deleted) delay(1000)
        }
    }
    private class CursorReset : IOException()
}
