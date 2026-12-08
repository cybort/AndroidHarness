package com.androidharness.app.keelterm

import android.content.*
import android.os.*
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

@RunWith(AndroidJUnit4::class)
class KeelIntegrationDeviceTest {
    private val tiny = byteArrayOf(0,97,115,109,1,0,0,0,1,4,1,96,0,0,3,2,1,0,7,10,1,6,95,115,116,97,114,116,0,0,10,4,1,2,0,11)
    @Test fun nativeWasiJni() = runBlocking {
        assertTrue("WASI native libraries missing", WazeroNative.available)
        val q = JSONObject().put("sha256", wasmDigest(tiny)).put("memoryMB", 64).put("timeoutSeconds", 2)
        val r = JSONObject(WazeroNative.run(tiny, q.toString().toByteArray(Charsets.UTF_8)))
        assertTrue(r.toString(), r.getBoolean("ok"))
    }
    @Test fun embeddedCoreAndMcp() {
        val ctx = InstrumentationRegistry.getInstrumentation().targetContext
        val latch = CountDownLatch(1)
        val result = AtomicReference<String>()
        val reply = Messenger(Handler(Looper.getMainLooper()) { msg ->
            if (msg.what != KeelCoreService.RESULT) return@Handler false
            result.set(msg.data.getString("endpoint")); latch.countDown(); true
        })
        val connection = object: ServiceConnection {
            override fun onServiceConnected(name: ComponentName, binder: IBinder) {
                try { Messenger(binder).send(Message.obtain(null, KeelCoreService.OPEN).apply { replyTo = reply }) }
                catch (e: RemoteException) { result.set(JSONObject().put("error", e.toString()).toString()); latch.countDown() }
            }
            override fun onServiceDisconnected(name: ComponentName) {}
        }
        assertTrue(ctx.bindService(Intent(ctx, KeelCoreService::class.java), connection, Context.BIND_AUTO_CREATE))
        try {
            assertTrue("core service did not respond", latch.await(20, TimeUnit.SECONDS))
            val ep = JSONObject(result.get())
            assertFalse(ep.toString(), ep.has("error"))
            val base = ep.getString("url")
            fun request(path: String, token: String, body: JSONObject? = null): JSONObject {
                val c = URL(base + path).openConnection() as HttpURLConnection
                try {
                    c.connectTimeout = 5000; c.readTimeout = 5000
                    c.setRequestProperty("Authorization", "Bearer $token")
                    if (body != null) {
                        c.requestMethod = "POST"; c.doOutput = true
                        c.setRequestProperty("Content-Type","application/json")
                        c.outputStream.use { it.write(body.toString().toByteArray()) }
                    }
                    assertEquals(200,c.responseCode)
                    return JSONObject(c.inputStream.bufferedReader().use { it.readText() })
                } finally { c.disconnect() }
            }
            val state = request("/api/state",ep.getString("token"))
            val backends = state.getJSONObject("executionBackends")
            assertTrue("Embedded WASI must remain available", backends.getJSONObject("wazero").getBoolean("available"))
            assertFalse("Android must not enable the Linux openat2 file broker", backends.getJSONObject("fileBroker").getBoolean("available"))
            assertTrue("Trusted native backend must remain available", backends.getJSONObject("native").getBoolean("available"))
            val rpc = JSONObject().put("jsonrpc","2.0").put("id",1).put("method","tools/list").put("params",JSONObject())
            val mcp = request("/mcp",state.getJSONObject("config").getString("mcpToken"),rpc)
            assertTrue(mcp.getJSONObject("result").getJSONArray("tools").length()>0)
        } finally { ctx.unbindService(connection) }
    }
}
