package com.nxck.surmise.board

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.keyframes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.key.utf16CodePoint
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.min
import com.nxck.surmise.R
import com.nxck.surmise.TopBar
import com.nxck.surmise.boardTitle
import com.nxck.surmise.clockText
import com.nxck.surmise.core.gen.BoardView
import com.nxck.surmise.core.gen.DailyRow
import com.nxck.surmise.core.gen.DailyView
import com.nxck.surmise.design.CapsuleButton
import com.nxck.surmise.design.CapsuleShape
import com.nxck.surmise.design.CapsuleStyle
import com.nxck.surmise.design.FLIP_STAGGER_MS
import com.nxck.surmise.design.Keyboard
import com.nxck.surmise.design.SurmiseText
import com.nxck.surmise.design.SurmiseTheme
import com.nxck.surmise.design.Tile
import com.nxck.surmise.design.TileGap
import com.nxck.surmise.design.TileSize
import com.nxck.surmise.design.TileState
import com.nxck.surmise.design.rememberHaptics
import com.nxck.surmise.keyStateOf
import com.nxck.surmise.refusalText
import com.nxck.surmise.tileStateOf
import kotlinx.coroutines.delay

/** How long a refusal stays on screen. */
private const val NOTE_MS = 1800L

/** The gap between neighbours in a win's hop, and one hop's length. */
private const val HOP_STAGGER_MS = 80
private const val HOP_MS = 300

/** The board screen: the grid, a line for notes, the keyboard and the result sheet. */
@Composable
fun BoardScreen(
    model: BoardModel,
    onBack: () -> Unit,
    onHome: () -> Unit,
    onShare: (String) -> Unit,
    title: String? = null,
    subtitle: String? = null,
    trailing: (@Composable () -> Unit)? = null,
    sheet: (@Composable () -> Unit)? = null,
    /** Today's dailies, for a daily board's trio line and its next. */
    daily: DailyView? = null,
) {
    val v = model.view
    val context = LocalContext.current
    val haptics = rememberHaptics()
    val motion = SurmiseTheme.motion
    val moving = motion.enabled
    val tokens = SurmiseTheme.tokens

    // The keys show what the board showed before the row now turning, so a
    // key never gives a tile's mark away before the tile does.
    var keys by remember { mutableStateOf(v.keys) }
    if (model.revealing < 0 && keys != v.keys) keys = v.keys
    // The keyboard's answer per letter changes only when a row lands. It was
    // rebuilt (and its 26 key states re-derived) on every typed letter.
    val keyStates = remember(keys) { keys.entries.associate { (k, m) -> k.first() to keyStateOf(m) } }

    val shake = remember { Animatable(0f) }
    LaunchedEffect(model.shakes) {
        if (model.shakes == 0) return@LaunchedEffect
        haptics.reject()
        if (moving) {
            val step = motion.ms(360) / 5
            shake.animateTo(0f, keyframes {
                durationMillis = step * 5
                -motion.reach(8f) at step
                motion.reach(8f) at step * 2
                -motion.reach(6f) at step * 3
                motion.reach(6f) at step * 4
            })
        }
    }

    // A win's row hops tile by tile once it has turned over, then the sheet.
    var hopping by remember { mutableIntStateOf(-1) }
    val landed = remember { mutableIntStateOf(0) }
    val turning = model.revealing
    LaunchedEffect(turning) { landed.intValue = 0 }

    LaunchedEffect(model.notes) {
        if (model.note != null) {
            delay(NOTE_MS)
            model.clearNote()
        }
    }

    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    Box(
        Modifier
            .fillMaxSize()
            .background(tokens.canvas)
            .focusRequester(focus)
            .focusable()
            .onKeyEvent { e -> hardwareKey(model, e) },
    ) {
        Column(Modifier.fillMaxSize().safeDrawingPadding().padding(bottom = 8.dp)) {
            TopBar(
                title = title ?: boardTitle(context, v),
                subtitle = subtitle,
                onBack = onBack,
                modifier = Modifier.padding(top = 8.dp),
            ) {
                if (trailing != null) trailing() else Clock(v, model.viewAt)
            }
            if (v.kind == "daily" && daily != null) TrioLine(daily, v, Modifier.align(Alignment.CenterHorizontally).padding(top = 6.dp))
            // Centred in its space; with the result up, small and at the top,
            // so the finished grid shows above the sheet.
            val under = model.sheet && model.result != null
            BoxWithConstraints(
                Modifier.fillMaxWidth().weight(1f).padding(top = 20.dp, bottom = 12.dp),
                contentAlignment = if (under) Alignment.TopCenter else Alignment.Center,
            ) {
                val fit = tileSize(maxWidth, maxHeight, v.length, v.maxAttempts)
                val size = if (under) min(fit, SheetTileSize) else fit
                Grid(
                    v = v,
                    size = size,
                    shakeX = shake.value,
                    revealing = turning,
                    hopping = hopping,
                    onTrim = model::trim,
                    onLanded = {
                        haptics.tick()
                        landed.intValue++
                        if (landed.intValue == v.length) {
                            if (v.status == "won") {
                                haptics.confirm()
                                hopping = turning
                            } else {
                                model.revealed()
                            }
                        }
                    },
                    onHopped = {
                        hopping = -1
                        model.revealed()
                    },
                    moving = moving,
                )
            }
            NoteLine(model, Modifier.fillMaxWidth().height(72.dp))
            Keyboard(
                states = keyStates,
                onLetter = { haptics.tick(); model.type(it) },
                onEnter = model::submit,
                onDelete = model::delete,
                enterLabel = stringResource(R.string.key_enter),
                deleteLabel = stringResource(R.string.key_delete),
            )
        }
        if (sheet != null) sheet() else ResultSheet(model, onShare = onShare, onHome = onHome, daily = daily)
    }
}

private fun hardwareKey(model: BoardModel, e: androidx.compose.ui.input.key.KeyEvent): Boolean {
    if (e.type != KeyEventType.KeyDown) return false
    when (e.key) {
        Key.Enter, Key.NumPadEnter -> model.submit()
        Key.Backspace -> model.delete()
        else -> {
            val c = e.utf16CodePoint.toChar()
            if (c !in 'a'..'z' && c !in 'A'..'Z') return false
            model.type(c)
        }
    }
    return true
}

/** A tile's size while the result sheet is up over the grid. */
private val SheetTileSize = 34.dp

/**
 * Where a daily board stands among today's three: a bar each, green when
 * over, orange for this one, grey when not started; then "N of 3".
 */
@Composable
private fun TrioLine(daily: DailyView, v: BoardView, modifier: Modifier) {
    val tokens = SurmiseTheme.tokens
    val over = { r: DailyRow -> r.state == "won" || r.state == "lost" || r.state == "spent" }
    val thisOver = v.status == "won" || v.status == "lost"
    val rows = daily.rows.sortedBy { it.length }
    val done = rows.count { if (it.length == v.length) thisOver else over(it) }
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
        for (r in rows) {
            val color = when {
                r.length == v.length -> if (thisOver) tokens.tiles.correct.fill else tokens.action
                over(r) -> tokens.tiles.correct.fill
                else -> if (tokens.dark) tokens.highlight else tokens.chartNeutral
            }
            Box(Modifier.width(18.dp).height(4.dp).background(color, CapsuleShape))
        }
        SurmiseText(
            stringResource(R.string.trio_progress, done),
            SurmiseTheme.type.footnote,
            tokens.inkMuted,
            Modifier.padding(start = 4.dp),
        )
    }
}

/** The largest tile, up to the design's, that fits the grid in the space. */
private fun tileSize(w: Dp, h: Dp, cols: Int, rows: Int): Dp {
    if (cols <= 0 || rows <= 0) return TileSize
    val byWidth = (w - 32.dp - TileGap * (cols - 1)) / cols
    val byHeight = (h - TileGap * (rows - 1)) / rows
    return min(TileSize, min(byWidth, byHeight))
}

@Composable
private fun Clock(v: BoardView, at: Long) {
    var now by remember { mutableLongStateOf(android.os.SystemClock.uptimeMillis()) }
    LaunchedEffect(v.running, at) {
        now = android.os.SystemClock.uptimeMillis()
        while (v.running) {
            delay(1000 - (now - at) % 1000)
            now = android.os.SystemClock.uptimeMillis()
        }
    }
    val ms = v.elapsedMs + if (v.running) now - at else 0
    SurmiseText(clockText(ms), SurmiseTheme.type.clock, SurmiseTheme.tokens.inkDim, maxLines = 1)
}

@Composable
private fun Grid(
    v: BoardView,
    size: Dp,
    shakeX: Float,
    revealing: Int,
    hopping: Int,
    onTrim: (Int) -> Unit,
    onLanded: () -> Unit,
    onHopped: () -> Unit,
    moving: Boolean,
) {
    val done = v.status == "won" || v.status == "lost"
    val current = if (done) -1 else v.rows.size
    Column(verticalArrangement = Arrangement.spacedBy(TileGap), horizontalAlignment = Alignment.CenterHorizontally) {
        for (r in 0 until v.maxAttempts) {
            val row = v.rows.getOrNull(r)
            Row(
                horizontalArrangement = Arrangement.spacedBy(TileGap),
                modifier = if (r == current) Modifier.graphicsLayer { translationX = shakeX * density } else Modifier,
            ) {
                for (c in 0 until v.length) {
                    val (letter, state) = when {
                        row != null -> row.guess.getOrNull(c) to tileStateOf(row.marks.getOrElse(c) { "" })
                        r == current -> when {
                            c < v.typing.length -> v.typing[c] to TileState.Typed
                            c == v.typing.length -> null to TileState.Cursor
                            else -> null to TileState.Ready
                        }
                        else -> null to TileState.Empty
                    }
                    HopBox(hop = r == hopping, index = c, last = c == v.length - 1, moving = moving, onDone = onHopped) {
                        Tile(
                            letter = letter,
                            state = state,
                            size = size,
                            flipDelayMs = if (r == revealing) c * SurmiseTheme.motion.ms(FLIP_STAGGER_MS) else 0,
                            onFlipped = { if (r == revealing) onLanded() },
                            modifier = if (r == current && c < v.typing.length) {
                                Modifier.clickable(
                                    interactionSource = remember { MutableInteractionSource() },
                                    indication = null,
                                ) { onTrim(c) }
                            } else {
                                Modifier
                            },
                        )
                    }
                }
            }
        }
    }
}

/** A tile's lift in a win's hop: up and back, after its neighbours on the left. */
@Composable
private fun HopBox(hop: Boolean, index: Int, last: Boolean, moving: Boolean, onDone: () -> Unit, content: @Composable () -> Unit) {
    val y = remember { Animatable(0f) }
    val motion = SurmiseTheme.motion
    LaunchedEffect(hop) {
        if (!hop) return@LaunchedEffect
        if (moving) {
            y.animateTo(0f, keyframes {
                durationMillis = motion.ms(HOP_MS)
                delayMillis = index * motion.ms(HOP_STAGGER_MS)
                -motion.reach(10f) at motion.ms(HOP_MS) * 4 / 10
            })
        }
        if (last) onDone()
    }
    Box(Modifier.graphicsLayer { translationY = y.value * density }) { content() }
}

/** The line between the grid and the keyboard: a refusal, or the done line. */
@Composable
private fun NoteLine(model: BoardModel, modifier: Modifier) {
    val tokens = SurmiseTheme.tokens
    val type = SurmiseTheme.type
    val context = LocalContext.current
    val v = model.view
    Box(modifier, contentAlignment = Alignment.Center) {
        val note = model.note
        when {
            note != null -> SurmiseText(
                refusalText(context, note, v.length),
                type.body,
                tokens.ink,
                modifier = Modifier
                    .background(tokens.card, CapsuleShape)
                    .border(1.dp, tokens.highlight, CapsuleShape)
                    .padding(horizontal = 14.dp, vertical = 8.dp),
            )
            model.done && model.revealing < 0 && !model.sheet && model.result != null -> Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                CapsuleButton(stringResource(R.string.see_result), model::openResult)
                if (model.result?.next == "random") {
                    CapsuleButton(stringResource(R.string.play_again), model::next, style = CapsuleStyle.Secondary)
                }
            }
            else -> Spacer(Modifier)
        }
    }
}
