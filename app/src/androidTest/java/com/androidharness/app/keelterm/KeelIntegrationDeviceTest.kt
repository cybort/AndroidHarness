package com.androidharness.app.keelterm

import android.content.*
import android.os.*
import android.provider.DocumentsContract
import java.io.File
import java.util.UUID
import org.keelterm.bridge.NativeCore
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
    @Test fun safBrokerReadsAndCreatesWithoutOverwriting() {
        val ctx = InstrumentationRegistry.getInstrumentation().targetContext
        val tree = DocumentsContract.buildTreeDocumentUri(ctx.packageName + ".keel.documents.fixture", "root")
        val initial = File(ctx.cacheDir, "keelterm-documents-fixture").apply { mkdirs() }
        val name = "read-${UUID.randomUUID()}.txt"
        val created = "write-${UUID.randomUUID()}.txt"
        File(initial, name).writeText("provider bytes")
        val target = "a".repeat(64)
        var grantActive = true
        val broker = SafWorkspaceBroker(ctx, { _, _ -> }, { _, _ -> grantActive })
        val flags = Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION
        val selection = broker.select(target, tree, flags)
        fun read(key: String, token: String, file: String) =
            broker.read(key, token, listOf(file), null, {}) { fd ->
                ParcelFileDescriptor.fromFd(fd).let {
                    ParcelFileDescriptor.AutoCloseInputStream(it).bufferedReader().use { r -> r.readText() }
                }
            }
        try {
            assertTrue(selection.writable)
            assertEquals("provider bytes", read(target, selection.token, name))
            assertTrue(runCatching { read("b".repeat(64), selection.token, name) }.isFailure)
            assertTrue(runCatching { read(target, selection.token, "..") }.isFailure)
            assertTrue(runCatching { broker.create(target, selection.token, listOf(name), null, {}) {
                fail("existing document must never be opened for writing")
            } }.exceptionOrNull() is java.io.IOException)
            broker.create(target, selection.token, listOf(created), null, {}) { fd ->
                ParcelFileDescriptor.fromFd(fd).let {
                    ParcelFileDescriptor.AutoCloseOutputStream(it).use { w -> w.write("new document".toByteArray()) }
                }
            }
            assertEquals("new document", read(target, selection.token, created))
            assertEquals("provider bytes", read(target, selection.token, name))
            val replacement = broker.select(target, tree, flags)
            assertNotEquals(selection.token, replacement.token)
            assertTrue(runCatching { read(target, selection.token, name) }.exceptionOrNull() is SecurityException)
            grantActive = false
            assertNull(broker.current(target))
            assertTrue(runCatching { read(target, replacement.token, name) }.exceptionOrNull() is SecurityException)
        } finally {
            broker.clear(target)
            File(initial, name).delete()
            File(initial, created).delete()
        }
    }

    @Test fun safToolUsesNativeDescriptorAfterApproval() {
        val ctx = InstrumentationRegistry.getInstrumentation().targetContext
        val fixture = File(ctx.cacheDir, "keelterm-documents-fixture").apply { mkdirs() }
        val tree = DocumentsContract.buildTreeDocumentUri(ctx.packageName + ".keel.documents.fixture", "root")
        val dir = File(ctx.cacheDir, "keelterm-tool-test-${UUID.randomUUID()}").apply { mkdirs() }
        val source = File(fixture, "读-${UUID.randomUUID()}.txt").apply { writeText("JNI → Go · 日本語") }
        val destination = File(fixture, "新-${UUID.randomUUID()}.txt")
        val invalid = "invalid?-${UUID.randomUUID()}.txt"
        val renamedRequest = "rename-unexpected-${UUID.randomUUID()}.txt"
        val unexpectedDocument = File(fixture, "provider-$renamedRequest")
        val broker = SafWorkspaceBroker(ctx, { _, _ -> }, { _, _ -> true })
        var workspace: String? = null
        try {
            NativeCore.installSaf(KeelSafCallbacks(broker))
            val endpoint = JSONObject(NativeCore.start(dir.absolutePath))
            assertFalse(endpoint.toString(), endpoint.has("error"))
            fun request(path: String, body: JSONObject? = null): JSONObject {
                val c = URL(endpoint.getString("url") + "/api/" + path).openConnection() as HttpURLConnection
                try {
                    c.connectTimeout = 3000; c.readTimeout = 3000
                    c.setRequestProperty("Authorization", "Bearer " + endpoint.getString("token"))
                    if (body != null) {
                        c.requestMethod = "POST"; c.doOutput = true
                        c.setRequestProperty("Content-Type", "application/json")
                        c.outputStream.use { it.write(body.toString().toByteArray(Charsets.UTF_8)) }
                    }
                    val status = c.responseCode
                    val result = (if (status == 200) c.inputStream else c.errorStream)
                        ?.bufferedReader()?.use { it.readText() }.orEmpty()
                    assertEquals(result, 200, status)
                    return JSONObject(result)
                } finally { c.disconnect() }
            }
            fun awaitJson(fetch: () -> JSONObject?): JSONObject {
                val expires = SystemClock.elapsedRealtime() + 5_000
                while (SystemClock.elapsedRealtime() < expires) {
                    fetch()?.let { return it }
                    Thread.sleep(25)
                }
                throw AssertionError("Timed out awaiting KeelTerm tool event")
            }
            val config = request("state").getJSONObject("config")
            config.getJSONObject("sandbox").put("fileTools", true)
            config.put("workspaces", org.json.JSONArray().put(
                JSONObject().put("id", "fixture").put("name", "Fixture").put("root", ctx.cacheDir.canonicalPath + "/"),
            ))
            assertTrue(request("config", config).getBoolean("ok"))
            val key = JSONObject(NativeCore.safWorkspaces()).getJSONArray("workspaces").getJSONObject(0).getString("key")
            workspace = key
            broker.select(key, tree, Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
            val session = request("new", JSONObject().put("workspaceId", "fixture").put("title", "SAF test")).getString("id")
            fun invoke(name: String, file: String, text: String = "", option: String = "once"): JSONObject {
                val previous = request("session?id=$session").getJSONArray("events").length()
                val args = JSONObject().put("path", file)
                if (name == "workspace_create") args.put("content", text)
                assertTrue(request("tool", JSONObject().put("id", session).put("name", name)
                    .put("arguments", args)).getBoolean("ok"))
                val pending = awaitJson {
                    val p = request("state").getJSONArray("permissions")
                    if (p.length() == 0) null else p.getJSONObject(0)
                }
                assertTrue(request("permission", JSONObject().put("id", pending.getString("id"))
                    .put("optionId", option)).getBoolean("ok"))
                val event = awaitJson {
                    val snapshot = request("session?id=$session")
                    val events = snapshot.getJSONArray("events")
                    if (snapshot.optBoolean("busy")) null else (previous until events.length())
                        .map { events.getJSONObject(it) }.firstOrNull { it.getString("kind") == "tool_end" }
                }
                return event
            }
            val denied = invoke("workspace_read", source.name, option = "deny")
            assertTrue(denied.getJSONObject("data").getBoolean("error"))
            val read = invoke("workspace_read", source.name)
            assertFalse(read.toString(), read.getJSONObject("data").getBoolean("error"))
            assertEquals("JNI → Go · 日本語", read.getString("text"))
            val write = invoke("workspace_create", destination.name, "新しい内容")
            assertFalse(write.toString(), write.getJSONObject("data").getBoolean("error"))
            assertEquals("新しい内容", destination.readText())
            val collision = invoke("workspace_create", destination.name, "must not overwrite")
            assertTrue(collision.getJSONObject("data").getBoolean("error"))
            assertEquals("新しい内容", destination.readText())

            val beforeRewrites = fixture.list().orEmpty().toSet()
            for (bad in listOf(invalid, "語".repeat(86) + ".txt", "control-\u007F.txt")) {
                val rejected = invoke("workspace_create", bad, "must not write")
                assertTrue(rejected.getJSONObject("data").getBoolean("error"))
                assertTrue(rejected.toString(), rejected.getString("text").contains("no create was requested"))
            }
            assertEquals(beforeRewrites, fixture.list().orEmpty().toSet())

            val renamed = invoke("workspace_create", renamedRequest, "must not write")
            assertTrue(renamed.getJSONObject("data").getBoolean("error"))
            assertTrue(renamed.toString(), renamed.getString("text").contains("An empty document may remain"))
            assertFalse(renamed.getString("text").contains(tree.authority!!))
            assertFalse(File(fixture, renamedRequest).exists())
            assertTrue("provider chose a different document for this fixture", unexpectedDocument.isFile)
            assertEquals("the broker must neither write nor delete the returned document", 0L, unexpectedDocument.length())
        } finally {
            runCatching { NativeCore.stop() }
            runCatching { NativeCore.installSaf(null) }
            workspace?.let(broker::clear)
            source.delete()
            destination.delete()
            File(fixture, invalid).delete()
            File(fixture, renamedRequest).delete()
            unexpectedDocument.delete()
            dir.deleteRecursively()
        }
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
            assertTrue("Private SAF JNI bridge must be attached", backends.getJSONObject("android-saf").getBoolean("available"))
            assertFalse("Android must not enable the Linux openat2 file broker", backends.getJSONObject("fileBroker").getBoolean("available"))
            assertTrue("Trusted native backend must remain available", backends.getJSONObject("native").getBoolean("available"))
            val rpc = JSONObject().put("jsonrpc","2.0").put("id",1).put("method","tools/list").put("params",JSONObject())
            val mcp = request("/mcp",state.getJSONObject("config").getString("mcpToken"),rpc)
            assertTrue(mcp.getJSONObject("result").getJSONArray("tools").length()>0)
        } finally { ctx.unbindService(connection) }
    }
}
