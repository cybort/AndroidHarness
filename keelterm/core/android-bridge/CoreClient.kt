package org.keelterm.bridge

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.channels.trySendBlocking
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.withContext
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.io.IOException
import java.net.URI
import java.util.concurrent.TimeUnit

/** Independent adapter: wire into AndroidHarness RunManager/ViewModel, not its old agent loop. */
class CoreClient(private val base: String, private val token: String) {
    init {
        val uri = URI(base)
        require(uri.scheme == "http" && uri.host == "127.0.0.1" && uri.port in 1..65535 && uri.rawUserInfo == null && uri.rawQuery == null && uri.rawFragment == null && uri.rawPath.orEmpty().isEmpty()) { "Core endpoint must be a loopback origin" }
        require(token.isNotBlank())
    }
    private val http = OkHttpClient.Builder().connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.SECONDS).followRedirects(false).followSslRedirects(false).build()
    private fun request(path: String, body: JSONObject? = null): Request {
        require(path.startsWith("/api/"))
        val b = Request.Builder().url(base + path).header("Authorization", "Bearer $token")
        if (body != null) b.post(body.toString().toRequestBody("application/json".toMediaType()))
        return b.build()
    }
    suspend fun get(path: String): JSONObject = execute(request(path))
    suspend fun post(path: String, body: JSONObject): JSONObject = execute(request(path, body))
    private suspend fun execute(r: Request): JSONObject = withContext(Dispatchers.IO) {
        http.newBuilder().callTimeout(130, TimeUnit.SECONDS).build().newCall(r).execute().use {
            val raw = it.body?.string().orEmpty()
            check(it.isSuccessful) { "Core HTTP ${it.code}" }
            JSONObject(raw)
        }
    }
    /** Caller tracks next cursor and reconnects on failure. No tokens in URL or logs. */
    fun events(sessionId: String, cursor: Int): Flow<JSONObject> = callbackFlow {
        require(sessionId.isEmpty() || sessionId.matches(Regex("[a-zA-Z0-9_-]+")))
        require(cursor >= 0)
        val req = request(if (sessionId.isEmpty()) "/api/events" else "/api/events?id=$sessionId&cursor=$cursor").newBuilder()
            .header("Accept", "text/event-stream").build()
        val call = http.newCall(req)
        call.enqueue(object: Callback {
            override fun onFailure(call: Call, e: IOException) { close(e) }
            override fun onResponse(call: Call, response: Response) {
                try {
                    response.use {
                        check(it.isSuccessful) { "SSE HTTP ${it.code}" }
                        val src = checkNotNull(it.body).source()
                        val data = mutableListOf<String>()
                        while (!src.exhausted()) {
                            val line = src.readUtf8Line() ?: break
                            if (line.isEmpty()) {
                                if (data.isNotEmpty()) {
                                    if (trySendBlocking(JSONObject(data.joinToString("\n"))).isFailure) break
                                    data.clear()
                                }
                            } else if (line.startsWith("data:")) data += line.removePrefix("data:").removePrefix(" ")
                        }
                    }
                    close()
                } catch (e: Exception) { close(e) }
            }
        })
        awaitClose { call.cancel() }
    }
}
