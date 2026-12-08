package com.androidharness.app.keelterm

import android.app.Activity
import android.content.*
import android.net.Uri
import android.os.*
import android.webkit.*
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import org.json.JSONObject

@Composable
internal fun KeelCoreSettings() {
    var open by remember { mutableStateOf(false) }
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("KeelTerm workspace", style = MaterialTheme.typography.titleMedium)
            Text("Use the shared Go core, ACP and MCP tools in an independent workspace. Existing AndroidHarness chats and executors are unchanged.")
            Button(onClick = { open = true }) { Text("Open KeelTerm") }
        }
    }
    if (open) Dialog(onDismissRequest = { open = false }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) { KeelCoreWorkspace { open = false } }
    }
}

private data class SafWorkspaceChoice(val key: String, val name: String, val id: String, val bound: Boolean, val writable: Boolean)

@Composable
private fun KeelCoreWorkspace(onClose: () -> Unit) {
    val context = LocalContext.current
    var endpoint by remember { mutableStateOf<Uri?>(null) }
    var error by remember { mutableStateOf("") }
    val view = remember { arrayOfNulls<WebView>(1) }
    val chooser = remember { arrayOfNulls<ValueCallback<Array<Uri>>>(1) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        chooser[0]?.onReceiveValue(uri?.let { arrayOf(it) })
        chooser[0] = null
    }
    var service by remember { mutableStateOf<Messenger?>(null) }
    var folders by remember { mutableStateOf<List<SafWorkspaceChoice>?>(null) }
    var selecting by remember { mutableStateOf<SafWorkspaceChoice?>(null) }
    var folderError by remember { mutableStateOf("") }
    val callbackRef = remember { arrayOfNulls<Messenger>(1) }

    fun folderCommand(action: Int, data: Bundle = Bundle()) {
        folderError = ""
        val callback = callbackRef[0] ?: return
        try {
            val host = service ?: throw IllegalStateException()
            host.send(Message.obtain(null, action).apply { replyTo = callback; this.data = data })
        } catch (_: Exception) { folderError = "KeelTerm folder service disconnected" }
    }

    val treePicker = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val target = selecting
        selecting = null
        val data = result.data
        val uri = data?.data
        if (target != null && result.resultCode == Activity.RESULT_OK && data != null && uri != null) {
            folderCommand(KeelCoreService.SELECT_FOLDER, Bundle().apply {
                putString("workspace", target.key)
                putString("uri", uri.toString())
                putInt("flags", data.flags)
            })
        }
    }

    DisposableEffect(context) {
        val callback = Messenger(Handler(Looper.getMainLooper()) { message ->
            if (message.what == KeelCoreService.FOLDER_RESULT) {
                try {
                    val res = JSONObject(message.data.getString("result").orEmpty())
                    check(!res.has("error")) { res.optString("error") }
                    if (message.data.getInt("action") == KeelCoreService.LIST_FOLDERS) {
                        val list = res.getJSONArray("workspaces")
                        folders = (0 until list.length()).map {
                            val w = list.getJSONObject(it)
                            SafWorkspaceChoice(w.getString("key"), w.getString("name"), w.getString("id"),
                                w.optBoolean("bound"), w.optBoolean("writable"))
                        }
                    } else folderCommand(KeelCoreService.LIST_FOLDERS)
                } catch (e: Exception) { folderError = e.message ?: "Folder operation failed" }
                return@Handler true
            }
            if (message.what != KeelCoreService.RESULT) return@Handler false
            try {
                val json = JSONObject(message.data.getString("endpoint").orEmpty())
                check(!json.has("error")) { json.optString("error") }
                val url = Uri.parse(json.getString("url"))
                check(url.scheme == "http" && url.host == "127.0.0.1" && url.port in 1..65535 &&
                    url.userInfo == null && url.query == null && url.fragment == null && url.path.orEmpty().isEmpty())
                val token = json.getString("token")
                check(token.matches(Regex("[0-9a-f]{32}")))
                endpoint = url.buildUpon().path("/").fragment(token).build()
            } catch (e: Exception) { error = e.message ?: "Core connection failed" }
            true
        })
        callbackRef[0] = callback
        val connection = object : ServiceConnection {
            override fun onServiceConnected(name: ComponentName, binder: IBinder) {
                val host = Messenger(binder)
                service = host
                try { host.send(Message.obtain(null, KeelCoreService.OPEN).apply { replyTo = callback }) }
                catch (_: RemoteException) { error = "Core service disconnected" }
            }
            override fun onServiceDisconnected(name: ComponentName) { endpoint = null; service = null; error = "Core service stopped" }
        }
        val bound = context.bindService(Intent(context, KeelCoreService::class.java), connection, Context.BIND_AUTO_CREATE)
        if (!bound) error = "Core service unavailable"
        onDispose {
            chooser[0]?.onReceiveValue(null); chooser[0] = null
            view[0]?.stopLoading(); view[0]?.destroy(); view[0] = null
            callbackRef[0] = null
            if (bound) context.unbindService(connection)
        }
    }
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(8.dp), horizontalArrangement = Arrangement.SpaceBetween) {
            Text("KeelTerm · local core", style = MaterialTheme.typography.titleMedium)
            Row {
                if (endpoint != null) TextButton(onClick = {
                    folders = emptyList()
                    folderCommand(KeelCoreService.LIST_FOLDERS)
                }) { Text("Folders") }
                TextButton(onClick = onClose) { Text("Close") }
            }
        }
        val url = endpoint
        if (url == null) {
            Text(error.ifBlank { "Starting private local core…" }, Modifier.padding(16.dp))
            Text("Build with -PkeelCore=true to embed the shared runtime.", Modifier.padding(16.dp))
        } else {
            key(url.toString()) {
                AndroidView(modifier = Modifier.fillMaxWidth().weight(1f), factory = { ctx ->
                    WebView(ctx).apply {
                        view[0] = this
                        settings.javaScriptEnabled = true
                        settings.domStorageEnabled = true
                        settings.allowFileAccess = false
                        settings.allowContentAccess = false
                        settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                        settings.javaScriptCanOpenWindowsAutomatically = false
                        settings.setSupportMultipleWindows(false)
                        fun sameOrigin(u: Uri) = u.scheme == "http" && u.host == "127.0.0.1" && u.port == url.port && u.userInfo == null
                        webViewClient = object : WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = !sameOrigin(request.url)
                            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                                if (sameOrigin(request.url)) null else WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", emptyMap(), "Blocked".byteInputStream())
                        }
                        webChromeClient = object : WebChromeClient() {
                            override fun onShowFileChooser(webView: WebView?, filePathCallback: ValueCallback<Array<Uri>>?, fileChooserParams: FileChooserParams?): Boolean {
                                chooser[0]?.onReceiveValue(null)
                                chooser[0] = filePathCallback
                                picker.launch(arrayOf("application/wasm", "application/octet-stream"))
                                return true
                            }
                        }
                        loadUrl(url.toString())
                    }
                })
            }
        }
    }
    folders?.let { workspaces ->
        AlertDialog(
            onDismissRequest = { folders = null },
            title = { Text("Workspace folders") },
            text = {
                androidx.compose.foundation.lazy.LazyColumn {
                    if (workspaces.isEmpty()) item { Text("Register a workspace in KeelTerm first.") }
                    if (folderError.isNotBlank()) item { Text(folderError) }
                    items(workspaces.size) { index ->
                        val w = workspaces[index]
                        Column {
                            Text("${w.name} · ${w.id}")
                            Text(when { w.writable -> "Read and create"; w.bound -> "Read only"; else -> "Not connected" })
                            Row {
                                TextButton(onClick = {
                                    selecting = w
                                    try {
                                        treePicker.launch(Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(
                                            Intent.FLAG_GRANT_READ_URI_PERMISSION or
                                                Intent.FLAG_GRANT_WRITE_URI_PERMISSION or
                                                Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION or
                                                Intent.FLAG_GRANT_PREFIX_URI_PERMISSION))
                                    } catch (_: ActivityNotFoundException) {
                                        selecting = null
                                        folderError = "Android folder picker is unavailable"
                                    }
                                }, enabled = selecting == null) { Text(if (w.bound) "Replace folder" else "Choose folder") }
                                if (w.bound) TextButton(onClick = {
                                    folderCommand(KeelCoreService.CLEAR_FOLDER, Bundle().apply { putString("workspace", w.key) })
                                }) { Text("Disconnect") }
                            }
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { folders = null }) { Text("Done") } },
        )
    }

}
