package com.nxck.surmise

import com.nxck.surmise.history.HistoryFilter
import com.nxck.surmise.history.shortDate
import com.nxck.surmise.core.gen.HistoryItem
import org.junit.Assert.assertEquals
import org.junit.Test

// The history's filters are the TUI's three fields: length, kind, status.
class HistoryFilterTest {
    private fun ids(f: HistoryFilter) = historyItems.filter(f::matches).map { it.id }

    @Test
    fun anyLetsEverythingThrough() = assertEquals(historyItems.map { it.id }, ids(HistoryFilter()))

    @Test
    fun theFieldsCombine() {
        assertEquals(listOf("d-4", "r-4-9"), ids(HistoryFilter(length = 4)))
        assertEquals(listOf("r-4-9"), ids(HistoryFilter(length = 4, kind = "random")))
        assertEquals(listOf("d-4", "r-4-9"), ids(HistoryFilter(status = "won")))
        assertEquals(emptyList<String>(), ids(HistoryFilter(length = 6, status = "won")))
    }

    @Test
    fun aDayKeepsOnlyItsOwn() {
        val items = historyItems.mapIndexed { i, it -> it.copy(day = if (i < 2) "2026-11-01" else "2026-10-30") }
        assertEquals(listOf("r-5-1", "d-4"), items.filter(HistoryFilter(day = "2026-11-01")::matches).map { it.id })
        assertEquals(listOf("c-6"), items.filter(HistoryFilter(day = "2026-10-30", length = 6)::matches).map { it.id })
    }

    @Test
    fun aBadTimeIsBlankNotACrash() = assertEquals("", shortDate("yesterday"))

    @Test
    fun rowsGroupUnderTheirDayNewestFirst() {
        val groups = com.nxck.surmise.history.groupByDay(historyItems)
        assertEquals(
            listOf("2026-11-01", "2026-10-31", "2026-10-29"),
            groups.map { it.first.toString() },
        )
        assertEquals(listOf("r-5-1", "d-4"), groups[0].second.map { it.id })
    }

    @Test
    fun aMalformedDayFallsBackPerRow() {
        val a = historyItems[0].copy(id = "a", day = "not-a-day", updatedAt = "2026-11-01T12:00:00Z")
        val b = historyItems[1].copy(id = "b", day = "not-a-day", updatedAt = "2026-10-30T12:00:00Z")
        val groups = com.nxck.surmise.history.groupByDay(listOf(a, b))
        val expected = listOf("2026-11-01T12:00:00Z", "2026-10-30T12:00:00Z").map {
            java.time.OffsetDateTime.parse(it).atZoneSameInstant(java.time.ZoneId.systemDefault()).toLocalDate()
        }
        assertEquals(expected, groups.map { it.first })
        assertEquals(listOf(listOf("a"), listOf("b")), groups.map { it.second.map(HistoryItem::id) })
    }

    @Test
    fun anEmptyDayUsesEachRowsOwnTime() {
        val a = historyItems[0].copy(id = "a", day = "", updatedAt = "2026-11-01T12:00:00Z")
        val b = historyItems[1].copy(id = "b", day = "", updatedAt = "2026-10-30T12:00:00Z")
        val groups = com.nxck.surmise.history.groupByDay(listOf(a, b))
        assertEquals(2, groups.size)
        assertEquals(listOf(listOf("a"), listOf("b")), groups.map { it.second.map(HistoryItem::id) })
    }

    @Test
    fun aDayHeadingNamesTheWeekdayAndTheYearOnlyWhenItDiffers() {
        val today = java.time.LocalDate.of(2026, 11, 6)
        assertEquals("wednesday, nov 4", com.nxck.surmise.history.dayHeading(java.time.LocalDate.of(2026, 11, 4), today))
        assertEquals("monday, dec 1, 2025", com.nxck.surmise.history.dayHeading(java.time.LocalDate.of(2025, 12, 1), today))
    }

    @Test
    fun marksBecomeColoursOnly() {
        assertEquals(
            listOf(listOf("absent", "present", "correct")),
            com.nxck.surmise.history.miniMarks(listOf("ayg")),
        )
    }
}
