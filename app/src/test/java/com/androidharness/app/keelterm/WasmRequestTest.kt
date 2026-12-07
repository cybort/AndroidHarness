package com.androidharness.app.keelterm

import kotlinx.serialization.json.*
import org.junit.Assert.*
import org.junit.Test
import java.io.ByteArrayInputStream

class WasmRequestTest {
    private val digest = "a".repeat(64)
    @Test fun limitsPinned() {
        val (_, bytes) = wasmRequest(buildJsonObject { put("module_sha256", digest); put("stdin", "hello") })
        val q = Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)).jsonObject
        assertEquals(64, q.getValue("memoryMB").jsonPrimitive.int)
        assertEquals(30, q.getValue("timeoutSeconds").jsonPrimitive.int)
    }
    @Test fun pathAndPrivilegeArgumentsRejected() {
        for (key in listOf("path", "backend", "command", "memoryMB", "timeoutSeconds", "env", "network")) {
            assertTrue(runCatching { wasmRequest(buildJsonObject { put("module_sha256", digest); put(key, "x") }) }.isFailure)
        }
    }
    @Test fun invalidInputRejected() {
        assertTrue(runCatching { wasmRequest(buildJsonObject { put("module_sha256", "../a.wasm") }) }.isFailure)
        assertTrue(runCatching { wasmRequest(buildJsonObject { put("module_sha256", digest); put("stdin", "x".repeat(65537)) }) }.isFailure)
        assertTrue(runCatching { boundedWasm(ByteArrayInputStream(byteArrayOf(1,2,3))) }.isFailure)
    }
}
