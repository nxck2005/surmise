package com.nxck.surmise

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.nxck.surmise.board.BoardModel
import com.nxck.surmise.board.nextDailyLength
import com.nxck.surmise.core.CoreHandle
import com.nxck.surmise.core.gen.AppTokens
import com.nxck.surmise.core.gen.BoardView
import com.nxck.surmise.core.gen.ChallengeCode
import com.nxck.surmise.core.gen.CountRequest
import com.nxck.surmise.core.gen.CustomRequest
import com.nxck.surmise.core.gen.CalendarView
import com.nxck.surmise.core.gen.DailyOpenRequest
import com.nxck.surmise.core.gen.DailyView
import com.nxck.surmise.core.gen.DayRequest
import com.nxck.surmise.core.gen.DeleteRequest
import com.nxck.surmise.core.gen.HistoryItem
import com.nxck.surmise.core.gen.IDRequest
import com.nxck.surmise.core.gen.ImportReport
import com.nxck.surmise.core.gen.Info
import com.nxck.surmise.core.gen.LengthRequest
import com.nxck.surmise.core.gen.NewBoardRequest
import com.nxck.surmise.core.gen.OnlineView
import com.nxck.surmise.core.gen.ProfileView
import com.nxck.surmise.core.gen.ResumeRequest
import com.nxck.surmise.core.gen.RoomResultView
import com.nxck.surmise.core.gen.Settings
import com.nxck.surmise.core.gen.SprintOptions
import com.nxck.surmise.core.gen.SprintRequest
import com.nxck.surmise.core.gen.SettingsPatch
import com.nxck.surmise.core.gen.ThemeInfo
import com.nxck.surmise.core.gen.TokensRequest
import com.nxck.surmise.core.gen.TrendsView
import com.nxck.surmise.design.SurmiseTokens
import com.nxck.surmise.friends.CodeKind
import com.nxck.surmise.friends.FriendsSheet
import com.nxck.surmise.friends.codeKind
import com.nxck.surmise.friends.normalizeCode
import com.nxck.surmise.modes.ChallengeState
import com.nxck.surmise.rooms.RoomsModel
import com.nxck.surmise.sprint.SprintModel
import com.nxck.surmise.settings.Appearance
import com.nxck.surmise.settings.Prefs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json

/** A screen pushed over the tabs. The tabs are the root and never popped. */
sealed interface Route {
    data object Tabs : Route
    data object Settings : Route
    data object Year : Route
    data object HowTo : Route
    data object Sprint : Route
    data object Custom : Route
    data object About : Route
    data object Room : Route
    data object RoomResult : Route
    data object Board : Route
}

/** How deep a route sits, so a change of route knows whether it pushes or pops. */
val Route.depth: Int
    get() = when (this) {
        Route.Tabs -> 0
        Route.Settings -> 1
        Route.Year -> 1
        Route.HowTo -> 1
        Route.Sprint, Route.Custom -> 1
        Route.About -> 1
        Route.RoomResult -> 1
        Route.Room -> 2
        Route.Board -> 2
    }

enum class Tab { Play, Friends, You }

/**
 * What the app shows, held as Compose state. Every change goes through the
 * engine: this class asks, and keeps the answer; it decides no rule of the
 * game itself.
 *
 * [scope] runs on the main thread. The engine's calls all queue on one
 * thread of their own, so calls made in order are answered in order.
 */
class AppModel(val core: CoreHandle, private val scope: CoroutineScope, val prefs: Prefs) {
    private val client get() = core.client

    /** Whether [settings] has been read successfully from the engine. */
    private var settingsLoaded = false

    /** Settings reads in flight, so a recovery open waits for one rather than duplicating it. */
    private var settingsInFlight = 0

    // A home read captures a generation for each part it fetches, and only the
    // newest read of that part may commit. History decoding runs on a
    // background pool, so without this a slow old decode could overwrite a
    // newer list. Full reads have their own tokens so a light read (which
    // skips history) cannot cancel a full read's settings or history.
    private var settingsReadGen = 0L
    private var historyReadGen = 0L
    private var dailyReadGen = 0L
    private var onlineReadGen = 0L

    var stack by mutableStateOf(listOf<Route>(Route.Tabs))
        private set
    var tab by mutableStateOf(Tab.Play)
        private set

    var settings by mutableStateOf(Settings())
        private set
    var daily by mutableStateOf<DailyView?>(null)
        private set
    var history by mutableStateOf(emptyList<HistoryItem>())
        private set
    var online by mutableStateOf(OnlineView())
        private set
    var profile by mutableStateOf<ProfileView?>(null)
        private set
    var calendar by mutableStateOf<CalendarView?>(null)
        private set
    var trends by mutableStateOf(emptyMap<Int, TrendsView>())
        private set

    /** The open board, while the board screen is up. */
    var board by mutableStateOf<BoardModel?>(null)
        private set

    /** A line for home when an opener fails ("that puzzle is gone"). */
    var homeNote by mutableStateOf<Throwable?>(null)

    val top: Route get() = stack.last()

    /** The room session; its screen is [Route.Room]. */
    val rooms = RoomsModel(core.client, scope, onGone = { if (top == Route.Room) pop() })

    init {
        scope.launch {
            core.events.collect { e ->
                when (e.kind) {
                    "online" -> refreshOnline()
                    "zone" -> refreshHome()
                    "room" -> {
                        rooms.refresh()
                        if (top == Route.RoomResult) readRoomResult()
                        // A round can finish and save while its screen is not
                        // up; pick the new history row up. On the room screen,
                        // leaving goes through the pop path's full refresh.
                        if (top != Route.Room) refreshHistory()
                    }
                }
            }
        }
    }

    /**
     * Reads everything home shows. Called on start, on returning from a board
     * or a room, and after a save or delete.
     */
    fun refreshHome() = readHome(full = true)

    /** Re-reads only the history, for a background round saved elsewhere. */
    private fun refreshHistory() {
        val generation = ++historyReadGen
        scope.launch {
            runCatching { withContext(Dispatchers.Default) { client.historyList() } }
                .onSuccess { if (generation == historyReadGen) history = it.items }
        }
    }

    /**
     * The return from a screen that cannot write a puzzle: settings, the year,
     * how-to, about, a sprint's setup, a room's saved result. The history is
     * the app's largest read and cannot have moved there; the daily (a screen
     * can be left after UTC midnight) and the online counts are still read, so
     * a count that moved while the screen was open is not left behind.
     */
    private fun refreshCounts() = readHome(full = false)

    private fun readHome(full: Boolean) {
        val utcDay = java.time.LocalDate.now(java.time.ZoneOffset.UTC).toString()
        val fetchDaily = full || daily?.day != utcDay
        val settingsGen = if (full) ++settingsReadGen else -1L
        val historyGen = if (full) ++historyReadGen else -1L
        val dailyGen = if (fetchDaily) ++dailyReadGen else -1L
        val onlineGen = ++onlineReadGen
        if (full) settingsInFlight++
        scope.launch {
            if (full) {
                try {
                    if (settingsGen == settingsReadGen) {
                        runCatching { client.settingsGet() }.onSuccess {
                            if (settingsGen == settingsReadGen) {
                                settings = it
                                settingsLoaded = true
                            }
                        }
                    }
                } finally {
                    settingsInFlight--
                }
                if (historyGen == historyReadGen) {
                    // The history is the one answer big enough that decoding it
                    // on the main thread can drop a frame: a 10,000-puzzle list
                    // is ~1.7 MB of JSON. It is pure CPU on a background pool,
                    // and the state write still lands on the main thread.
                    runCatching { withContext(Dispatchers.Default) { client.historyList() } }
                        .onSuccess { if (historyGen == historyReadGen) history = it.items }
                }
            }
            // A light read needs today's daily only when the clock has rolled
            // over; a daily's rows change only with a board, and that path is
            // the full read. Opening three daily records per back gesture was
            // the other half of the light path's I/O.
            if (fetchDaily && dailyGen == dailyReadGen) {
                runCatching { client.dailyView(DayRequest()) }
                    .onSuccess { if (dailyGen == dailyReadGen) daily = it }
            }
            if (onlineGen == onlineReadGen) {
                runCatching { client.onlineMenuCount() }
                    .onSuccess { if (onlineGen == onlineReadGen) online = it }
            }
            if (onlineGen != onlineReadGen) return@launch
            // Everyone's counts for today's three, shown on the daily card.
            // Only a finished board has a public count; asking about an open
            // or untouched mode was a call for nothing.
            val view = daily
            val day = view?.day
            if (day != null && online.consent && online.daily) {
                val done = view.rows
                    .filter { it.state == "won" || it.state == "lost" }
                    .map { it.length }
                    .toSet()
                for (n in 4..6) {
                    if (onlineGen != onlineReadGen) break
                    if (n !in done) continue
                    runCatching { client.onlineDailyCount(CountRequest(day, n)) }
                        .onSuccess { if (onlineGen == onlineReadGen) online = it }
                }
            }
        }
    }

    /**
     * The once-a-run reads: the server's status, and whether a round of ours
     * is still running, which home then offers to rejoin.
     */
    fun start() {
        scope.launch {
            runCatching { online = client.onlineStatus() }
            rooms.probe()
        }
    }

    /** The history's calendar day, picked on the year; "" is every day. */
    var historyDay by mutableStateOf("")

    /** Whether the you tab shows the history, not the record. */
    var youHistory: Boolean
        get() = prefs.youHistory
        set(v) = prefs.chooseYouHistory(v)

    /** Shows the history for one calendar day, from the year. */
    fun showDay(day: String) {
        historyDay = day
        youHistory = true
        stack = listOf(Route.Tabs)
        select(Tab.You)
    }

    /** Switches tab, reading what the you tab shows when it opens. */
    fun select(t: Tab) {
        tab = t
        friendsSheet = null
        if (t == Tab.You) refreshRecord()
        if (t == Tab.Friends) {
            friendsNote = null
            friendsOffline = false
            rooms.clearNotes()
            rooms.refreshList()
        }
    }

    /** Opens settings over the tabs. */
    fun showSettings() {
        refreshSettings()
        show(Route.Settings)
    }

    /** Reads the profile, the calendar and each length's trends. */
    fun refreshRecord() {
        scope.launch {
            runCatching { profile = client.recordProfile() }
            runCatching { calendar = client.recordCalendar() }
            val t = mutableMapOf<Int, TrendsView>()
            for (n in 4..6) runCatching { t[n] = client.recordTrends(LengthRequest(n)) }
            trends = t
        }
    }

    /** Every theme the picker offers; read when the settings tab opens. */
    var themes by mutableStateOf(emptyList<ThemeInfo>())
        private set

    /** Tokens for a theme other than the bundled pair, by "name/tiles". */
    var themeTokens by mutableStateOf(emptyMap<String, SurmiseTokens>())
        private set

    /** The engine's version line, for about. */
    var info by mutableStateOf<Info?>(null)
        private set

    /** What the last backup or restore did, for a line under the buttons. */
    var backupNote by mutableStateOf<BackupNote?>(null)

    /**
     * The theme to draw: the chosen one, or its pair when the appearance
     * asks for the other side. "" chosen means the bundled night and day.
     */
    fun themeName(systemDark: Boolean): String = resolveTheme(prefs.theme, prefs.appearance, systemDark, themes)

    /** Asks the engine for [name]'s tokens with the chosen tiles, once each. */
    fun loadTokens(name: String) {
        val key = "$name/${prefs.tiles}"
        if (key in themeTokens) return
        scope.launch {
            runCatching { client.themesTokens(TokensRequest(name, prefs.tiles)) }
                .onSuccess { t -> themeTokens = themeTokens + (key to SurmiseTokens.fromJson(tokensJson.encodeToString(AppTokens.serializer(), t))) }
        }
    }

    /**
     * Reads what the settings tab shows. Themes and about info are always
     * re-read. The settings themselves are already current after a successful
     * [refreshHome], [update] or [importBackup], so the usual open skips that
     * read; when no read has succeeded yet (a failed or still pending startup
     * read), it reads them so Settings recovers instead of staying on defaults.
     */
    fun refreshSettings() {
        val loadSettings = !settingsLoaded && settingsInFlight == 0
        if (loadSettings) settingsInFlight++
        scope.launch {
            if (loadSettings) {
                try {
                    runCatching { client.settingsGet() }.onSuccess {
                        settings = it
                        settingsLoaded = true
                    }
                } finally {
                    settingsInFlight--
                }
            }
            runCatching { themes = client.themesList().items }
            runCatching { info = client.appInfo() }
        }
    }

    /** Changes engine settings; the answer is the settings as saved. */
    fun update(patch: SettingsPatch) {
        scope.launch {
            runCatching { client.settingsUpdate(patch) }.onSuccess {
                settings = it
                settingsLoaded = true
            }
            if (patch.network != null) refreshOnline()
        }
    }

    /**
     * Writes the backup archive to [write], which the file picker opened.
     * The archive can be megabytes, so the file half runs on the IO pool:
     * opening and writing a document stream on the main thread is exactly
     * the kind of disk work that drops frames or shows an ANR dialog.
     */
    fun exportBackup(write: (ByteArray) -> Unit) {
        scope.launch {
            backupNote = runCatching {
                val bytes = core.exportBackup()
                withContext(Dispatchers.IO) { write(bytes) }
            }.fold({ BackupNote.Saved }, { BackupNote.Failed })
        }
    }

    /** Merges the archive [read] gives into the install. */
    fun importBackup(read: () -> ByteArray) {
        scope.launch {
            val imported = runCatching {
                // Reading the picked document is the same disk work as the
                // export's write, and just as wrong on the main thread.
                val bytes = withContext(Dispatchers.IO) { read() }
                core.importBackup(bytes)
            }
            backupNote = imported.fold({ BackupNote.Restored(it) }, { BackupNote.Failed })
            if (imported.isSuccess) {
                // A restore may have filled settings; refreshHome reads them
                // again, and its in-flight count keeps refreshSettings from
                // issuing a second read.
                settingsLoaded = false
            }
            refreshHome()
            refreshSettings()
        }
    }

    fun show(route: Route) {
        if (top != route) stack = stack + route
    }

    /** Shows the year: the calendar and the trends. */
    fun showYear() {
        if (top != Route.Year) stack = stack + Route.Year
    }

    private suspend fun refreshOnline() {
        runCatching { online = client.onlineView() }
    }

    /** The newest random board of [length] still in play, for its play card. */
    fun inPlay(length: Int): HistoryItem? =
        history.firstOrNull { it.kind == "random" && it.length == length && it.status == "in_progress" }

    /**
     * Starts a new board of [length] even with one in play; that one stays
     * in the history, still open to resume there.
     */
    fun newWord(length: Int) = open { client.boardNew(NewBoardRequest(length)) }

    fun playLength(length: Int) {
        val resume = inPlay(length)
        open {
            if (resume != null) client.boardResume(ResumeRequest(resume.id)) else client.boardNew(NewBoardRequest(length))
        }
    }

    /** Everyone's finished boards of today's daily, by length. */
    val dailyCounts: Map<Int, Int>
        get() = online.counts.filter { it.day == daily?.day }.associate { it.length to it.played }

    fun openDaily(length: Int) = open { client.dailyOpen(DailyOpenRequest(length = length)) }

    /** Deletes a saved puzzle. A deleted daily stays spent: it cannot be played again. */
    fun delete(id: String) {
        scope.launch {
            runCatching { client.historyDelete(DeleteRequest(id)) }
            refreshHome()
        }
    }

    fun resume(id: String) = open { client.boardResume(ResumeRequest(id)) }

    /** A saved room round's result, while its screen is up. */
    var roomResult by mutableStateOf<RoomResultView?>(null)
        private set

    /** The last refusal on the saved round's screen (offline, say). */
    var roomResultError by mutableStateOf<Throwable?>(null)
        private set

    /**
     * Opens a saved puzzle from the history. A finished room round opens on
     * its result, the word and the ranking, as in the terminal; the rest, and
     * a round whose result cannot be read, open on the board.
     */
    fun openSaved(item: HistoryItem) {
        if (item.kind != "room" || item.status == "in_progress") return resume(item.id)
        scope.launch {
            runCatching { client.roomsResult(IDRequest(item.id)) }
                .onSuccess {
                    roomResult = it
                    roomResultError = null
                    rooms.clearNotes()
                    show(Route.RoomResult)
                }
                .onFailure { resume(item.id) }
        }
    }

    /** Asks for the saved any-time round's newer ranking; a room event brings it. */
    fun refreshRoomResult() {
        val id = roomResult?.id ?: return
        scope.launch {
            roomResultError = null
            rooms.clearNotes()
            runCatching { roomResult = client.roomsRefresh(IDRequest(id)) }.onFailure { roomResultError = it }
        }
    }

    /** Opens the saved round's board, from its result. */
    fun reviewRoomResult() {
        roomResult?.id?.let(::resume)
    }

    private fun readRoomResult() {
        val id = roomResult?.id ?: return
        scope.launch { runCatching { roomResult = client.roomsResult(IDRequest(id)) } }
    }

    private fun open(onFail: (Throwable) -> Unit = { homeNote = it }, opener: suspend () -> BoardView) {
        scope.launch {
            homeNote = null
            runCatching { opener() }
                .onSuccess { v -> showBoard(boardModel(v)) }
                .onFailure(onFail)
        }
    }

    private fun showBoard(b: BoardModel) {
        board = b
        // A custom board takes the custom screen's place: back from it goes
        // home, never to a field that held the word.
        if (top == Route.Custom) stack = stack.dropLast(1)
        if (top != Route.Board) stack = stack + Route.Board
    }

    // --- other ways to play ---

    var sprintOptions by mutableStateOf(SprintOptions())
        private set
    var challenge by mutableStateOf(ChallengeState())
        private set
    var customNote by mutableStateOf<Throwable?>(null)
        private set

    /** The length a mode's setup starts on: the setting, or 5. */
    val startLength: Int get() = settings.length.takeIf { it in 4..6 } ?: 5

    fun showSprint() {
        scope.launch { runCatching { sprintOptions = client.sprintOptions() } }
        show(Route.Sprint)
    }

    /** The sheet up over the friends tab, if any. */
    var friendsSheet by mutableStateOf<FriendsSheet?>(null)

    /** The last refusal for a code typed on the friends tab. */
    var friendsNote by mutableStateOf<Throwable?>(null)
        private set

    /** Set when a room code was typed while rooms are off. */
    var friendsOffline by mutableStateOf(false)
        private set

    /** Whether rooms can be played: online play on, and the server has them. */
    val roomsOn: Boolean get() = online.rooms && online.consent

    fun showFriendsSheet(s: FriendsSheet) {
        when (s) {
            FriendsSheet.Challenge -> challenge = ChallengeState()
            FriendsSheet.Room -> rooms.clearNotes()
        }
        friendsSheet = s
    }

    /**
     * Opens what a typed code stands for: 6 characters join a room, 16 open
     * a challenge. Challenges work offline; rooms do not.
     */
    fun openCode(raw: String) {
        val code = normalizeCode(raw)
        friendsNote = null
        friendsOffline = false
        rooms.clearNotes()
        when (codeKind(code)) {
            CodeKind.Room -> if (roomsOn) joinRoom(code) else friendsOffline = true
            CodeKind.Challenge -> open(onFail = { friendsNote = it }) { client.challengeOpen(ChallengeCode(code)) }
            null -> Unit
        }
    }

    fun showCustom() {
        customNote = null
        show(Route.Custom)
    }

    fun makeRoom(mode: String, length: Int, autoStart: Boolean) = rooms.make(mode, length, autoStart) {
        friendsSheet = null
        show(Route.Room)
    }

    fun joinRoom(code: String) = rooms.join(code) { show(Route.Room) }

    /** Opens the room a round of ours is still running in. */
    fun showRoom() {
        rooms.clearNotes()
        show(Route.Room)
    }

    /** Steps away from the room, keeping the seat. */
    fun awayFromRoom() {
        rooms.close()
        if (top == Route.Room) pop()
        rooms.refreshList()
    }

    /** Leaves the open room for good. */
    fun leaveRoom() {
        rooms.leave(rooms.room.code)
        if (top == Route.Room) pop()
    }

    fun startSprint(length: Int, durationMs: Long) {
        scope.launch {
            runCatching { client.sprintStart(SprintRequest(length, durationMs)) }
                .onSuccess { v -> showBoard(SprintModel(client, scope, v, onLeave = { closeBoard() })) }
                .onFailure { homeNote = it }
        }
    }

    fun makeChallenge(length: Int) {
        scope.launch {
            runCatching { client.challengeNew(LengthRequest(length)) }
                .onSuccess { challenge = ChallengeState(made = it.code, madeLength = length) }
                .onFailure { challenge = challenge.copy(note = it) }
        }
    }

    fun openChallenge(code: String) {
        challenge = challenge.copy(note = null)
        open(onFail = { challenge = challenge.copy(note = it) }) { client.challengeOpen(ChallengeCode(code)) }
    }

    /** Asks the engine whether [word] can be the answer, then [then] hands the phone over. */
    fun checkCustom(word: String, length: Int, anyWord: Boolean, then: () -> Unit) {
        scope.launch {
            customNote = null
            runCatching { client.customCheck(CustomRequest(word, length, anyWord)) }
                .onSuccess { then() }
                .onFailure { customNote = it }
        }
    }

    fun startCustom(word: String, length: Int, anyWord: Boolean) =
        open(onFail = { customNote = it }) { client.customStart(CustomRequest(word, length, anyWord)) }

    /**
     * Next from a daily's result: today's next daily that is not over, in
     * place of this board, so back still goes where the first was opened from.
     */
    private fun openNextDaily(length: Int) {
        val n = nextDailyLength(daily, length) ?: return closeBoard()
        val b = board
        scope.launch {
            b?.leave()
            runCatching { client.dailyOpen(DailyOpenRequest(length = n)) }
                .onSuccess(::replaceBoard)
                .onFailure {
                    homeNote = it
                    closeBoard()
                }
        }
    }

    /** Swaps the open board for another (next puzzle, play again). */
    private fun replaceBoard(v: BoardView) {
        board = boardModel(v)
    }

    private fun boardModel(v: BoardView) = BoardModel(
        client,
        scope,
        v,
        onLeave = { next -> if (next == "daily") openNextDaily(v.length) else closeBoard() },
        onReplace = ::replaceBoard,
    ).also { it.loadOpened() }

    /**
     * Leaves the board screen: banks the clock and saves, then goes back, or
     * on to [then] (the daily screen, after a daily's result).
     */
    fun closeBoard(then: Route? = null) {
        val b = board
        scope.launch {
            b?.leave()
            board = null
            pop()
            if (then != null && top != then) stack = stack + then
        }
    }

    /**
     * Back on the board. A sprint still running stops and shows its summary,
     * as esc does in the terminal; the summary's own buttons, or back again,
     * leave it.
     */
    fun leaveBoard() {
        val b = board
        if (b is SprintModel && !b.run.over) b.end() else closeBoard()
    }

    /** Leaves the board for the play tab, whatever it was opened from. */
    fun goHome() {
        val b = board
        scope.launch {
            b?.leave()
            board = null
            stack = listOf(Route.Tabs)
            select(Tab.Play)
            refreshHome()
        }
    }

    fun back() {
        when (top) {
            Route.Board -> leaveBoard()
            Route.Room -> awayFromRoom()
            Route.Settings, Route.Year, Route.HowTo, Route.About, Route.Sprint, Route.Custom, Route.RoomResult -> pop()
            Route.Tabs -> when {
                friendsSheet != null -> friendsSheet = null
                tab != Tab.Play -> select(Tab.Play)
            }
        }
    }

    /** Whether the back gesture is ours to handle, rather than the system's. */
    val handlesBack: Boolean get() = top != Route.Tabs || tab != Tab.Play || friendsSheet != null

    private fun pop() {
        val leaving = top
        if (stack.size > 1) stack = stack.dropLast(1)
        when (leaving) {
            // Both can have written history: the board saves as it closes and
            // a room round is saved when it finishes.
            Route.Board, Route.Room -> {
                refreshHome()
                if (tab == Tab.You) refreshRecord()
            }
            // Nothing else can write a puzzle, so the history is left alone;
            // the daily and the counts are cheap and can have moved. Settings
            // is the one that can change the name the profile shows.
            else -> {
                refreshCounts()
                if (leaving == Route.Settings && tab == Tab.You) refreshRecord()
            }
        }
    }

    private companion object {
        // The design side's decoder wants every field, so write them all.
        val tokensJson = Json { encodeDefaults = true }
    }

    /** The app went to the background: bank the running clock. */
    fun onStop() {
        board?.let { b -> scope.launch { b.leave() } }
    }
}

/** What the last backup or restore did. */
sealed interface BackupNote {
    data object Saved : BackupNote
    data class Restored(val report: ImportReport) : BackupNote
    data object Failed : BackupNote
}

/**
 * The theme to draw for [chosen] ("" is the bundled night and day): the
 * chosen theme, or its pair when [appearance] wants the other side.
 */
fun resolveTheme(chosen: String, appearance: Appearance, systemDark: Boolean, themes: List<ThemeInfo>): String {
    val dark = when (appearance) {
        Appearance.System -> systemDark
        Appearance.Light -> false
        Appearance.Dark -> true
    }
    if (chosen.isEmpty()) return if (dark) "night" else "day"
    val t = themes.firstOrNull { it.name == chosen } ?: return chosen
    return if (t.dark != dark && t.pair.isNotEmpty()) t.pair else chosen
}
