package com.androidharness.app.keelterm

import android.database.Cursor
import android.database.MatrixCursor
import android.os.CancellationSignal
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract.Document
import android.provider.DocumentsProvider
import java.io.File
import java.io.FileNotFoundException

/** Debug test fixture only; never serves anything outside its own fixture directory. */
class KeelDocumentsTestProvider : DocumentsProvider() {
    private val data by lazy { File(requireNotNull(context).cacheDir, "keelterm-documents-fixture").apply { mkdirs() } }
    override fun onCreate(): Boolean = true

    private fun file(id: String): File {
        if (id == "root") return data
        require(id.startsWith("root/"))
        val tail = id.removePrefix("root/").split('/')
        require(tail.all { it.isNotEmpty() && !it.startsWith('.') && '\\' !in it })
        return File(data, tail.joinToString("/"))
    }

    override fun queryRoots(projection: Array<out String>?): Cursor =
        MatrixCursor(projection ?: emptyArray())

    override fun queryDocument(documentId: String, projection: Array<out String>?): Cursor =
        entries(projection, listOf(documentId to file(documentId)))

    override fun queryChildDocuments(
        parentDocumentId: String, projection: Array<out String>?, sortOrder: String?,
    ): Cursor = entries(projection, file(parentDocumentId).listFiles().orEmpty().map {
        "$parentDocumentId/${it.name}" to it
    })

    override fun isChildDocument(parentDocumentId: String, documentId: String): Boolean =
        documentId.startsWith("$parentDocumentId/")

    override fun createDocument(parentDocumentId: String, mimeType: String, displayName: String): String {
        require(!displayName.contains('/'))
        val id = "$parentDocumentId/$displayName"
        if (!file(id).createNewFile()) throw FileNotFoundException("exists")
        return id
    }

    override fun openDocument(documentId: String, mode: String, signal: CancellationSignal?): ParcelFileDescriptor =
        ParcelFileDescriptor.open(file(documentId), ParcelFileDescriptor.parseMode(mode))

    private fun entries(projection: Array<out String>?, docs: List<Pair<String, File>>): Cursor {
        val cols = projection ?: arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME,
            Document.COLUMN_MIME_TYPE, Document.COLUMN_FLAGS)
        return MatrixCursor(cols).apply {
            for ((id, f) in docs) {
                if (!f.exists()) continue
                addRow(cols.map {
                    when (it) {
                        Document.COLUMN_DOCUMENT_ID -> id
                        Document.COLUMN_DISPLAY_NAME -> f.name
                        Document.COLUMN_MIME_TYPE -> if (f.isDirectory) Document.MIME_TYPE_DIR else "application/octet-stream"
                        Document.COLUMN_FLAGS -> if (f.isDirectory) Document.FLAG_DIR_SUPPORTS_CREATE else Document.FLAG_SUPPORTS_WRITE
                        else -> null
                    }
                })
            }
        }
    }
}
