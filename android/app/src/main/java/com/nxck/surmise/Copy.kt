package com.nxck.surmise

import android.content.Context
import com.nxck.surmise.core.gen.BoardView
import com.nxck.surmise.core.gen.CoreException
import java.util.Locale

// The words the engine leaves to the front end. Go answers with codes; each
// code gets one plain line here, and nothing raw from Go reaches the player.

/** The line for a refusal. [length] fills "needs 5 letters". */
fun refusalText(context: Context, e: Throwable, length: Int = 0): String {
    val code = (e as? CoreException)?.code ?: "internal"
    return when (code) {
        "too_short" -> context.getString(R.string.err_too_short, length)
        "not_a_word" -> context.getString(R.string.err_not_a_word)
        "finished" -> context.getString(R.string.err_finished)
        "save_failed" -> context.getString(R.string.err_save_failed)
        "new_puzzle_failed" -> context.getString(R.string.err_new_puzzle_failed)
        "daily_spent" -> context.getString(R.string.err_daily_spent)
        "not_found" -> context.getString(R.string.err_not_found)
        "challenge_spent" -> context.getString(R.string.err_challenge_spent)
        "bad_challenge" -> context.getString(R.string.err_bad_challenge)
        "sprint_over" -> context.getString(R.string.err_sprint_over)
        "offline" -> context.getString(R.string.err_offline)
        "too_many_rooms" -> context.getString(R.string.err_too_many_rooms)
        "bad_room_code" -> context.getString(R.string.err_bad_room_code)
        "no_room" -> context.getString(R.string.err_no_room)
        "restart_daily", "restart_custom", "restart_challenge", "restart_room", "restart_sprint" ->
            context.getString(R.string.err_restart)
        else -> context.getString(R.string.err_other, code)
    }
}

/** The line for a room's note, or null for one that needs no line. */
fun noteText(context: Context, code: String): String? = when (code) {
    "no_room" -> context.getString(R.string.note_no_room)
    "full" -> context.getString(R.string.note_full)
    "started" -> context.getString(R.string.note_started)
    "bad_key" -> context.getString(R.string.note_bad_key)
    "left" -> context.getString(R.string.note_left)
    "unreachable" -> context.getString(R.string.note_unreachable)
    "rooms_off" -> context.getString(R.string.note_rooms_off)
    "save_failed" -> context.getString(R.string.note_save_failed)
    "round_running" -> context.getString(R.string.note_round_running)
    "room_ended" -> context.getString(R.string.note_room_ended)
    "not_playing" -> context.getString(R.string.note_not_playing)
    "reconnecting" -> context.getString(R.string.note_reconnecting)
    "room_closed" -> context.getString(R.string.note_room_closed)
    "refresh_failed" -> context.getString(R.string.note_refresh_failed)
    "updated" -> context.getString(R.string.note_updated)
    else -> null
}

/** A refusal the player can fix by typing: it shakes the row. */
fun isRowRefusal(e: Throwable): Boolean = when ((e as? CoreException)?.code) {
    "too_short", "not_a_word" -> true
    else -> false
}

/** What a board is, for its top bar: "5 letters", "daily, 5 letters". */
fun boardTitle(context: Context, b: BoardView): String = when (b.kind) {
    "daily" -> context.getString(R.string.board_daily, b.length)
    "custom" -> context.getString(R.string.board_custom, b.length)
    "challenge" -> context.getString(R.string.board_challenge, b.length)
    "sprint" -> context.getString(R.string.board_sprint, b.length)
    "room" -> context.getString(R.string.board_room, b.length)
    "random" -> context.getString(R.string.board_practice, b.length)
    else -> context.getString(R.string.letters, b.length)
}

/** A play time as the TUI writes it: 0:42, 12:05, 1:02:09. */
fun clockText(ms: Long): String {
    val s = (ms.coerceAtLeast(0) / 1000)
    val h = s / 3600
    val m = (s / 60) % 60
    val sec = s % 60
    // String.format builds a Formatter (and parses its pattern) per call; the
    // board's clock ticks once a second. The digits still follow the default
    // locale's own zero digit, as %d did (Arabic-Indic, Devanagari, ...).
    val zero = zeroDigit(Locale.getDefault())
    val out = StringBuilder(if (h > 0) 8 else 5)
    if (h > 0) {
        appendLocalized(out, h, 1, zero)
        out.append(':')
        appendLocalized(out, m, 2, zero)
    } else {
        appendLocalized(out, m, 1, zero)
    }
    out.append(':')
    appendLocalized(out, sec, 2, zero)
    return out.toString()
}

private val zeroDigits = java.util.concurrent.ConcurrentHashMap<Locale, Char>()

private fun zeroDigit(locale: Locale): Char =
    zeroDigits.computeIfAbsent(locale) { java.text.DecimalFormatSymbols.getInstance(it).zeroDigit }

/** Appends [n] in the locale's digits, left-padded with its zero to [width]. */
private fun appendLocalized(out: StringBuilder, n: Long, width: Int, zero: Char) {
    val digits = n.toString()
    repeat((width - digits.length).coerceAtLeast(0)) { out.append(zero) }
    for (c in digits) out.append((zero.code + (c - '0')).toChar())
}

/** A count with grouping, as "1,284". */
fun countText(n: Int): String = "%,d".format(n)
