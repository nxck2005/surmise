package com.nxck.surmise

import com.nxck.surmise.core.gen.CoreClient
import com.nxck.surmise.core.gen.CoreException
import com.nxck.surmise.core.gen.DeleteRequest
import com.nxck.surmise.core.gen.History
import com.nxck.surmise.core.gen.HistoryItem
import com.nxck.surmise.core.gen.coreJson
import com.nxck.surmise.core.gen.decodeEnvelope
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.fail
import org.junit.Test

class EnvelopeTest {
    private fun history(n: Int) = History(
        (0 until n).map { i ->
            HistoryItem(
                id = "id-$i",
                code = "%06d".format(i),
                kind = if (i % 3 == 0) "daily" else "random",
                status = if (i % 5 == 0) "in_progress" else "won",
                length = 4 + i % 3,
                attempts = i % 7,
                updatedAt = "2026-11-01T10:00:00Z",
                day = "2026-11-01",
                marks = listOf("aagag", "gayga"),
            )
        },
    )

    private val expected = history(100)

    @Test
    fun compactPathDecodesTheWholeValue() = runBlocking {
        val body = coreJson.encodeToString(History.serializer(), expected)
        val compact = CoreClient { _, _ -> """{"ok":$body}""" }
        assertEquals(expected, compact.historyList())
    }

    @Test
    fun spacedAndPaddedEnvelopesDecodeTheWholeValue() = runBlocking {
        val body = coreJson.encodeToString(History.serializer(), expected)
        // A space after the colon takes the general reader; a trailing newline
        // or leading whitespace also forces the fallback path.
        val spaced = CoreClient { _, _ -> """{"ok": $body}""" }
        assertEquals(expected, spaced.historyList())
        val padded = CoreClient { _, _ -> " \n{\"ok\": $body}\n\t " }
        assertEquals(expected, padded.historyList())
        assertEquals(expected, decodeEnvelope("""{"ok": $body}""", History.serializer()))
        assertEquals(expected, decodeEnvelope(" \n{\"ok\": $body}\n\t ", History.serializer()))
    }

    @Test
    fun bracesQuotesEscapesAndUnicodeSurviveEveryPath() = runBlocking {
        val odd = History(
            listOf(
                HistoryItem(
                    id = "id-{brace}-\"quote\"-\\slash",
                    code = "000001",
                    kind = "random",
                    status = "won",
                    length = 5,
                    attempts = 3,
                    updatedAt = "2026-11-01T10:00:00Z",
                    daily = "d\"q\\b\nline",
                    day = "2026-11-01",
                    marks = listOf("ggggg"),
                ),
                HistoryItem(
                    id = "日本語-🎉-{x}",
                    code = "000002",
                    kind = "daily",
                    status = "lost",
                    length = 4,
                    attempts = 5,
                    updatedAt = "2026-10-31T09:30:00Z",
                    daily = "2026-10-31",
                    day = "2026-10-31",
                    marks = listOf("ayay", "{\"nested\":true}"),
                ),
            ),
        )
        val body = coreJson.encodeToString(History.serializer(), odd)
        assertEquals(odd, CoreClient { _, _ -> """{"ok":$body}""" }.historyList())
        assertEquals(odd, CoreClient { _, _ -> " \n{\"ok\":$body}\n" }.historyList())
        assertEquals(odd, decodeEnvelope(" \n{\"ok\": $body}\n", History.serializer()))
    }

    @Test
    fun answerlessSuccessDecodesUnit() = runBlocking {
        CoreClient { _, _ -> """{"ok":{}}""" }.historyDelete(DeleteRequest("id"))
        CoreClient { _, _ -> " \n{\"ok\":{}}\n" }.historyDelete(DeleteRequest("id"))
        assertEquals(Unit, decodeEnvelope("""{"ok":{}}""", null))
        assertEquals(Unit, decodeEnvelope(" \n{\"ok\":{}}\n", null))
    }

    @Test
    fun nullOkFailsForANonNullSerializer() = runBlocking {
        val compact = CoreClient { _, _ -> """{"ok":null}""" }
        try {
            compact.historyList()
            fail("expected decode failure")
        } catch (_: Exception) {
        }
        val padded = CoreClient { _, _ -> " \n{\"ok\":null}\n" }
        try {
            padded.historyList()
            fail("expected decode failure")
        } catch (_: Exception) {
        }
        try {
            decodeEnvelope(" \n{\"ok\":null}\n", History.serializer())
            fail("expected decode failure")
        } catch (_: Exception) {
        }
    }

    @Test
    fun errorEnvelopesStillRaise() {
        val client = CoreClient { _, _ -> """{"err":{"code":"not_found","detail":"gone"}}""" }
        try {
            runBlocking { client.historyList() }
            fail("expected CoreException")
        } catch (e: CoreException) {
            assertEquals("not_found", e.code)
            assertEquals("gone", e.detail)
        }
    }

    @Test
    fun anAnswerlessMethodStillRaisesAnError() {
        val client = CoreClient { _, _ -> """{"err":{"code":"save_failed","detail":"disk"}}""" }
        try {
            runBlocking { client.historyDelete(DeleteRequest("id")) }
            fail("expected CoreException")
        } catch (e: CoreException) {
            assertEquals("save_failed", e.code)
        }
    }
}
