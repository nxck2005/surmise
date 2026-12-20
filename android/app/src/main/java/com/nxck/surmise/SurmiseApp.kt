package com.nxck.surmise

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.provider.Settings as SystemSettings
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.core.view.WindowCompat
import com.nxck.surmise.core.gen.SettingsPatch
import com.nxck.surmise.settings.AboutScreen
import com.nxck.surmise.settings.HowToScreen
import com.nxck.surmise.settings.SettingsActions
import com.nxck.surmise.settings.SettingsScreen
import com.nxck.surmise.settings.SettingsState
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import com.nxck.surmise.board.BoardScreen
import com.nxck.surmise.friends.FriendsActions
import com.nxck.surmise.friends.FriendsScreen
import com.nxck.surmise.friends.FriendsSheets
import com.nxck.surmise.friends.FriendsState
import com.nxck.surmise.you.YouScreen
import com.nxck.surmise.history.HistoryScreen
import com.nxck.surmise.design.BundledTokens
import com.nxck.surmise.design.Motion
import com.nxck.surmise.design.SettleEasing
import com.nxck.surmise.design.SurmiseIcons
import com.nxck.surmise.design.SurmiseText
import com.nxck.surmise.design.SurmiseTheme
import com.nxck.surmise.design.TabBar
import com.nxck.surmise.design.TabItem
import com.nxck.surmise.design.glassSource
import com.nxck.surmise.design.rememberGlassState
import com.nxck.surmise.home.HomeActions
import com.nxck.surmise.home.HomeScreen
import com.nxck.surmise.home.homeState
import com.nxck.surmise.modes.CustomScreen
import com.nxck.surmise.sprint.SprintClock
import com.nxck.surmise.rooms.RoomActions
import com.nxck.surmise.rooms.RoomLines
import com.nxck.surmise.rooms.RoomResultScreen
import com.nxck.surmise.rooms.RoomScreen
import com.nxck.surmise.rooms.RoundClock
import com.nxck.surmise.sprint.SprintModel
import com.nxck.surmise.sprint.SprintSetup
import com.nxck.surmise.sprint.SprintSummary
import com.nxck.surmise.sprint.sprintTally
import com.nxck.surmise.record.RecordScreen
import com.nxck.surmise.record.YearScreen

/** How long a pushed screen takes to slide in or out. */
private const val PUSH_MS = 320

/** The app: the theme, the tabs, and the screens pushed over them. */
@Composable
fun SurmiseApp(model: AppModel) {
    val context = LocalContext.current
    val name = model.themeName(isSystemInDarkTheme())
    val tiles = model.prefs.tiles
    val bundled = (name == "night" || name == "day") && tiles.isEmpty()
    LaunchedEffect(name, tiles) { if (!bundled) model.loadTokens(name) }
    // Until a theme's tokens arrive, the bundled side it is closest to.
    val tokens = if (bundled) {
        BundledTokens.load(context.assets, name)
    } else {
        model.themeTokens["$name/$tiles"] ?: BundledTokens.forAppearance(context, model.themes.firstOrNull { it.name == name }?.dark ?: true)
    }
    val animates = rememberSystemAnimates(context)
    val motion = Motion(enabled = model.settings.motion != "off" && animates, calm = model.settings.motion == "restrained")
    val view = LocalView.current
    val dark = tokens.dark
    // Changing the window's bar icons is a platform call; SideEffect runs after
    // every successful composition, so remember what was last applied rather
    // than asking the insets controller again whenever an unrelated pixel moves.
    // The sentinel belongs to this view and stores the dark value applied to it:
    // a new Activity/window gets its own, and a null window is not recorded, so
    // the next composition tries again.
    val appliedDark = remember(view) { arrayOfNulls<Boolean>(1) }
    SideEffect {
        if (appliedDark[0] == dark) return@SideEffect
        val window = (view.context as? Activity)?.window ?: return@SideEffect
        WindowCompat.getInsetsController(window, view).apply {
            isAppearanceLightStatusBars = !dark
            isAppearanceLightNavigationBars = !dark
        }
        appliedDark[0] = dark
    }

    SurmiseTheme(tokens = tokens, motion = motion, haptics = model.prefs.haptics) {
        LaunchedEffect(Unit) {
            model.refreshHome()
            model.refreshSettings()
            model.start()
        }
        BackHandler(enabled = model.handlesBack) { model.back() }
        AnimatedContent(
            targetState = model.top,
            transitionSpec = {
                val pushing = targetState.depth > initialState.depth
                val spec = tween<androidx.compose.ui.unit.IntOffset>(if (motion.enabled) PUSH_MS else 0, easing = SettleEasing)
                val fade = tween<Float>(if (motion.enabled) PUSH_MS else 0)
                if (pushing) {
                    (slideInHorizontally(spec) { it } + fadeIn(fade)) togetherWith (slideOutHorizontally(spec) { -it / 4 } + fadeOut(fade))
                } else {
                    (slideInHorizontally(spec) { -it / 4 } + fadeIn(fade)) togetherWith (slideOutHorizontally(spec) { it } + fadeOut(fade))
                }
            },
            modifier = Modifier.fillMaxSize().background(SurmiseTheme.tokens.canvas),
            label = "route",
        ) { route ->
            when (route) {
                Route.Tabs -> Tabs(model)
                Route.Settings -> Settings(model)
                Route.Year -> YearScreen(
                    calendar = model.calendar,
                    trends = model.trends,
                    onBack = model::back,
                    onDay = model::showDay,
                    startLength = model.settings.length.takeIf { it in 4..6 } ?: 5,
                )
                Route.HowTo -> HowToScreen(onBack = model::back)
                Route.About -> AboutScreen(model.info, onBack = model::back)
                Route.Sprint -> SprintSetup(model.sprintOptions, model.startLength, onStart = model::startSprint, onBack = model::back)
                Route.Custom -> CustomScreen(
                    startLength = model.startLength,
                    note = model.customNote,
                    onCheck = model::checkCustom,
                    onReady = model::startCustom,
                    onBack = model::back,
                )
                Route.Room -> Room(model)
                Route.RoomResult -> model.roomResult?.let { r ->
                    RoomResultScreen(
                        r,
                        RoomLines(model.roomResultError, model.rooms.note),
                        RoomActions(onRefresh = model::refreshRoomResult, onAway = model::back, onReview = model::reviewRoomResult),
                    )
                }
                Route.Board -> when (val b = model.board) {
                    is SprintModel -> BoardScreen(
                        b,
                        onBack = model::leaveBoard,
                        onHome = model::goHome,
                        onShare = { share(context, it) },
                        title = stringResource(R.string.sprint),
                        subtitle = sprintTally(b.run),
                        trailing = { SprintClock(b) },
                        sheet = { SprintSummary(b, onAgain = { model.startSprint(b.run.length, b.run.durationMs) }, onHome = model::goHome) },
                    )
                    null -> Unit
                    else -> {
                        // A daily's result offers the next daily, so read today's
                        // three again once this one is over.
                        LaunchedEffect(b, b.done) { if (b.done && b.view.kind == "daily") model.refreshHome() }
                        BoardScreen(b, onBack = { model.closeBoard() }, onHome = model::goHome, onShare = { share(context, it) }, daily = model.daily)
                    }
                }
            }
        }
    }
}

/** The open room: our board while our round is on, else the room's own screen. */
@Composable
private fun Room(model: AppModel) {
    val context = LocalContext.current
    val rooms = model.rooms
    val room = rooms.room
    val b = rooms.board
    if (room.screen == "board" && b != null) {
        val solved = room.players.count { it.solved }
        BoardScreen(
            b,
            onBack = model::awayFromRoom,
            onHome = {
                rooms.close()
                model.goHome()
            },
            onShare = { share(context, it) },
            title = stringResource(R.string.room_title, room.code),
            subtitle = if (room.players.size > 1) stringResource(R.string.room_solved_of, solved, room.players.size) else null,
            trailing = if (room.mode == "live") ({ RoundClock(room.endsAtMs) }) else null,
        )
        return
    }
    RoomScreen(
        room,
        RoomLines(rooms.error, rooms.note),
        RoomActions(
            onReady = rooms::ready,
            onStart = rooms::start,
            onRematch = rooms::rematch,
            onRefresh = rooms::refreshResult,
            onShare = { share(context, it) },
            onLeave = model::leaveRoom,
            onAway = model::awayFromRoom,
        ),
    )
}

@Composable
private fun Tabs(model: AppModel) {
    val tokens = SurmiseTheme.tokens
    val glass = rememberGlassState()
    val playLabel = stringResource(R.string.tab_play)
    val friendsLabel = stringResource(R.string.tab_friends)
    val youLabel = stringResource(R.string.tab_you)
    // The labels change only with the locale; rebuilding the list on every
    // root recomposition handed TabBar a new list and new TabItem instances
    // for the same three tabs.
    val items = remember(playLabel, friendsLabel, youLabel) {
        listOf(
            TabItem(playLabel, SurmiseIcons.Play),
            TabItem(friendsLabel, SurmiseIcons.Rooms),
            TabItem(youLabel, SurmiseIcons.You),
        )
    }
    val context = LocalContext.current
    Box(Modifier.fillMaxSize().background(tokens.canvas)) {
        Box(Modifier.fillMaxSize().glassSource(glass)) {
            when (model.tab) {
                Tab.Play -> {
                    // Home's date is part of its state; a recomposition after
                    // midnight must not keep yesterday's line.
                    val today = java.time.LocalDate.now()
                    val playedToday = if (model.online.consent) model.online.menuCount else 0
                    val rooms = model.online.rooms && model.online.consent
                    val running = model.rooms.room.takeIf { it.active && it.probe }?.code.orEmpty()
                    val dailyCounts = remember(model.online, model.daily) {
                        if (model.online.consent) model.dailyCounts else emptyMap()
                    }
                    val state = remember(
                        model.settings.displayName, model.daily, model.history, playedToday,
                        model.homeNote, rooms, running, dailyCounts, today,
                    ) {
                        homeState(
                            name = model.settings.displayName,
                            daily = model.daily,
                            history = model.history,
                            playedToday = playedToday,
                            note = model.homeNote,
                            rooms = rooms,
                            running = running,
                            dailyCounts = dailyCounts,
                        )
                    }
                    val actions = remember(model, context) {
                        HomeActions(
                            onDaily = model::openDaily,
                            onPlay = model::playLength,
                            onNew = model::newWord,
                            onSprint = model::showSprint,
                            onHowTo = { model.show(Route.HowTo) },
                            onShare = { share(context, it) },
                            onRoom = model::showRoom,
                        )
                    }
                    HomeScreen(state = state, actions = actions)
                }
                Tab.Friends -> {
                    val state = FriendsState(
                        rooms = model.roomsOn,
                        entries = model.rooms.list,
                        note = model.friendsNote ?: model.rooms.error.takeIf { model.friendsSheet == null },
                        offline = model.friendsOffline,
                    )
                    val actions = remember(model, context) {
                        FriendsActions(
                            onCode = model::openCode,
                            onSheet = model::showFriendsSheet,
                            onCustom = model::showCustom,
                            onOnline = model::showSettings,
                            onRoom = model::joinRoom,
                        )
                    }
                    FriendsScreen(state = state, actions = actions)
                }
                Tab.You -> YouScreen(
                    profile = model.profile,
                    history = model.youHistory,
                    onHistory = { model.youHistory = it },
                    onSettings = model::showSettings,
                    record = { RecordScreen(model.profile, model.calendar, onYear = model::showYear) },
                    list = {
                        HistoryScreen(
                            items = model.history,
                            onOpen = model::openSaved,
                            day = model.historyDay,
                            onClearDay = { model.historyDay = "" },
                            onDelete = { model.delete(it.id) },
                        )
                    },
                )
            }
        }
        TabBar(
            items = items,
            selected = model.tab.ordinal,
            onSelect = { model.select(Tab.entries[it]) },
            glass = glass,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(start = 20.dp, end = 20.dp, bottom = 12.dp),
        )
        if (model.tab == Tab.Friends) {
            FriendsSheets(
                sheet = model.friendsSheet,
                startLength = model.startLength,
                roomError = model.rooms.error,
                challenge = model.challenge,
                onDismiss = { model.friendsSheet = null },
                onMakeRoom = model::makeRoom,
                onMakeChallenge = model::makeChallenge,
                onShare = { share(context, it) },
                onPlayChallenge = {
                    model.friendsSheet = null
                    model.openChallenge(it)
                },
            )
        }
    }
}

@Composable
private fun Settings(model: AppModel) {
    val context = LocalContext.current
    val save = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/json")) { uri ->
        if (uri != null) {
            model.exportBackup { bytes ->
                context.contentResolver.openOutputStream(uri)?.use { it.write(bytes) } ?: error("no stream")
            }
        }
    }
    val open = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) {
            model.importBackup {
                context.contentResolver.openInputStream(uri)?.use { it.readBytes() } ?: error("no stream")
            }
        }
    }
    val prefs = model.prefs
    val onBack = remember(model) { model::back }
    val actions = remember(model, prefs, save, open) {
        SettingsActions(
            onName = { model.update(SettingsPatch(displayName = it)) },
            onLength = { model.update(SettingsPatch(length = it)) },
            onRemember = { model.update(SettingsPatch(rememberLast = it)) },
            onMotion = { model.update(SettingsPatch(motion = it)) },
            onNetwork = { model.update(SettingsPatch(network = it)) },
            onTheme = prefs::chooseTheme,
            onAppearance = prefs::chooseAppearance,
            onTiles = prefs::chooseTiles,
            onHaptics = prefs::chooseHaptics,
            onBackup = { save.launch("surmise-backup-${java.time.LocalDate.now()}.json") },
            onRestore = { open.launch(arrayOf("application/json", "application/octet-stream", "text/plain")) },
            onHowTo = { model.show(Route.HowTo) },
            onAbout = { model.show(Route.About) },
        )
    }
    SettingsScreen(
        onBack = onBack,
        state = SettingsState(
            settings = model.settings,
            theme = prefs.theme,
            appearance = prefs.appearance,
            tiles = prefs.tiles,
            haptics = prefs.haptics,
            themes = model.themes,
            backupNote = model.backupNote,
        ),
        actions = actions,
    )
}

/** Whether the system's animator scale lets anything move ("remove animations" sets it to 0). */
private fun systemAnimates(context: Context): Boolean =
    SystemSettings.Global.getFloat(context.contentResolver, SystemSettings.Global.ANIMATOR_DURATION_SCALE, 1f) != 0f

/**
 * [systemAnimates] as composition state. The value was read through the
 * content resolver on every recomposition of the app root, which is every
 * state change; the observer re-reads it when the developer setting moves.
 */
@Composable
private fun rememberSystemAnimates(context: Context): Boolean {
    var animates by remember(context) { mutableStateOf(systemAnimates(context)) }
    DisposableEffect(context) {
        val resolver = context.contentResolver
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) {
                animates = systemAnimates(context)
            }
        }
        resolver.registerContentObserver(
            SystemSettings.Global.getUriFor(SystemSettings.Global.ANIMATOR_DURATION_SCALE),
            false,
            observer,
        )
        // Re-read after registering: a change between the first read and the
        // registration would otherwise be lost until the setting moves again.
        animates = systemAnimates(context)
        onDispose { resolver.unregisterContentObserver(observer) }
    }
    return animates
}

/** Hands a share text to the system's share sheet. */
fun share(context: Context, text: String) {
    val send = Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_TEXT, text)
    }
    context.startActivity(Intent.createChooser(send, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
}
