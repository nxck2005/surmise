package com.nxck.surmise

import org.junit.Assert.assertEquals
import org.junit.Test

class ClockTextTest {
    private fun withLocale(locale: java.util.Locale, block: () -> Unit) {
        val previous = java.util.Locale.getDefault()
        java.util.Locale.setDefault(locale)
        try {
            block()
        } finally {
            java.util.Locale.setDefault(previous)
        }
    }

    private fun expected(ms: Long, locale: java.util.Locale): String {
        val s = ms / 1000
        val h = s / 3600
        val m = (s / 60) % 60
        val sec = s % 60
        return if (h > 0) {
            "%d:%02d:%02d".format(locale, h, m, sec)
        } else {
            "%d:%02d".format(locale, m, sec)
        }
    }

    @Test
    fun matchesTheOldFormattedOutput() {
        val cases = listOf(0L, 9_000L, 42_000L, 65_000L, 359_900L, 3_600_000L, 3_729_000L, 86_399_000L)
        withLocale(java.util.Locale.US) {
            for (ms in cases) assertEquals("ms=$ms", expected(ms, java.util.Locale.US), clockText(ms))
        }
    }

    @Test
    fun keepsTheLocalesDigits() {
        val arabic = java.util.Locale.forLanguageTag("ar-EG")
        withLocale(arabic) {
            assertEquals(expected(3_729_000L, arabic), clockText(3_729_000L))
            assertEquals(expected(65_000L, arabic), clockText(65_000L))
        }
    }
}
