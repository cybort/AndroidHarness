package com.androidharness.app.keelterm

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
    DisposableEffect(context) {
        val callback = Messenger(Handler(Looper.getMainLooper()) { message ->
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
        val connection = object : ServiceConnection {
            override fun onServiceConnected(name: ComponentName, binder: IBinder) {
                try { Messenger(binder).send(Message.obtain(null, KeelCoreService.OPEN).apply { replyTo = callback }) }
                catch (_: RemoteException) { error = "Core service disconnected" }
            }
            override fun onServiceDisconnected(name: ComponentName) { endpoint = null; error = "Core service stopped" }
        }
        val bound = context.bindService(Intent(context, KeelCoreService::class.java), connection, Context.BIND_AUTO_CREATE)
        if (!bound) error = "Core service unavailable"
        onDispose {
            chooser[0]?.onReceiveValue(null); chooser[0] = null
            view[0]?.stopLoading(); view[0]?.destroy(); view[0] = null
            if (bound) context.unbindService(connection)
        }
    }
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(8.dp), horizontalArrangement = Arrangement.SpaceBetween) {
            Text("KeelTerm · local core", style = MaterialTheme.typography.titleMedium)
            TextButton(onClick = onClose) { Text("Close") }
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
}
