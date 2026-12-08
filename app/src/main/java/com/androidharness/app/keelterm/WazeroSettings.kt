package com.androidharness.app.keelterm

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun WazeroSettings() {
    val context = LocalContext.current
    val store = remember(context) { WasmModuleStore(context) }
    val scope = rememberCoroutineScope()
    var ids by remember { mutableStateOf(store.approved()) }
    var pending by remember { mutableStateOf<ByteArray?>(null) }
    var digest by remember { mutableStateOf("") }
    var message by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    val available = remember { WazeroNative.available }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null && !busy) {
            scope.launch {
                busy = true
                try {
                    val bytes = withContext(Dispatchers.IO) { store.prepare(uri) }
                    digest = withContext(Dispatchers.Default) { wasmDigest(bytes) }
                    pending = bytes
                } catch (e: CancellationException) { throw e }
                catch (e: Exception) { message = e.message ?: "Import failed" }
                finally { busy = false }
            }
        }
    }
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("KeelTerm · WASI sandbox", style = MaterialTheme.typography.titleMedium)
            Text(if (available) "wazero available. No filesystem, network or host environment." else "Unavailable in this build / ABI. Native execution is never substituted.")
            Text("Only modules explicitly approved below can be called by wasm_run. Existing shell policies remain unchanged.")
            Button(onClick = { picker.launch(arrayOf("application/wasm", "application/octet-stream", "*/*")) }, enabled = available && !busy) { Text("Import WASM module") }
            ids.forEach { id ->
                Text(id, style = MaterialTheme.typography.bodySmall)
                OutlinedButton(enabled = !busy, onClick = {
                    scope.launch {
                        busy = true
                        try { withContext(Dispatchers.IO) { store.revoke(id) }; ids = store.approved() }
                        catch (e: CancellationException) { throw e }
                        catch (e: Exception) { message = e.message ?: "Revoke failed" }
                        finally { busy = false }
                    }
                }) { Text("Revoke") }
            }
            if (message.isNotBlank()) Text(message)
        }
    }
    val selected = pending
    if (selected != null) {
        AlertDialog(onDismissRequest = { if (!busy) pending = null },
            title = { Text("Approve this WASM module?") },
            text = { Text("SHA-256: "+digest+"\n\nThe model may request execution of this module under existing tool approval policy. It receives no host filesystem, network or environment.") },
            confirmButton = {
                TextButton(enabled = !busy, onClick = {
                    scope.launch {
                        busy = true
                        try {
                            withContext(Dispatchers.IO) { store.approve(selected) }
                            ids = store.approved(); pending = null; message = "Module approved"
                        } catch (e: CancellationException) { throw e }
                        catch (e: Exception) { message = e.message ?: "Approval failed" }
                        finally { busy = false }
                    }
                }) { Text("Approve") }
            },
            dismissButton = { TextButton(enabled = !busy, onClick = { pending = null }) { Text("Cancel") } })
    }
}
