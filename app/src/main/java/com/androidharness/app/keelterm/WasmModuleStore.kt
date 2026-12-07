package com.androidharness.app.keelterm

import android.content.Context
import android.net.Uri
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.InputStream
import java.security.MessageDigest

internal const val MAX_WASM_BYTES = 8 * 1024 * 1024
internal val wasmDigestPattern = Regex("[0-9a-f]{64}")
internal fun wasmDigest(bytes: ByteArray): String =
    MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it.toInt() and 255) }

internal fun boundedWasm(input: InputStream): ByteArray {
    val out = ByteArrayOutputStream()
    val buffer = ByteArray(8192)
    while (true) {
        val n = input.read(buffer)
        if (n < 0) break
        if (n == 0) continue
        require(out.size() + n <= MAX_WASM_BYTES) { "Module exceeds 8 MiB" }
        out.write(buffer, 0, n)
    }
    val bytes = out.toByteArray()
    require(bytes.size >= 8 && bytes.copyOfRange(0, 8).contentEquals(byteArrayOf(0, 97, 115, 109, 1, 0, 0, 0))) {
        "Expected a WebAssembly core v1 module"
    }
    return bytes
}

/** The model never receives this object, arbitrary file paths, or import/revoke capability. */
internal class WasmModuleStore(context: Context) {
    private val app = context.applicationContext
    private val root = File(app.noBackupFilesDir, "keel-wasm-v1")
    private val prefs = app.getSharedPreferences("keel_wasm_approvals_v1", Context.MODE_PRIVATE)

    fun prepare(uri: Uri): ByteArray =
        checkNotNull(app.contentResolver.openInputStream(uri)) { "Cannot read module" }.use(::boundedWasm)

    fun approved(): List<String> = prefs.all.filter { (k, v) ->
        wasmDigestPattern.matches(k) && v == true && File(root, "$k.wasm").isFile
    }.keys.sorted()

    @Synchronized fun approve(bytes: ByteArray): String {
        require(bytes.size <= MAX_WASM_BYTES)
        val digest = wasmDigest(bytes)
        check(root.isDirectory || root.mkdirs()) { "Cannot create module directory" }
        val temp = File.createTempFile("module-", ".tmp", root)
        try {
            temp.outputStream().use { it.write(bytes) }
            val dest = File(root, "$digest.wasm")
            check(temp.renameTo(dest)) { "Cannot store module" }
            check(prefs.edit().putBoolean(digest, true).commit()) { "Cannot save approval" }
            return digest
        } finally { temp.delete() }
    }

    @Synchronized fun revoke(digest: String) {
        require(wasmDigestPattern.matches(digest))
        check(prefs.edit().remove(digest).commit()) { "Cannot revoke module" }
        File(root, "$digest.wasm").delete()
    }

    @Synchronized fun read(digest: String): ByteArray {
        require(wasmDigestPattern.matches(digest)) { "Invalid module digest" }
        check(prefs.getBoolean(digest, false)) { "Module not approved in Settings" }
        val file = File(root, "$digest.wasm")
        check(file.isFile && file.length() <= MAX_WASM_BYTES) { "Module unavailable" }
        return file.inputStream().use(::boundedWasm).also {
            check(wasmDigest(it) == digest) { "Module integrity check failed" }
        }
    }
}
