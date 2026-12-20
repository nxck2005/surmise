package com.nxck.surmise

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.nxck.surmise.design.KeyState
import com.nxck.surmise.design.Radii
import com.nxck.surmise.design.SquircleShape
import com.nxck.surmise.design.SurmiseTheme
import com.nxck.surmise.design.SurmiseTokens
import com.nxck.surmise.design.TileState

// The engine names marks as strings ("correct", "present", "absent"); these
// turn them into the design module's states and fills.

fun tileStateOf(mark: String): TileState = when (mark) {
    "correct" -> TileState.Correct
    "present" -> TileState.Present
    else -> TileState.Absent
}

fun keyStateOf(mark: String): KeyState = when (mark) {
    "correct" -> KeyState.Correct
    "present" -> KeyState.Present
    else -> KeyState.Spent
}

/** The fill of a scored mini tile, or null for one not played yet. */
fun markFill(tokens: SurmiseTokens, mark: String?): Color? = when (mark) {
    "correct" -> tokens.tiles.correct.fill
    "present" -> tokens.tiles.present.fill
    "absent" -> tokens.tiles.absent.fill
    else -> null
}

/**
 * A board drawn as marks only, no letters: the daily card's three boards and
 * a history row. [marks] is one list per guess; rows past them are outlines.
 *
 * The cells stay composables on purpose: Modifier.border draws its ring as a
 * clipped doubled stroke, and a Canvas version of the same shape changed the
 * antialiasing on every ring. These boards are static and few, so the nodes
 * are not the hot path.
 */
@Composable
fun MiniBoard(
    length: Int,
    rows: Int,
    marks: List<List<String>>,
    modifier: Modifier = Modifier,
    cell: Dp = 10.dp,
    gap: Dp = 2.dp,
) {
    val tokens = SurmiseTheme.tokens
    val shape = remember { SquircleShape(Radii.miniTile) }
    // One modifier chain for every filled cell and one for every empty cell:
    // they are immutable values, and a 6×6 board used to build 49 of them.
    val filled = Modifier.size(cell).clip(shape)
    val empty = filled.border(1.dp, tokens.tileEmpty, shape)
    Column(modifier, verticalArrangement = Arrangement.spacedBy(gap)) {
        if (length <= 0 || rows <= 0) return@Column
        for (r in 0 until rows) {
            Row(horizontalArrangement = Arrangement.spacedBy(gap)) {
                for (c in 0 until length) {
                    val fill = markFill(tokens, marks.getOrNull(r)?.getOrNull(c))
                    if (fill != null) {
                        Box(filled.background(fill))
                    } else {
                        Box(empty)
                    }
                }
            }
        }
    }
}
