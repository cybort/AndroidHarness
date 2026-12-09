package com.androidharness.app.keelterm

import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.net.Uri
import android.os.CancellationSignal
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import org.json.JSONObject
import java.io.IOException
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/** A broker-authored, path-free error safe to send to the tool caller. */
internal class SafCreateNameException(message: String) : IOException(message)

/**
 * Owns persisted tree associations in the private :keelcore process. A binding token
 * changes whenever a tree is (re)selected, so old tool approvals cannot follow it.
 */
internal class SafWorkspaceBroker(
    context: Context,
    private val persistPermission: (Uri, Int) -> Unit = context.contentResolver::takePersistableUriPermission,
    private val hasPermission: (Uri, Int) -> Boolean = { uri, modes ->
        context.contentResolver.persistedUriPermissions.any {
            it.uri == uri && (modes and READ == 0 || it.isReadPermission) &&
                (modes and WRITE == 0 || it.isWritePermission)
        }
    },
) {
    private val resolver = context.contentResolver
    private val bindings = context.getSharedPreferences("keel-saf-bindings-v1", Context.MODE_PRIVATE)
    private val workspaceLocks = ConcurrentHashMap<String, Any>()
    // SAF has no portable EXCL mode. Serialize this app's creates for a tree even
    // when two Go workspaces deliberately bind to that same tree.
    private val treeWriteLock = Any()

    internal data class Selection(val token: String, val writable: Boolean)

    private data class Binding(val tree: Uri, val token: String, val modes: Int)

    fun select(workspace: String, tree: Uri, flags: Int): Selection = locked(workspace) {
        require(tree.scheme == ContentResolver.SCHEME_CONTENT && DocumentsContract.isTreeUri(tree))
        val modes = flags and MODE_MASK
        require(modes and READ != 0) { "Folder selection did not grant read access" }
        val root = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        persistPermission(tree, modes)
        val meta = metadata(root, null)
        check(meta.mime == Document.MIME_TYPE_DIR) { "Selection is not a folder" }
        val value = Binding(tree, UUID.randomUUID().toString(), modes)
        check(bindings.edit().putString(workspace, JSONObject()
            .put("tree", value.tree.toString()).put("token", value.token).put("modes", value.modes)
            .toString()).commit()) { "Could not save folder grant" }
        Selection(value.token, modes and WRITE != 0)
    }

    fun clear(workspace: String) = locked(workspace) {
        // Do not release an OS grant shared with another workspace or app feature.
        check(bindings.edit().remove(workspace).commit()) { "Could not remove folder binding" }
    }

    fun current(workspace: String): Selection? = locked(workspace) {
        val b = binding(workspace) ?: return@locked null
        if (!granted(b, READ)) return@locked null
        Selection(b.token, granted(b, WRITE))
    }

    /** The descriptor is borrowed and valid only during [consume]. It can be a pipe. */
    fun <T> read(
        workspace: String, token: String, segments: List<String>,
        cancellation: CancellationSignal?, authorize: () -> Unit, consume: (Int) -> T,
    ): T = locked(workspace) {
        val b = requireBinding(workspace, token, READ)
        requirePath(segments)
        val parent = directory(b, segments.dropLast(1), cancellation)
        val leaf = child(b, parent, segments.last(), cancellation) ?: throw IOException("Document not found")
        if (leaf.mime == Document.MIME_TYPE_DIR || leaf.flags and Document.FLAG_VIRTUAL_DOCUMENT != 0) {
            throw IOException("Document does not expose readable file bytes")
        }
        requireBinding(workspace, token, READ)
        cancellation?.throwIfCanceled()
        authorize()
        val uri = DocumentsContract.buildDocumentUriUsingTree(b.tree, leaf.id)
        val descriptor = resolver.openFileDescriptor(uri, "r", cancellation) ?: throw IOException("Could not open document")
        descriptor.use {
            val result = consume(it.fd)
            it.checkError()
            result
        }
    }

    /** Request a new document only. Never open an existing or auto-renamed URI for write. */
    fun <T> create(
        workspace: String, token: String, segments: List<String>,
        cancellation: CancellationSignal?, authorize: () -> Unit, consume: (Int) -> T,
    ): T = locked(workspace) {
        synchronized(treeWriteLock) {
            val b = requireBinding(workspace, token, READ or WRITE)
            requirePath(segments)
            val name = segments.last()
            requirePortableCreateName(name)
            val parent = directory(b, segments.dropLast(1), cancellation)
            if (parent.flags and Document.FLAG_DIR_SUPPORTS_CREATE == 0) throw IOException("Folder does not support new files")
            val prior = children(b, parent, name, cancellation)
            if (prior.match != null) throw IOException("Document already exists")
            requireBinding(workspace, token, READ or WRITE)
            cancellation?.throwIfCanceled()
            authorize()
            val parentUri = DocumentsContract.buildDocumentUriUsingTree(b.tree, parent.id)
            val created = DocumentsContract.createDocument(resolver, parentUri, "application/octet-stream", name)
                ?: throw IOException("Provider refused to create a document")
            // SAF does not guarantee an exact create, or an ownership token suitable
            // for rollback. A returned URI is not proof that nobody else owns or
            // is now using that document. Never delete it or an inferred name.
            val uri = try {
                if (created.authority != b.tree.authority ||
                    !DocumentsContract.isDocumentUri(resolverContext, created)
                ) throw unverifiedCreate()
                val newId = DocumentsContract.getDocumentId(created)
                if (newId in prior.ids) throw unverifiedCreate()
                val found = child(b, parent, name, cancellation)
                if (found == null || found.id != newId || found.mime == Document.MIME_TYPE_DIR ||
                    found.flags and Document.FLAG_SUPPORTS_WRITE == 0
                ) throw unverifiedCreate()
                DocumentsContract.buildDocumentUriUsingTree(b.tree, newId)
            } catch (e: SafCreateNameException) {
                throw e
            } catch (_: Exception) {
                throw unverifiedCreate()
            }
            requireBinding(workspace, token, READ or WRITE)
            cancellation?.throwIfCanceled()
            authorize()
            val descriptor = resolver.openFileDescriptor(uri, "w", cancellation) ?: throw IOException("Could not open new document")
            try {
                consume(descriptor.fd).also { descriptor.close() }
            } catch (e: Exception) {
                runCatching { descriptor.closeWithError("KeelTerm document write did not complete") }
                throw e
            }
        }
    }

    private val resolverContext = context.applicationContext

    // Android's file-system provider substitutes FAT-incompatible characters
    // and shortens names past 255 UTF-8 bytes. Do not make that mutating request.
    // Other providers may still rewrite names, so verify exact identity afterward.
    private fun requirePortableCreateName(name: String) {
        if (name.toByteArray(Charsets.UTF_8).size > 255 ||
            name.any { it < ' ' || it == '\u007f' || it in "\"*/:<>?\\|" }
        ) {
            throw SafCreateNameException("The requested filename may be rewritten; no create was requested")
        }
    }

    private fun unverifiedCreate() = SafCreateNameException(
        "Provider did not confirm an exact new document; no content written. " +
            "An empty document may remain; check the selected folder.",
    )

    private fun requirePath(segments: List<String>) {
        require(segments.isNotEmpty() && segments.size <= 128)
        require(segments.all {
            val lower = it.lowercase()
            it.isNotEmpty() && !it.startsWith(".") && it.none { c -> c in "/\\:\u0000" } &&
                lower !in PROTECTED
        }) { "Invalid workspace-relative document path" }
    }

    private fun binding(workspace: String): Binding? = bindings.getString(workspace, null)?.let {
        val j = JSONObject(it)
        Binding(Uri.parse(j.getString("tree")), j.getString("token"), j.getInt("modes"))
    }

    private fun requireBinding(workspace: String, token: String, modes: Int): Binding {
        val b = binding(workspace) ?: throw SecurityException("No folder bound to this workspace")
        if (token != b.token || !granted(b, modes)) throw SecurityException("Folder grant changed or was revoked")
        return b
    }

    private fun granted(b: Binding, modes: Int): Boolean =
        b.modes and modes == modes && hasPermission(b.tree, modes)

    private fun <T> locked(workspace: String, block: () -> T): T {
        require(workspace.matches(WORKSPACE_KEY)) { "Invalid workspace binding key" }
        return synchronized(workspaceLocks.computeIfAbsent(workspace) { Any() }) { block() }
    }

    private data class Meta(val id: String, val name: String, val mime: String, val flags: Int)
    private data class Children(val match: Meta?, val ids: Set<String>)

    private fun Cursor.meta(): Meta = Meta(getString(0), getString(1), getString(2), getInt(3))

    private fun metadata(uri: Uri, cancellation: CancellationSignal?): Meta =
        resolver.query(uri, PROJECTION, null, null, null, cancellation)?.use {
            if (!it.moveToNext()) throw IOException("Folder is not available")
            val meta = it.meta()
            if (it.moveToNext()) throw IOException("Ambiguous folder metadata")
            meta
        } ?: throw IOException("Provider did not return folder metadata")

    private fun directory(b: Binding, segments: List<String>, cancellation: CancellationSignal?): Meta {
        val root = DocumentsContract.buildDocumentUriUsingTree(b.tree, DocumentsContract.getTreeDocumentId(b.tree))
        var parent = metadata(root, cancellation)
        for (name in segments) {
            parent = child(b, parent, name, cancellation) ?: throw IOException("Folder not found")
        }
        if (parent.mime != Document.MIME_TYPE_DIR) throw IOException("Parent is not a folder")
        return parent
    }

    private fun child(b: Binding, parent: Meta, name: String, cancellation: CancellationSignal?): Meta? =
        children(b, parent, name, cancellation, keepIds = false).match

    private fun children(
        b: Binding, parent: Meta, name: String, cancellation: CancellationSignal?, keepIds: Boolean = true,
    ): Children {
        if (parent.mime != Document.MIME_TYPE_DIR) throw IOException("Parent is not a folder")
        val uri = DocumentsContract.buildChildDocumentsUriUsingTree(b.tree, parent.id)
        return resolver.query(uri, PROJECTION, null, null, null, cancellation)?.use {
            if (it.extras.getBoolean(DocumentsContract.EXTRA_LOADING) ||
                !it.extras.getCharSequence(DocumentsContract.EXTRA_ERROR).isNullOrEmpty()) {
                throw IOException("Provider returned an incomplete directory listing")
            }
            val ids = if (keepIds) HashSet<String>() else null
            var match: Meta? = null
            var count = 0
            while (it.moveToNext()) {
                cancellation?.throwIfCanceled()
                if (++count > 100_000) throw IOException("Folder too large for an unindexed provider lookup")
                ids?.add(it.getString(0))
                if (it.getString(1) != name) continue
                if (match != null) throw IOException("Ambiguous document name")
                match = it.meta()
            }
            Children(match, ids ?: emptySet())
        } ?: throw IOException("Provider did not return folder contents")
    }

    private companion object {
        const val READ = Intent.FLAG_GRANT_READ_URI_PERMISSION
        const val WRITE = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
        const val MODE_MASK = READ or WRITE
        val WORKSPACE_KEY = Regex("[a-f0-9]{64}")
        val PROTECTED = setOf("credentials", "secrets", "id_rsa", "id_ed25519")
        val PROJECTION = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME,
            Document.COLUMN_MIME_TYPE, Document.COLUMN_FLAGS)
    }
}
