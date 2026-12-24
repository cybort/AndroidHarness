package com.androidharness.app.keelterm

import android.content.Intent
import android.os.SystemClock
import android.provider.DocumentsContract
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.net.ServerSocket
import java.net.InetAddress
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.keelterm.bridge.NativeCore

@RunWith(AndroidJUnit4::class)
class KeelCoreLifecycleDeviceTest {
    @Test fun blockedProviderCreateDoesNotStrandNextWorkspaceOwner() {
        val ctx = InstrumentationRegistry.getInstrumentation().targetContext
        val id = UUID.randomUUID().toString()
        val dir = File(ctx.cacheDir, "keelterm-lifecycle-$id").apply { mkdirs() }
        val files = File(ctx.cacheDir, "keelterm-documents-fixture").apply { mkdirs() }
        val delayed = File(files, "slow-$id.txt")
        val source = File(files, "read-$id.txt").apply { writeText("new owner reads") }
        val tree = DocumentsContract.buildTreeDocumentUri(ctx.packageName + ".keel.documents.fixture", "root")
        val broker = SafWorkspaceBroker(ctx, { _, _ -> }, { _, _ -> true })
        val host = KeelCoreHost()
        val old = Any()
        val next = Any()
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val gate = KeelDocumentsTestProvider.pauseCreate(delayed.name, entered, release)
        var workspace: String? = null
        try {
            val first = JSONObject(host.open(old, dir.absolutePath, KeelSafCallbacks(broker)))
            assertFalse(first.toString(), first.has("error"))
            val config = request(first, "state").getJSONObject("config")
            config.getJSONObject("sandbox").put("fileTools", true)
            config.put("workspaces", JSONArray().put(
                JSONObject().put("id", "fixture").put("name", "Fixture").put("root", ctx.cacheDir.canonicalPath),
            ))
            assertTrue(request(first, "config", config).getBoolean("ok"))
            val key = JSONObject(NativeCore.safWorkspaces()).getJSONArray("workspaces").getJSONObject(0).getString("key")
            workspace = key
            broker.select(key, tree, Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
            val session = request(first, "new", JSONObject().put("workspaceId", "fixture")).getString("id")
            beginApprovedTool(first, session, "workspace_create", JSONObject()
                .put("path", delayed.name).put("content", "must not be written after stop"))
            assertTrue("The real DocumentsProvider never reached the blocked create", entered.await(5, TimeUnit.SECONDS))

            val pending = JSONObject(host.close(old))
            assertTrue(pending.toString(), pending.optBoolean("stopping"))
            val early = JSONObject(host.open(next, dir.absolutePath, KeelSafCallbacks(broker)))
            assertTrue("Do not replace the old callback while its provider is blocked: $early", early.optBoolean("stopping"))
            assertFalse(host.owns(next))

            release.countDown()
            val reopened = JSONObject(host.open(next, dir.absolutePath, KeelSafCallbacks(broker)))
            assertFalse(reopened.toString(), reopened.has("error"))
            assertNotEquals(first.getString("token"), reopened.getString("token"))
            assertTrue(request(reopened, "state").getJSONObject("executionBackends")
                .getJSONObject("android-saf").getBoolean("available"))
            assertFalse("A cancelled turn wrote content", delayed.exists() && delayed.length() > 0L)

            // A stale Service's shutdown must not stop the new runtime or clear
            // its resolver. Verify with a fresh approved call through the same app.
            assertTrue(JSONObject(host.close(old)).optBoolean("ok"))
            assertTrue(host.owns(next))
            beginApprovedTool(reopened, session, "workspace_read", JSONObject().put("path", source.name))
            val read = awaitJson {
                val snapshot = request(reopened, "session?id=$session")
                if (snapshot.optBoolean("busy")) null else {
                    val events = snapshot.getJSONArray("events")
                    (events.length() - 1 downTo 0).map { events.getJSONObject(it) }
                        .firstOrNull { it.getString("kind") == "tool_end" }
                }
            }
            assertFalse(read.toString(), read.getJSONObject("data").getBoolean("error"))
            assertEquals("new owner reads", read.getString("text"))
        } finally {
            gate.close()
            runCatching { host.close(next) }
            runCatching { host.close(old) }
            // This test is in the instrumentation process, not the Service's
            // separate :keelcore process. Reset even after an assertion fails.
            if (runCatching { JSONObject(NativeCore.stop()).optBoolean("ok") }.getOrDefault(false)) {
                runCatching { NativeCore.installSaf(null) }
            }
            workspace?.let(broker::clear)
            source.delete()
            delayed.delete()
            dir.deleteRecursively()
        }
    }

    @Test fun predictionOptOutSurvivesEmbeddedPortChange() {
        val ctx = InstrumentationRegistry.getInstrumentation().targetContext
        val dir = File(ctx.cacheDir, "keelterm-predictions-${UUID.randomUUID()}").apply { mkdirs() }
        val broker = SafWorkspaceBroker(ctx, { _, _ -> }, { _, _ -> true })
        val host = KeelCoreHost()
        val old = Any()
        val next = Any()
        try {
            val first = JSONObject(host.open(old, dir.absolutePath, KeelSafCallbacks(broker)))
            assertFalse(first.toString(), first.has("error"))
            assertTrue(request(first, "state").getBoolean("predictionsEnabled"))
            assertFalse(request(first, "predictions", JSONObject().put("enabled", false)).getBoolean("enabled"))
            assertTrue(JSONObject(host.close(old)).optBoolean("ok"))
            val port = URL(first.getString("url")).port
            ServerSocket(port, 1, InetAddress.getByName("127.0.0.1")).use {
                val reopened = JSONObject(host.open(next, dir.absolutePath, KeelSafCallbacks(broker)))
                assertFalse(reopened.toString(), reopened.has("error"))
                assertNotEquals(port, URL(reopened.getString("url")).port)
                assertFalse(request(reopened, "state").getBoolean("predictionsEnabled"))
                assertTrue(request(reopened, "predictions", JSONObject().put("enabled", true)).getBoolean("enabled"))
            }
        } finally {
            runCatching { host.close(next) }
            runCatching { host.close(old) }
            if (runCatching { JSONObject(NativeCore.stop()).optBoolean("ok") }.getOrDefault(false)) {
                runCatching { NativeCore.installSaf(null) }
            }
            dir.deleteRecursively()
        }
    }

    private fun beginApprovedTool(endpoint: JSONObject, session: String, tool: String, args: JSONObject) {
        assertTrue(request(endpoint, "tool", JSONObject().put("id", session)
            .put("name", tool).put("arguments", args)).getBoolean("ok"))
        val pending = awaitJson {
            val permissions = request(endpoint, "state").getJSONArray("permissions")
            if (permissions.length() == 0) null else permissions.getJSONObject(0)
        }
        assertTrue(request(endpoint, "permission", JSONObject().put("id", pending.getString("id"))
            .put("optionId", "once")).getBoolean("ok"))
    }

    private fun awaitJson(fetch: () -> JSONObject?): JSONObject {
        val until = SystemClock.elapsedRealtime() + 5_000
        while (SystemClock.elapsedRealtime() < until) {
            fetch()?.let { return it }
            Thread.sleep(25)
        }
        throw AssertionError("Timed out awaiting KeelTerm event")
    }

    private fun request(endpoint: JSONObject, path: String, payload: JSONObject? = null): JSONObject {
        val conn = URL(endpoint.getString("url") + "/api/" + path).openConnection() as HttpURLConnection
        try {
            conn.connectTimeout = 3000
            conn.readTimeout = 3000
            conn.setRequestProperty("Authorization", "Bearer " + endpoint.getString("token"))
            if (payload != null) {
                conn.requestMethod = "POST"
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(payload.toString().toByteArray(Charsets.UTF_8)) }
            }
            val code = conn.responseCode
            val body = (if (code == 200) conn.inputStream else conn.errorStream)?.bufferedReader()?.use { it.readText() }.orEmpty()
            assertEquals(body, 200, code)
            return JSONObject(body)
        } finally {
            conn.disconnect()
        }
    }
}
