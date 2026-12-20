package com.nxck.surmise

import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

// Formatters are immutable and thread-safe, but building one parses its
// pattern and the default locale: `ofPattern` inside a row is a surprising
// amount of work when a history screen draws dozens of rows and a year grid
// draws a label per month. They are cached by pattern and locale instead; a
// locale change makes a new key, so the next frame uses the new language.
private val patterns = ConcurrentHashMap<Pair<String, Locale>, DateTimeFormatter>()
private val localizedTimes = ConcurrentHashMap<Locale, DateTimeFormatter>()

fun dateFormatter(pattern: String, locale: Locale = Locale.getDefault()): DateTimeFormatter =
    patterns.computeIfAbsent(pattern to locale) { (p, l) -> DateTimeFormatter.ofPattern(p, l) }

fun localizedTimeFormatter(locale: Locale = Locale.getDefault()): DateTimeFormatter =
    localizedTimes.computeIfAbsent(locale) { DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT).withLocale(it) }

/** "sunday, november 1": the same text home always showed, formatted once. */
fun homeDate(day: LocalDate = LocalDate.now()): String =
    day.format(dateFormatter("EEEE, MMMM d")).lowercase(Locale.getDefault())
