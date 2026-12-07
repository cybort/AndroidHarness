package com.androidharness.app.keelterm

import kotlinx.coroutines.suspendCancellableCoroutine
import java.util.concurrent.Executors

/** No native process or privileged-shell fallback. Missing ABI is unavailable. */
internal object WazeroNative {
    val available: Boolean by lazy {
        try {
            System.loadLibrary("keel_wazero")
            System.loadLibrary("keel_wazero_jni")
            true
        } catch (_: LinkageError) {
            false
        } catch (_: SecurityException) {
            false
        }
    }

    private external fun newJob(): Long
    private external fun cancelJob(id: Long)
    private external fun releaseJob(id: Long)
    private external fun runJob(id: Long, wasm: ByteArray, request: ByteArray): ByteArray?
    private val workers = Executors.newFixedThreadPool(2)

    suspend fun run(wasm: ByteArray, request: ByteArray): String = suspendCancellableCoroutine { continuation ->
        if (!available) {
            continuation.resumeWith(Result.failure(IllegalStateException("Wazero unavailable; no native fallback")))
            return@suspendCancellableCoroutine
        }
        val id = newJob()
        if (id == 0L) {
            continuation.resumeWith(Result.failure(IllegalStateException("Wazero busy")))
            return@suspendCancellableCoroutine
        }
        continuation.invokeOnCancellation { cancelJob(id) }
        try {
            workers.execute {
                try {
                    if (continuation.isActive) {
                        val response = runCatching {
                            checkNotNull(runJob(id, wasm, request)).toString(Charsets.UTF_8)
                        }
                        continuation.resumeWith(response)
                    }
                } finally {
                    releaseJob(id)
                }
            }
        } catch (e: Exception) {
            releaseJob(id)
            continuation.resumeWith(Result.failure(e))
        }
    }
}
