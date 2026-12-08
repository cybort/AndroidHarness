package com.androidharness.app.keelterm

import com.androidharness.app.tools.Schema
import com.androidharness.app.tools.Tool
import com.androidharness.app.tools.ToolContext
import com.androidharness.app.tools.ToolResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.*

internal fun wasmRequest(args: JsonObject): Pair<String, ByteArray> {
    require(args.keys.all { it in setOf("module_sha256", "args", "stdin", "workspace_id") }) { "Unknown WASM argument" }
    fun string(value: JsonElement?, label: String): String =
        (value as? JsonPrimitive)?.takeIf { it.isString }?.content
            ?: throw IllegalArgumentException("$label must be a string")
    val digest = string(args["module_sha256"], "module_sha256")
    require(wasmDigestPattern.matches(digest)) { "Invalid module digest" }
    val argv = args["args"]?.let { it as? JsonArray ?: throw IllegalArgumentException("args must be an array") } ?: JsonArray(emptyList())
    require(argv.size <= 128) { "Too many arguments" }
    val strings = argv.map { string(it, "args item") }
    val stdin = args["stdin"]?.let { string(it, "stdin") }.orEmpty()
    val size = strings.sumOf { it.toByteArray(Charsets.UTF_8).size.toLong() + 1L } + stdin.toByteArray(Charsets.UTF_8).size
    require(size <= 65536 && strings.none { '\u0000' in it }) { "Invalid or oversized input" }
    val request = buildJsonObject {
        put("sha256", digest)
        put("args", JsonArray(strings.map { JsonPrimitive(it) }))
        put("stdin", stdin)
        put("memoryMB", 64)
        put("timeoutSeconds", 30)
    }
    return digest to request.toString().toByteArray(Charsets.UTF_8)
}

internal class WazeroTool(private val store: WasmModuleStore) : Tool {
    override val name = "wasm_run"
    override val description = "Run a user-approved WASI Preview 1 command by SHA-256. No workspace files, network, host environment, native shell or privileged fallback. Maximum 64 MiB guest memory and 30 seconds."
    override val isReadOnly = false // conservative: keep existing action/approval policy
    override val parametersSchema = Schema.obj(mapOf(
        "module_sha256" to Schema.string("SHA-256 of a module approved in Settings"),
        "args" to buildJsonObject { put("type", "array"); put("items", Schema.string("Guest argument")); put("description", "Optional arguments") },
        "stdin" to Schema.string("Optional UTF-8 input; total input limit 64 KiB"),
    ), required = listOf("module_sha256"))

    override fun isAvailable(ctx: ToolContext): Boolean = WazeroNative.available && store.approved().isNotEmpty()

    override suspend fun execute(args: JsonObject, ctx: ToolContext): ToolResult = try {
        check(WazeroNative.available) { "Wazero unavailable; native fallback denied" }
        val (digest, request) = wasmRequest(args)
        val module = withContext(Dispatchers.IO) { store.read(digest) }
        val response = WazeroNative.run(module, request)
        val result = Json.parseToJsonElement(response).jsonObject
        ToolResult(result["ok"]?.jsonPrimitive?.booleanOrNull == true, response)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        ToolResult(false, e.message ?: "WASM execution failed")
    }
}

/** Discover approved identities without exposing paths or import privileges. */
internal class WazeroListTool(private val store: WasmModuleStore) : Tool {
    override val name = "wasm_list"
    override val description = "List SHA-256 identifiers of user-approved WASI modules available for wasm_run."
    override val isReadOnly = true
    override val parametersSchema = Schema.obj(emptyMap())
    override fun isAvailable(ctx: ToolContext): Boolean = WazeroNative.available && store.approved().isNotEmpty()
    override suspend fun execute(args: JsonObject, ctx: ToolContext): ToolResult =
        withContext(Dispatchers.IO) {
            ToolResult(true, JsonArray(store.approved().map { JsonPrimitive(it) }).toString())
        }
}
