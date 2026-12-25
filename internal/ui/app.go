// Package ui is the Bubble Tea front end.
//
// A single root Model owns the screen stack and routes key presses to whichever
// screen is active. The screens are plain structs rather than nested
// tea.Models: they render to strings and report back what the root should do,
// which keeps message plumbing to one place.
package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/nxck2005/surmise/internal/backup"
	"github.com/nxck2005/surmise/internal/banner"
	"github.com/nxck2005/surmise/internal/brand"
	"github.com/nxck2005/surmise/internal/build"
	"github.com/nxck2005/surmise/internal/challenge"
	"github.com/nxck2005/surmise/internal/daily"
	"github.com/nxck2005/surmise/internal/game"
	"github.com/nxck2005/surmise/internal/online"
	"github.com/nxck2005/surmise/internal/stats"
	"github.com/nxck2005/surmise/internal/store"
	"github.com/nxck2005/surmise/internal/theme"
	"github.com/nxck2005/surmise/internal/words"
)

type screen int

const (
	screenMenu screen = iota
	screenGame
	screenResult
	screenList
	screenProfile
	screenThemes
	screenSettings
	screenDaily
	screenCustom
	screenSocial
	screenChallenge
	screenSprint
	screenRoomMake
	screenRoomJoin
	screenRoom
	screenRoomResult
	screenHowTo
	screenAbout
	screenBackup
	screenCalendar
	screenTrends
	screenSplash
)

// tickInterval drives the on-screen clock and expires transient messages.
const tickInterval = time.Second

// dailyTimeout bounds building a daily. The local source cannot block, so this
// is entirely for the remote one that replaces it: a daily that cannot be
// fetched must fail and say so, not hang the menu.
const dailyTimeout = 10 * time.Second

// dailyMsg carries a built daily back from the command that made it.
type dailyMsg struct {
	g   *game.Game
	err error
}

type tickMsg time.Time

// backupFileMsg carries a file back from the platform's file picker. Empty
// bytes with no error mean the player chose nothing, which the screen reports
// as such rather than as a failure.
type backupFileMsg struct {
	b    []byte
	from string
	err  error
}

// backupAppliedMsg carries the merge itself back from its command. A restore
// writes every record it adds through the store, one save per puzzle — a second
// or more at a large history, which is why it is a tea.Cmd and not something
// Update waits for. The UI-owned half of the
// restore (preferences, theme files, the report) still happens in Update: the
// command must not close over the model.
type backupAppliedMsg struct {
	res backup.Result
	err error
}

func tick() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// splashDoneMsg ends a timed splash. It is its own one-shot timer rather than a
// deadline checked against the one-second tick, which would let a 1.2s splash
// sit for up to 2.2s — the whole point of the duration is that it is brief.
type splashDoneMsg struct{}

func splashTimer(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return splashDoneMsg{} })
}

// animMsg asks for a repaint part-way through an effect. It is its own message
// rather than a faster tickMsg because the two have different lifetimes: the
// one-second clock runs forever and re-arms unconditionally, this one stops the
// moment nothing is animating. Neither can starve the other — they are separate
// timers, and each re-arms only itself.
type animMsg time.Time

func animFrame() tea.Cmd {
	return tea.Tick(frameInterval, func(t time.Time) tea.Msg { return animMsg(t) })
}

// themeWatchInterval is how often the themes directory is looked at. The
// unchanged path reads one directory and opens no file, so a second buys a
// live edit-and-look loop for very little.
const themeWatchInterval = time.Second

// themesMsg carries a reloaded theme library. A nil lib means the directory was
// looked at and had not moved on — the message still arrives, because receiving
// it is what arms the next look.
type themesMsg struct{ lib *theme.Library }

// watchThemes re-reads the themes directory when it changes, so editing a theme
// file shows up without a restart. It is its own timer rather than a check
// hung off the one-second clock because the clock is a redraw, and this is disk
// work that has to be able to stop: a library with no directory — the bundled
// set, which is what the headless tests get — arms nothing at all.
//
// Nothing here closes over the model: commands run on another goroutine.
func watchThemes(lib *theme.Library) tea.Cmd {
	if lib.Dir() == "" {
		return nil
	}
	return tea.Tick(themeWatchInterval, func(time.Time) tea.Msg {
		if !lib.Changed() {
			return themesMsg{}
		}
		return themesMsg{lib: lib.Reopen()}
	})
}

// tagline is the one-line description under the product's name, on the menu and
// on the splash.
const tagline = "a word game for the terminal"

// Model is the root of the application.
type Model struct {
	store store.Store

	// hist is the saved history as All last returned it, and histWrites the
	// store's write count when it was read; see history.
	hist       []*game.Game
	histWrites uint64
	histOK     bool

	// taken is the code set already on disk, cached by store writes; see
	// codeCache. Every board the app starts shares it.
	taken codeCache

	// themes is every theme available this run; themeName is the committed
	// choice, which the picker restores when a preview is abandoned.
	themeLib  *theme.Library
	themeName string

	// length is the word length a puzzle started from here gets: the resolved
	// default, not necessarily what the open board is playing.
	length int

	// day is the date the daily plays, resolved once at startup; dailySrc is
	// where its seed comes from. The source is a field rather than a package
	// default so a test — and, later, a remote build — can swap it.
	day      daily.Day
	dailySrc daily.Source

	// zone is the time zone the profile's calendar files a puzzle's start
	// in: the player's own. A field rather than time.Local at each use so a
	// test can pin it.
	zone *time.Location

	// dataDir is where the files live, for the about screen to show. Nothing
	// reads or writes through it; that is the store's job.
	dataDir string

	screen    screen
	splash    splashScreen
	menu      menuScreen
	game      *gameScreen
	result    resultScreen
	list      listScreen
	profile   profileScreen
	calendar  calendarScreen
	trends    trendsScreen
	themes    themeScreen
	settings  settingsScreen
	daily     dailyScreen
	custom    customScreen
	social    socialScreen
	challenge challengeScreen
	sprints   sprintScreen
	howTo     howToScreen
	about     aboutScreen
	backup    backupScreen

	// sprint is the live session, or the one the summary is showing. Nil
	// means no session has been begun; the board holds the same pointer while
	// it runs, which is how the countdown reaches its status line.
	sprint *sprintSession

	// pendingDeal defers the next dealt board until a finishing guess has
	// revealed — the sprint's counterpart of pendingResult.
	pendingDeal bool

	// loadOut is set while a Transfer.Load is out with the platform, from the
	// press that asked for it until its answer arrives — whatever the answer,
	// and whichever screen is showing by then. One load at a time: a second
	// press used to start a second load, and its file a second merge beside
	// the first. It lives on the root rather than on backupScreen because the
	// screen is reset when it is reopened, and the load it would forget is
	// still out.
	loadOut bool

	// clipboard is Options.Clipboard, resolved: never nil. Every copy action
	// goes through it, via copyText.
	clipboard func(text string) tea.Cmd

	// storage is Options.Storage: nil, or how full the store is. The backup
	// screen reads it through measureStorage.
	storage func() (used, limit int)

	// transfer is how a backup file leaves and re-enters this build. Nil means
	// the platform cannot move files, and the menu then offers no backup row —
	// which is what the headless tests see.
	transfer Transfer

	// online is Options.Online, resolved: never nil.
	online online.Client
	// gone is set when the server turned this client away (410). Nothing
	// online is tried again this run.
	gone bool
	// status is the server's GET /status answer, or nil before it arrives
	// (or when it never does). A nil status means "assume every feature is
	// on": the status only ever turns things off.
	status *online.Status
	// statusAsked stops a second status request in one run.
	statusAsked bool
	// menuCountAt is when the menu last asked for the day's count, and
	// menuCountBusy whether that ask is still out. See menuCountCmd.
	menuCountAt   time.Time
	menuCountBusy bool

	// room is the online room this run is connected to, or nil. See rooms.go.
	room *roomSession
	// roomGen numbers connections, so a message from a closed one is dropped.
	roomGen int
	// listen waits for the room's next message: listenRoom, or a stub in
	// tests, which is why it is a field rather than a function call.
	listen func(online.Conn, int) tea.Cmd
	// clientName is the X-Surmise-Client value, sent in every room hello. A
	// browser cannot send headers on a WebSocket, so the hello carries it.
	clientName string
	// pendingRoomResult defers the room's result screen until the finishing
	// guess has revealed, the way pendingResult does for a puzzle.
	pendingRoomResult bool

	roomMake   roomMakeScreen
	roomJoin   roomJoinScreen
	roomScreen roomScreen
	roomResult roomResultScreen

	// note is a one-line message that is not an error: the server's status
	// message, or why online features stopped. It is shown under the body
	// like err, and dismissed the same way.
	note string

	// hits is where the last frame drew its clickable regions; hover is what the
	// pointer was last over, which the next frame highlights. Both are written
	// by View, which the framework calls on the same goroutine as Update
	// immediately afterwards, so there is no race between drawing and clicking.
	hits  *hitMap
	hover action

	// reuse is a one-shot request to hand the next View the frame the last one
	// produced, made only by a mouse motion that provably changed nothing the
	// frame is made of. Update retires it at the start of every message, so any
	// other message — a tick, a keystroke, an animation frame — composes as
	// usual, and View consumes it, so two Views in a row cannot both serve the
	// same bytes. lastView is what there is to serve; haveView says whether a
	// frame has been composed at all.
	reuse    bool
	lastView tea.View
	haveView bool

	// anim is what the board is animating, and how strongly. It lives on the
	// root because two screens read it — the board draws the reveal, the panel
	// draws the win accent — and because a screen change has to be able to
	// settle everything at once.
	anim anims

	// outlines is the tile-outline setting this run draws with: read at
	// startup, and changed by the appearance page. Each board opened gets a copy.
	outlines bool

	// network is the player's consent to use the network, resolved from the
	// startup settings snapshot and kept in step by saveSettings. consent() is
	// asked from the one-second menu clock, every menu raise and every daily
	// check; reading settings.json (or crossing into localStorage) each time
	// was a blocking decode on paths that run even when the network is off.
	network bool

	// pendingResult holds the debrief back while the guess that finished the
	// puzzle is still revealing. The puzzle is already banked and saved by then;
	// this only defers which screen is showing. Any input gives up the wait.
	pendingResult bool

	width, height int
	err           error
	quitting      bool
}

// defaultLength is the word length the app opens on when nothing else says
// otherwise, matching the five letters the genre settled on.
const defaultLength = 5

// Options are the one-run overrides, from flags or the environment. Every zero
// value means "use whatever was saved", so a new override is additive here
// rather than another positional argument to New.
type Options struct {
	// Theme forces a theme by name without changing the saved choice.
	Theme string
	// Length forces the starting word length, likewise without saving it.
	Length int
	// Day forces the date the daily plays, "2006-01-02". For looking at another
	// day's board without waiting for it; like the others it is never saved.
	Day string
	// DailySeeds overrides where daily seeds come from. Nil means daily.Local,
	// which is the only source there is today.
	DailySeeds daily.Source
	// Splash forces the startup splash for one run without saving it: "off" for
	// none, "random" for any bundled art, or a banner's name. Empty means the
	// saved choice, and it is what the headless tests pass to keep the first
	// keystroke going where they expect.
	Splash string
	// Motion forces the board's feedback animations for one run without saving
	// the choice: "off", "restrained" or "pronounced". Empty means the saved
	// choice, and it is what the headless tests pass to hold the board still.
	Motion string
	// Challenge opens one reproducible social board for this run. It takes its
	// length from the code and never changes a saved preference.
	Challenge string
	// Transfer is how the platform moves a backup file in and out: a directory
	// natively, a download and a file picker in a browser. Nil — which is what
	// the headless tests pass — means this build cannot, and the backup row is
	// then not offered at all rather than offered and broken.
	Transfer Transfer
	// Clipboard puts text on the system clipboard. Nil means tea.SetClipboard,
	// which is all a terminal needs. The browser build supplies its own,
	// because the page grants each clipboard write separately and the grant has
	// to come from the copy action itself — see internal/web's Terminal.Copy.
	Clipboard func(text string) tea.Cmd
	// Storage reports how much of the store's room is spent and about how much
	// there is, in the same unit. Nil means the room is not worth showing —
	// natively it is a disk — and the backup screen then shows no meter. The
	// browser build supplies it, because localStorage runs out at a few
	// thousand puzzles and says nothing until a save fails.
	Storage func() (used, limit int)
	// DataDir is where saves, settings and themes live. It is display data —
	// the about screen shows it, and the UI's own file access still goes
	// through the store — so empty simply means "not known", which is what the
	// headless tests pass.
	DataDir string
	// Online is the server client. Nil means there is no server to reach —
	// the headless tests and the Node smoke test — and is treated as
	// online.Off. Consent is still checked before every call: a non-nil
	// client is never used while Settings.Network is off.
	Online online.Client

	// ClientName is the X-Surmise-Client value; empty means
	// online.ClientName(brand.Name, "dev", runtime.GOOS, runtime.GOARCH).
	ClientName string
}

// settingsStore is the part of a store that remembers preferences. It is a
// separate interface rather than part of store.Store because puzzle history
// and local presentation choices are different concerns; a store that does not
// implement it simply cannot persist a theme choice.
type settingsStore interface {
	Settings() store.Settings
	SaveSettings(store.Settings) error
}

// New builds the root model over a store and opens straight into a puzzle, the
// way a typing test drops you straight into typing. The menu is one esc away. This first
// puzzle is transient until played, so launching and quitting saves nothing.
//
// lib is the available themes; nil means the bundled set. opts carries the
// one-run overrides; its zero value means "use whatever was saved".
func New(s store.Store, lib *theme.Library, opts Options) *Model {
	if lib == nil {
		lib = theme.Bundled()
	}
	m := &Model{
		store:    s,
		themeLib: lib,
		// The menu is built knowing whether this build can move files, because
		// a backup row that cannot do anything is worse than no row.
		menu:      newMenuScreen(opts.Transfer != nil),
		dailySrc:  opts.DailySeeds,
		zone:      time.Local,
		dataDir:   opts.DataDir,
		transfer:  opts.Transfer,
		clipboard: opts.Clipboard,
		storage:   opts.Storage,
	}
	if m.clipboard == nil {
		m.clipboard = tea.SetClipboard
	}
	m.online = opts.Online
	if m.online == nil {
		m.online = online.Off
	}
	// Every room hello names this client, and Options supplies it; the default
	// is what a build with no version to name calls itself, which is "dev".
	m.clientName = opts.ClientName
	if m.clientName == "" {
		m.clientName = online.ClientName(brand.Name, "dev", runtime.GOOS, runtime.GOARCH)
	}
	m.listen = listenRoom
	if m.dailySrc == nil {
		m.dailySrc = daily.Local()
	}
	// One read of the saved preferences for the whole of startup. Each resolver
	// below falls back to the same small file when nobody has overridden it —
	// theme, mode, splash and motion each used to ask for it separately, which
	// was four decodes of the same bytes before the first frame.
	//
	// The snapshot is startup's only: settingsOf keeps reading the store for
	// the rest of the session, because a preference can change under it.
	saved := m.settingsOf()
	m.network = saved.Network
	m.applyStartupTheme(opts.Theme, saved)
	m.applyStartupLength(opts.Length, saved)
	m.applyStartupDay(opts.Day)
	m.applyStartupSplash(opts.Splash, saved)
	m.applyStartupMotion(opts.Motion, saved)
	m.outlines = saved.TileOutlines

	if opts.Challenge != "" {
		m.challenge = newChallengeJoin(opts.Challenge)
		m.screen = screenChallenge
		if c, err := challenge.Parse(opts.Challenge); err != nil {
			m.challenge.msg = challengeError(err)
		} else {
			m.challenge.entry.finish(true)
			m.openChallenge(c)
		}
	} else {
		g, err := newPuzzleCached(s, &m.taken, m.length)
		if err != nil {
			m.err = err
			m.openMenu()
		} else {
			m.openGame(g, false)
		}
	}
	// The splash goes up last, in front of a screen that is already live. That
	// is what makes dismissing it a screen swap and nothing else — and what
	// sends a player whose puzzle could not be built to the menu rather than to
	// a board that does not exist.
	m.raiseSplash()
	return m
}

// openGame installs a puzzle as the active screen, handing it the current
// terminal size: the board is the one screen that trims itself to fit.
func (m *Model) openGame(g *game.Game, saved bool) {
	// Nothing animates across a change of board. The reveal is keyed to a
	// puzzle id as well, which is what covers startNew swapping the game in
	// place without coming through here.
	m.anim.clear()
	m.pendingResult = false
	m.game = newGameScreen(m.store, g, saved)
	m.game.anim = &m.anim
	m.game.playtime = m.bankPlaytime
	m.game.outlines = m.outlines
	m.game.taken = &m.taken
	m.game.resize(m.width, m.height)
	m.screen = screenGame
}

// openResult raises the debrief for the finished board. A save error is carried
// with it: completion still has a useful result, but must not hide that the
// durable copy failed.
// bestNote is the result screen's line for a win that is its mode's
// fastest or fewest-guess win, or "" for anything else. It reads the shared
// history, which already holds g: the board saved it before the result.
func (m *Model) bestNote(g *game.Game) string {
	games, err := m.history()
	if err != nil {
		return ""
	}
	fastest, fewest := stats.IsBest(games, g)
	switch {
	case fastest && fewest:
		return fmt.Sprintf("your fastest win and fewest guesses at %d letters", g.Length)
	case fastest:
		return fmt.Sprintf("your fastest win at %d letters", g.Length)
	case fewest:
		return fmt.Sprintf("your fewest guesses at %d letters", g.Length)
	}
	return ""
}

func (m *Model) openResult() {
	if m.game != nil && m.game.g.Room != nil {
		// A saved room round's result is the room result screen: the ranking
		// it carries is the round's own, on the round's own screen.
		m.openRoomResultFor(m.game.g)
		return
	}
	if m.game == nil || !m.game.g.Status.Done() {
		return
	}
	notice := ""
	if m.game.message != "" && time.Now().Before(m.game.msgUntil) {
		notice = m.game.message
	}
	m.result.anim = &m.anim
	m.result.open(m.game.g, notice)
	m.result.best = m.bestNote(m.game.g)
	m.screen = screenResult

	// The board hurried through a loss to get here; this is what it hurried
	// for. A win has already had its accent on the way in.
	if m.game.g.Status == game.Lost {
		m.anim.beginAnswer()
	}
}

// submitGame is the one submit path for both Enter and the on-screen keycap.
// The root owns it because a finishing guess changes the active screen.
func (m *Model) submitGame() tea.Cmd {
	if m.screen != screenGame || m.game == nil {
		return nil
	}
	// A room board answers enter at the root too, and it is one path: the
	// guess may end the round, and what that lands on is this file's business.
	if m.game.room != nil {
		return m.submitRoomGuess()
	}
	if m.game.g.Status.Done() {
		// A finished board during a run has already been counted; enter here
		// means "deal", exactly what the reveal would have settled into.
		if m.sprinting() {
			m.dealNext()
			return nil
		}
		m.openResult()
		return nil
	}

	cmd := m.game.submit()
	if m.game.g.Status.Done() {
		// The finishing guess of a daily is the one moment its result is
		// sent: once, and never again on review or resume.
		cmd = tea.Batch(cmd, m.postDailyCmd(m.game.g))
		// The puzzle is already banked and saved by now — submit does both
		// before returning, and no animation is ever allowed to sit between an
		// event and its durable copy. Only which screen is showing waits, and
		// only for as long as the finishing row takes to reveal.
		//
		// On a timed run the wait is for the next board instead of the
		// debrief; the tally is written first, so the summary can never
		// disagree with what was revealed.
		if m.sprinting() {
			m.recordSprint(m.game.g)
			if m.anim.busy(timeNow()) {
				m.pendingDeal = true
				return cmd
			}
			m.dealNext()
			return cmd
		}
		if m.anim.busy(timeNow()) {
			m.pendingResult = true
			return cmd
		}
		m.openResult()
	}
	return cmd
}

// settlePendingResult raises the debrief once the finishing guess has finished
// revealing. With motion off nothing is ever busy, so submitGame opens the
// result in the same frame it always did and this is never reached.
func (m *Model) settlePendingResult() {
	if !m.pendingResult || m.anim.busy(timeNow()) {
		return
	}
	m.pendingResult = false
	m.openResult()
}

// settlePendingDeal is that path's sprint counterpart: the reveal ends, and
// what settles is the next board rather than a debrief.
func (m *Model) settlePendingDeal() {
	if !m.pendingDeal || m.anim.busy(timeNow()) {
		return
	}
	m.dealNext()
}

// settlePendingRoomResult is that path's room counterpart: the finishing
// guess has revealed, and what settles is the room's result screen.
func (m *Model) settlePendingRoomResult() {
	if !m.pendingRoomResult || m.anim.busy(timeNow()) {
		return
	}
	m.pendingRoomResult = false
	if m.room != nil {
		m.showRoom()
	}
}

// --- sprint ---

// sprinting reports whether a session's clock is live right now.
func (m *Model) sprinting() bool {
	return m.sprint != nil && m.sprint.running()
}

// sprintExpired reports that a begun session is over while its board is still
// showing — the one state in which input must reach nobody until the summary
// is up.
func (m *Model) sprintExpired() bool {
	return m.screen == screenGame && m.sprint != nil &&
		!m.sprint.deadline.IsZero() && !m.sprint.running()
}

// updateSprint answers a key on the setup/summary screen.
func (m *Model) updateSprint(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	start, again, back := m.sprints.update(msg)
	switch {
	case back:
		return m, m.back()
	case start, again:
		return m, m.startSprint()
	}
	return m, nil
}

// startSprint deals the first board and starts the clock. The clock runs from
// here, not from the first keystroke: unlike a puzzle's own timer, the run is
// short enough that staring at board one is time bought for nothing else.
func (m *Model) startSprint() tea.Cmd {
	g, err := newPuzzleCached(m.store, &m.taken, m.sprints.length)
	if err != nil {
		m.err = err
		return nil
	}
	m.length = m.sprints.length
	s := &sprintSession{length: m.sprints.length, duration: m.sprints.duration}
	s.begin(timeNow())
	m.sprint = s

	m.openGame(g, false)
	m.game.sprint = s
	return nil
}

// recordSprint banks a finished board into the tally at submit time — before
// any effect runs, matching the rule that nothing waits on an animation.
func (m *Model) recordSprint(g *game.Game) {
	if m.sprinting() {
		m.sprint.record(g)
	}
}

// dealNext replaces the finished board with a fresh one of the session's
// length. It is the sprint's counterpart of openResult, reached by the same
// two roads: settled after the reveal, or handed straight down when the player
// skipped past it.
//
// The swap deliberately does not go through startNew: that path saves the old
// board again and refuses dailies and customs, none of which can apply here —
// submit already banked and saved what just ended, and every board a run deals
// is its own random draw. The session pointer rides on the same gameScreen, so
// the countdown follows without another word.
func (m *Model) dealNext() {
	m.pendingDeal = false
	if !m.sprinting() || m.game == nil {
		// The clock ran out during the reveal: the run is over, not paused.
		m.endSprint()
		return
	}
	g, err := newPuzzleCached(m.store, &m.taken, m.sprint.length)
	if err != nil {
		// A run that cannot deal is over; say why where errors are said.
		m.err = err
		m.endSprint()
		return
	}
	m.anim.clear()
	gs := m.game
	gs.g = g
	gs.persisted = false
	gs.typing = ""
	gs.message = ""
	gs.msgUntil = time.Time{}
	gs.confirmNew = false
	gs.enter()
}

// endSprint stops a run and raises its summary. The open board goes out the
// way any abandoned board does — banked and saved — so a puzzle the clock
// caught mid-flight stays resumable from the list like any other.
func (m *Model) endSprint() {
	m.pendingDeal = false
	m.pendingResult = false
	if m.screen == screenGame && m.game != nil {
		if err := m.game.leave(); err != nil {
			m.err = err
		}
	}
	m.anim.clear()
	if m.sprint != nil {
		m.sprints.session = m.sprint
		m.sprints.phase = sprintSummary
	}
	m.screen = screenSprint
}

// skipToResult gives up the wait above. Any keystroke or click while the board
// is finishing settles the animation and shows the result at once, so the pause
// is never something a fast player has to sit through. On a timed run the same
// skip deals the next board instead of raising a debrief.
//
// The input that skips is consumed rather than acted on, the way the splash
// swallows the key that dismisses it: a stray "n" should not start a puzzle
// nobody asked for.
func (m *Model) skipToResult() bool {
	if !m.pendingResult && !m.pendingDeal {
		return false
	}
	m.anim.clear()
	m.pendingResult = false
	if m.pendingDeal {
		m.dealNext()
		return true
	}
	m.openResult()
	return true
}

// applyStartupTheme resolves which theme to open with: an explicit override
// first, then whatever was saved, then the default. A name that resolves to
// nothing is reported rather than swallowed, so a typo in -theme is visible.
//
// saved is the startup snapshot of the preferences, read once by New; the
// override still wins over it.
func (m *Model) applyStartupTheme(override string, saved store.Settings) {
	want := override
	if want == "" {
		want = saved.Theme
	}

	t, ok := m.themeLib.Resolve(want)
	if !ok {
		m.err = fmt.Errorf("no theme named %.40q — using %s", want, theme.DefaultName)
	}
	m.themeName = t.Name
	setTheme(t)
}

// applyStartupLength resolves the mode the app opens on, the same way
// applyStartupTheme resolves the look: an explicit override first, then the
// saved choice, then the built-in default. An unsupported length is reported
// rather than silently corrected — a typo in -length should be visible — but is
// never fatal, and a saved zero simply means nothing was ever chosen.
func (m *Model) applyStartupLength(override int, saved store.Settings) {
	m.length = defaultLength

	want := override
	if want == 0 {
		want = saved.Length
	}
	switch {
	case want == 0:
	case words.SupportedLength(want):
		m.length = want
	default:
		m.err = fmt.Errorf("no %d-letter mode — using %d", want, defaultLength)
	}
}

// applyStartupDay resolves which date the daily plays. Unlike the theme and the
// mode there is nothing saved to fall back to — a date is not a preference — so
// it is the override or today. A date that will not parse is reported and
// ignored, the same as an unknown theme or an unsupported length.
func (m *Model) applyStartupDay(override string) {
	m.day = daily.Today()
	if override == "" {
		return
	}
	d, err := daily.ParseDay(override)
	if err != nil {
		m.err = err
		return
	}
	m.day = d
}

// applyStartupSplash resolves the startup art and how it is dismissed, the same
// shape as the theme and the mode: an override first, then what was saved, then
// the default. A name that resolves to nothing is reported rather than
// swallowed, and never fatal — art that stopped shipping between releases must
// cost a note on the error line, not a launch.
//
// "No splash" is carried as no art rather than as a flag, so there is one thing
// to check: raiseSplash puts up whatever art there is, and an empty banner
// simply never fits.
func (m *Model) applyStartupSplash(override string, s store.Settings) {
	mode, ok := parseSplashMode(s.SplashDismiss)
	if !ok {
		m.err = fmt.Errorf("no splash setting %.40q — using %s", s.SplashDismiss, mode.setting())
	}
	m.splash.mode = mode

	d, ok := parseSplashDuration(s.SplashMillis)
	if !ok {
		m.err = fmt.Errorf("splash length %dms is out of range — using %s",
			s.SplashMillis, splashDurationLabel(splashDuration))
	}
	m.splash.duration = d

	want := override
	if want == splashOn {
		// -splash on turns it back on for a run without saying which art, so it
		// falls through to the saved choice.
		want = ""
	}
	if want == "" {
		if s.Splash == splashOff {
			return
		}
		want = s.SplashArt
	}

	switch want {
	case splashOff:
		return
	case "":
		m.splash.art = banner.Default()
	case splashRandom:
		// Rolled once here, not once per frame: the splash must not flicker
		// between banners as it redraws.
		m.splash.art = banner.Random(nil)
	default:
		art, ok := banner.Get(want)
		if !ok {
			art = banner.Default()
			m.err = fmt.Errorf("no splash art named %.40q — using %s", want, art.Name)
		}
		m.splash.art = art
	}
}

// applyStartupMotion resolves how much the board animates: an override first,
// then what was saved, then the environment, then restrained. The same shape as
// the theme, the mode and the splash — and, like them, an unreadable value is
// reported on the error line rather than refused.
//
// The environment is consulted only when nobody has chosen: a player who has
// been to the settings screen has said what they want, and a $NO_MOTION left in
// a shell profile must not overrule them.
func (m *Model) applyStartupMotion(override string, s store.Settings) {
	if override != "" {
		want, ok := parseMotion(override)
		if !ok {
			m.err = fmt.Errorf("no motion setting %.40q — using %s", override, want.setting())
		}
		m.anim.motion = want
		return
	}

	saved := s.Motion
	if saved != "" {
		want, ok := parseMotion(saved)
		if !ok {
			m.err = fmt.Errorf("no motion setting %.40q — using %s", saved, want.setting())
		}
		m.anim.motion = want
		return
	}

	if prefersReducedMotion() {
		m.anim.motion = motionOff
		return
	}
	m.anim.motion = motionPronounced
}

// raiseSplash puts the splash in front of whatever screen is already live,
// remembering that screen as where dismissing goes. It does nothing when there
// is no art, or when the terminal is too small to draw it.
func (m *Model) raiseSplash() {
	m.splash.resize(m.width, m.height)
	if !m.splash.fits() {
		return
	}
	m.splash.next = m.screen
	m.splash.anim = &m.anim
	m.splash.animStarted = false
	m.screen = screenSplash
	// A caller that already has a measured terminal can start the sweep now. A
	// launch has no size yet; pushSize starts it with the first WindowSizeMsg so
	// startup time cannot make the first visible frame begin mid-sweep.
	if m.width > 0 && m.height > 0 {
		m.startSplashAnimation()
	}
}

// startSplashAnimation begins the startup sweep once, after the splash has a
// measured frame to appear in. A resize must not restart it.
func (m *Model) startSplashAnimation() {
	if m.screen != screenSplash || m.splash.animStarted {
		return
	}
	m.splash.animStarted = true
	// Nothing waits on the effect: the splash is dismissible from its first
	// frame, and a dismissal leaves the sweep to expire behind what came next.
	m.anim.beginSplash()
}

// dismissSplash reveals the screen underneath. Both the key path and the click
// path call it, and so does the timer, which is why it checks the screen: a
// timer that fires after a manual skip must do nothing rather than send an
// already-playing person somewhere.
func (m *Model) dismissSplash() tea.Cmd {
	if m.screen != screenSplash {
		return nil
	}
	m.screen = m.splash.next
	// The sweep belongs to the splash. Left running it keeps a 25 fps chain
	// alive for the rest of its ~1.1s behind the board, composing and
	// discarding frames nobody can see. Clearing it here stops the chain on its
	// next message; m.anim.live stays true until that already-armed tick lands,
	// so a new effect cannot start a second chain beside it.
	if m.anim.board.kind == animSplash {
		m.anim.clear()
	}
	return nil
}

// dismissErr clears the error line once the player has acted after it.
//
// The line used to stay for the rest of the session: nothing reset it, so a
// refusal from one screen — a deleted daily, a theme that would not resolve —
// was drawn on every screen after it, and a long value echoed into it (a
// browser query parameter, say) widened every frame until the app quit. Now an
// error lasts until the next key or click, which is when the player has had the
// chance to read it; whatever that input does may set a new one.
//
// The splash is the exception. A startup error is raised behind it, and the key
// that dismisses the splash is not a key spent reading the error, so the line
// survives that one keystroke and is there on the screen it reveals.
func (m *Model) dismissErr() {
	if m.screen == screenSplash {
		return
	}
	m.err = nil
	m.note = ""
}

// copyText is the one way the app asks for a clipboard write. The three copy
// actions — a result, the day's trio, a challenge code — all come through here,
// so a platform that has to know a copy was asked for (the browser does) hears
// about every one.
func (m *Model) copyText(text string) tea.Cmd {
	clip := m.clipboard
	if clip == nil {
		clip = tea.SetClipboard
	}
	return clip(text)
}

// settingsOf reads the saved preferences, or their defaults from a store that
// does not keep any.
func (m *Model) settingsOf() store.Settings {
	if ss, ok := m.store.(settingsStore); ok {
		return ss.Settings()
	}
	return store.Settings{}
}

// saveSettings writes preferences back, reporting a failure on the error line.
// Callers read-modify-write through settingsOf so one field never clobbers
// another.
func (m *Model) saveSettings(s store.Settings) {
	m.network = s.Network
	ss, ok := m.store.(settingsStore)
	if !ok {
		return
	}
	if err := ss.SaveSettings(s); err != nil {
		m.err = err
	}
}

// bankPlaytime adds a played session to the lifetime counter. It is the board's
// playtime hook, and the only thing that ever increases the figure.
//
// Read-modify-write like every other settings write, so a session banked while
// another preference is being changed cannot lose either one. A store that keeps
// no settings simply counts nothing.
func (m *Model) bankPlaytime(d time.Duration) {
	if d <= 0 {
		return
	}
	s := m.settingsOf()
	s.PlaytimeMS += d.Milliseconds()
	m.saveSettings(s)
}

// history is every saved puzzle, as All returns it, read again only when the
// store has written since the last read (store.Writes). The menu asks on every
// esc, and All decodes the whole history: about 70 ms at 1,000 puzzles in a
// browser (audit P3). Every puzzle write in this run goes through m.store, so
// the copy is never older than this run's own last write. A store that does
// not count its writes is read every time. The games are shared: read them,
// never change them.
func (m *Model) history() ([]*game.Game, error) {
	counter, counts := m.store.(store.Writes)
	var writes uint64
	if counts {
		writes = counter.Writes()
		if m.histOK && writes == m.histWrites {
			return m.hist, nil
		}
	}
	// The count is taken before the read, so a write that lands during it
	// makes the next call read again.
	games, err := m.store.All()
	if err != nil {
		m.histOK = false
		return nil, err
	}
	m.hist, m.histWrites, m.histOK = games, writes, counts
	return games, nil
}

// openProfile shows the profile from one pass over the saved puzzles. Both
// figures it needs — the summary and the playtime floor — read the same
// snapshot, which is why the scan lives here rather than in each of them: the
// screen used to read the whole store and then the root read it again for the
// counter.
//
// The floor is what an install whose history predates the counter shows, and it
// is written back the first time it wins, which is the whole of the migration.
func (m *Model) openProfile(s store.Settings) {
	// The shared history snapshot: opening the profile from the menu used to
	// decode every record a second time, moments after the menu had done it.
	games, err := m.history()
	if err != nil {
		m.err = err
		return
	}
	saved := time.Duration(s.PlaytimeMS) * time.Millisecond
	total := stats.Playtime(saved, games)
	if total > saved {
		s.PlaytimeMS = total.Milliseconds()
		m.saveSettings(s)
	}
	m.profile.reload(games, m.day, s.DisplayName, total)
}

// openCalendar raises the calendar fresh from the profile. The history is
// the shared copy; the calendar only reads it.
func (m *Model) openCalendar() {
	games, err := m.history()
	if err != nil {
		m.err = err
		return
	}
	m.calendar.reload(games, daily.DayIn(timeNow(), m.zone), m.zone)
	m.screen = screenCalendar
}

// returnToCalendar comes back from a day's puzzle list, where a puzzle may
// have been deleted, so the counts are read again.
func (m *Model) returnToCalendar() {
	if games, err := m.history(); err == nil {
		m.calendar.refresh(games, daily.DayIn(timeNow(), m.zone), m.zone)
	} else {
		m.err = err
	}
	m.screen = screenCalendar
}

// openCalendarDay lists the selected day's puzzles. A day with nothing on
// it opens nothing.
func (m *Model) openCalendarDay() tea.Cmd {
	if m.calendar.tally(m.calendar.cursor).Games == 0 {
		return nil
	}
	// The calendar has just read the history for its tallies, so the day's
	// list is built from that same snapshot rather than decoding it again.
	games, err := m.history()
	m.list.adoptGames(games, err)
	m.list.day, m.list.zone = m.calendar.cursor, m.zone
	m.list.apply()
	m.screen = screenList
	return nil
}

// openList shows the whole puzzle list from the shared history snapshot. The
// store's List is All followed by Summaries; the menu has usually just paid
// for All, so this spends only the summaries.
func (m *Model) openList() {
	games, err := m.history()
	m.list.adoptGames(games, err)
	m.screen = screenList
}

// openTrends raises the trends screen on the mode a new board would get.
func (m *Model) openTrends() {
	games, err := m.history()
	if err != nil {
		m.err = err
		return
	}
	m.trends.reload(games, m.length)
	m.screen = screenTrends
}

func (m *Model) updateCalendar(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	open, back := m.calendar.update(msg)
	switch {
	case back:
		return m, m.back()
	case open:
		return m, m.openCalendarDay()
	}
	return m, nil
}

func (m *Model) Init() tea.Cmd {
	// Batch drops the nils, so neither the splash timer nor the theme watch
	// needs a condition here: each decides for itself whether it exists. The
	// splash sweep normally starts when the first size arrives, after the first
	// frame can be composed at the right phase; animCmd also covers a splash
	// raised by a caller that already has a measured size.
	return tea.Batch(tick(), watchThemes(m.themeLib), m.splashCmd(), m.animCmd(), m.statusCmd(), m.probeCmd())
}

// splashCmd is the timer a timed splash runs on, or nil when there is nothing
// to time — no splash showing, or a mode that waits for input instead. It is a
// method rather than an inline condition in Init so a test can ask whether the
// timer was armed without waiting out its duration.
func (m *Model) splashCmd() tea.Cmd {
	if m.screen != screenSplash || !m.splash.mode.timed() {
		return nil
	}
	return splashTimer(m.splash.duration)
}

// pushSize hands the terminal's size to the screens that lay out against it.
// They shed or scroll rather than let the panel outgrow the terminal, which
// would take the top of the frame — title, close box and all — off the screen.
func (m *Model) pushSize() {
	if m.game != nil {
		m.game.resize(m.width, m.height)
	}
	m.roomResult.resize(m.width, m.height)
	m.profile.resize(m.width, m.height)
	m.calendar.resize(m.width, m.height)
	m.trends.resize(m.height)
	m.howTo.resize(m.width, m.height)
	m.about.resize(m.width, m.height)
	m.list.resize(m.height)
	m.themes.resize(m.height)

	// The splash is measured too late to be checked at startup — there is no
	// size until the first WindowSizeMsg — so this is where art too big for the
	// terminal gives up its turn rather than overflowing the frame. It is also
	// where its sweep starts, so the first composed frame is phase zero.
	m.splash.resize(m.width, m.height)
	if m.screen == screenSplash {
		if !m.splash.fits() {
			m.dismissSplash()
			return
		}
		m.startSplashAnimation()
	}
}

// Update is a thin wrapper so the animation chain is armed in exactly one
// place. Any handler below may start an effect, and animCmd is idempotent, so
// no branch can forget to arm one and none can arm a second.
//
// It also retires a frame-reuse request. The request is one-shot and belongs to
// the message that made it — the motion branch below — so anything else that
// arrives here means the frame has to be composed from the state this message
// leaves behind.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.reuse = false
	model, cmd := m.update(msg)
	// Batch drops nils, the same property Init relies on.
	return model, tea.Batch(cmd, m.animCmd())
}

// animCmd arms the next repaint, or nothing when nothing is animating. This is
// what makes the loop self-cancelling: the chain lives exactly as long as the
// effects do, and an idle board holds no timer at all.
func (m *Model) animCmd() tea.Cmd {
	if m.anim.live || !m.anim.busy(timeNow()) {
		return nil
	}
	m.anim.live = true
	return animFrame()
}

// tickChangesFrame reports whether the one-second clock can change what the
// current screen draws: a running board clock, a sprint, room or daily
// countdown, or a transient board message that is still showing or has just
// expired. When it returns false the tick still runs (it expires the sprint,
// asks for the day's count and kicks the renderer), but the frame is reused
// rather than rebuilt.
//
// Clearing an expired message here is deliberate: the game screen never clears
// it on a timer of its own, so this tick is the one that stops drawing it, and
// it reports a change so the frame that removes it is composed once.
func (m *Model) tickChangesFrame(now time.Time) bool {
	switch m.screen {
	case screenGame:
		if m.game == nil {
			return false
		}
		// A room board's round clock and the sprint's countdown both tick.
		if m.game.room != nil || (m.sprint != nil && m.sprint.running()) {
			return true
		}
		if msg := m.game.message; msg != "" {
			if now.Before(m.game.msgUntil) {
				return true
			}
			m.game.message = ""
			m.game.msgUntil = time.Time{}
			return true
		}
		// The header's elapsed clock runs from the first letter typed.
		return !m.game.sessionStart.IsZero() && !m.game.g.Status.Done()
	case screenRoom:
		// A live room shows a countdown; an any-time room's day count can turn
		// over at a day boundary. It is not an idle screen, so leave it alone.
		return true
	case screenDaily:
		// The heading counts down to the reset, and drops the countdown once
		// the day has turned over.
		return true
	}
	return false
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.pushSize()
		return m, nil

	case tickMsg:
		// A run the clock has ended is closed here as well as at the input
		// paths, so the summary appears even while nothing is being typed.
		if m.sprintExpired() {
			m.endSprint()
		} else if !m.tickChangesFrame(timeNow()) {
			// Nothing on this screen is a clock or an expiring message, so the
			// tick changes no byte the frame is made of. Ask View for the frame
			// already composed instead of rebuilding a menu, profile, list or
			// calendar once a second for nothing.
			m.reuse = true
		}
		// The menu's daily count rides the same clock: it asks only when the
		// menu is up and its last answer has gone stale.
		return m, tea.Batch(tick(), m.menuCountCmd())

	case animMsg:
		// The chain is re-armed by Update's wrapper, not here: clearing the flag
		// is all this branch owes it. A frame that arrives after everything has
		// settled — because a keystroke ended an effect, or the screen changed,
		// or motion was turned off — therefore re-arms nothing, the same way a
		// splashDoneMsg for a splash that is no longer timed does nothing.
		m.anim.live = false
		m.settlePendingResult()
		m.settlePendingDeal()
		m.settlePendingRoomResult()
		return m, nil

	case themesMsg:
		if msg.lib != nil {
			m.applyThemes(msg.lib)
		}
		// Re-armed from the model's library rather than the message's, so the
		// watch follows the swap instead of stamping the superseded one.
		return m, watchThemes(m.themeLib)

	case splashDoneMsg:
		// The mode is checked as well as the screen: only a timed splash arms a
		// timer, so one arriving for a splash that waits for input belongs to a
		// mode that has since changed, and must not cut it short.
		if m.splash.mode.timed() {
			return m, m.dismissSplash()
		}
		return m, nil

	case dailyMsg:
		if msg.err != nil {
			m.err = msg.err // stay where we are; nothing has been created
			return m, nil
		}
		// Transient until the first guess, like every other new puzzle: opening
		// the daily and walking away saves nothing.
		m.openGame(msg.g, false)
		return m, nil

	case statusMsg:
		if msg.err != nil {
			m.markGone(msg.err) // any other failure: stay quiet, try nothing more
			return m, nil
		}
		m.status = &msg.status
		if msg.status.Message != "" {
			m.note = serverNote(msg.status.Message)
		}
		return m, nil

	case menuCountMsg:
		m.menuCountBusy = false
		if msg.err != nil {
			m.markGone(msg.err)
			return m, nil
		}
		if msg.day == m.day.String() {
			m.menu.played = msg.played
		}
		return m, nil

	case dailyPostedMsg:
		m.markGone(msg.err)
		return m, nil

	case dailyCountMsg:
		if msg.err != nil {
			m.markGone(msg.err)
			return m, nil
		}
		if msg.day == m.daily.day.String() {
			m.daily.setCount(msg.length, msg.count)
		}
		return m, nil

	case roomDialedMsg:
		if m.room == nil || msg.gen != m.room.gen {
			// The session moved on while the dial was out.
			if msg.conn != nil {
				_ = msg.conn.Close()
			}
			return m, nil
		}
		if msg.err != nil {
			// One path for a lost connection, for a dial and a listen alike:
			// gone is gone, unwelcomed is unanswered, the rest walk back.
			return m, m.roomLost(msg.err)
		}
		m.room.conn = msg.conn
		return m, m.listen(msg.conn, msg.gen)

	case roomRecvMsg:
		if m.room == nil || msg.gen != m.room.gen {
			// Not this connection's: dropped, with no follow-up listen.
			return m, nil
		}
		if msg.err != nil {
			return m, m.roomLost(msg.err)
		}
		cmd := m.applyRoomMsg(msg.msg)
		if m.room == nil || msg.gen != m.room.gen || m.room.conn == nil {
			return m, cmd
		}
		return m, tea.Batch(cmd, m.listen(m.room.conn, msg.gen))

	case roomRetryMsg:
		return m, m.roomRetryNext(msg)

	case roomResultsMsg:
		return m, m.settleRefresh(msg)

	case roomProbeMsg:
		return m, m.settleProbe(msg)

	case roomCreatedMsg:
		m.roomMake.busy = false
		if msg.err != nil {
			if m.markGone(msg.err) {
				return m, nil
			}
			var status *online.StatusError
			switch {
			case errors.As(msg.err, &status) && status.Code == http.StatusServiceUnavailable:
				m.roomSay("rooms are switched off right now", true)
			default:
				m.roomSay("couldn't reach the server — try again", true)
			}
			return m, nil
		}
		m.upsertRoom(store.RoomEntry{
			Code:     msg.created.Code,
			Key:      msg.created.Key,
			Mode:     msg.opts.Mode,
			JoinedAt: timeNow().UTC(),
		})
		m.roomMake.note, m.roomMake.noteErr = "connecting…", false
		return m, m.openRoom(msg.created.Code, msg.created.Key, msg.opts.Mode)

	case backupFileMsg:
		// The load that asked for this has answered, so another may be asked.
		m.loadOut = false
		// The screen may have been left while the picker was open. Applying it
		// anyway would write a history nobody is looking at into the store and
		// report it to a screen that is not showing, so a file that arrives
		// late is dropped: the player asked from a screen they have since left.
		if m.screen != screenBackup {
			return m, nil
		}
		return m, m.applyBackup(msg)

	case backupAppliedMsg:
		// The merge is written; what is left is what the UI owns. It runs on
		// the UI goroutine, so it may touch the model — which the command that
		// produced this must not have.
		m.finishBackup(msg)
		return m, nil

	case tea.ColorProfileMsg:
		// What the terminal can actually show, reported once at startup. The
		// gradients are the only thing that reads it, and they fall back to a
		// flat palette colour when there is not the depth for them.
		setColorProfile(msg.Profile)
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseClickMsg:
		// Only the left button acts; a click on nothing is a no-op. Release is
		// deliberately ignored, so a target fires the moment it is pressed.
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		// The clock ending spends the click too: like a keystroke below, the
		// input arrived for a screen that has just been replaced.
		if m.sprintExpired() {
			m.endSprint()
			return m, nil
		}
		// Same rule as a keystroke: a click while the board is finishing spends
		// itself on the skip rather than on whatever it landed on.
		if m.skipToResult() {
			return m, nil
		}
		if a, ok := m.hits.at(msg.X, msg.Y); ok {
			m.dismissErr()
			return m, m.dispatch(a)
		}

	case tea.MouseMotionMsg:
		// A motion that changed nothing the frame draws — the pointer still on
		// the target it was on, and that target's row already selected — has
		// nothing to redraw. Asking the next View to hand back the frame that is
		// already on the terminal is the whole optimisation: the renderer would
		// drop an identical frame anyway, but only after View had composed it.
		if m.handleMotion(msg.X, msg.Y) {
			return m, nil
		}
		m.reuse = true
		return m, nil

	case tea.MouseWheelMsg:
		// The puzzle list and the theme list are the only things long enough
		// to scroll.
		delta := 0
		switch msg.Button {
		case tea.MouseWheelUp:
			delta = -1
		case tea.MouseWheelDown:
			delta = 1
		}
		switch m.screen {
		case screenList:
			m.list.scroll(delta)
		case screenThemes:
			m.themes.scroll(delta)
		}
	}
	return m, nil
}

// handleMotion records what the pointer is over so the next render can
// highlight it. On the menu and the puzzle list the selection follows the
// pointer as well, which is what makes one click enough to act.
//
// It reports whether anything a frame is made of changed. Hover identity is not
// enough on its own: the keyboard can have moved a selection since the last
// frame, and a pointer still resting inside the row it was last over has to put
// the selection back — that is what "the selection follows the pointer" means,
// and a motion that skipped it because the hover looked the same would leave the
// two disagreeing. Every pointer-following screen's own point method reports
// whether it moved anything, so the answer comes from the screen that owns the
// cursor rather than from a second copy of its rules here.
func (m *Model) handleMotion(x, y int) (changed bool) {
	a, _ := m.hits.at(x, y) // off any target, a is the zero action: no hover

	moved := false
	switch a.kind {
	case actMenuChoice:
		moved = m.menu.point(a.index)
	case actListRow, actDeletePuzzle:
		// The delete button carries the row it refers to, so hovering it keeps
		// the selection and the prompt talking about the same puzzle.
		moved = m.list.point(a.index)
	case actDailyRow:
		moved = m.daily.point(a.index)
	case actCalendarDay:
		moved = m.calendar.point(a.index)
	case actBackupSave:
		moved = m.backup.point(backupRowSave)
	case actBackupLoad:
		moved = m.backup.point(backupRowLoad)
	case actThemeRow:
		// Hovering a theme previews it, the same as arrowing onto it.
		moved = m.themes.point(a.index)
	case actFieldEdit, actFieldDone:
		moved = m.pointField(a.index)
	case actSettingNext, actSettingPrev:
		moved = m.settings.point(a.index)
	case actCustomNext, actCustomPrev:
		moved = m.custom.point(a.index)
	case actSocialChoice:
		moved = m.social.point(a.index)
	case actSprintNext, actSprintPrev:
		moved = m.sprints.point(a.index)
	case actRoomMakeNext, actRoomMakePrev:
		moved = m.roomMake.point(a.index)
	}

	if a == m.hover && !moved {
		return false
	}
	m.hover = a
	return true
}

// activeField is the text field the active screen is editing, or nil. It is
// what lets esc and the help bar treat text input the same way on every screen
// that has any, rather than each one being special-cased at the root.
func (m *Model) activeField() *textField {
	switch m.screen {
	case screenSettings:
		if m.settings.name.editing {
			return &m.settings.name
		}
	case screenCustom:
		if m.custom.secret.editing {
			return &m.custom.secret
		}
	case screenChallenge:
		if m.challenge.entry.editing {
			return &m.challenge.entry
		}
	case screenRoomJoin:
		if m.roomJoin.entry.editing {
			return &m.roomJoin.entry
		}
	}
	return nil
}

// fieldAt is the text field on the active screen's given row, or nil. Clicks
// carry the row, and the screen is what says which field sits there — so the
// four field actions serve every screen without one kind each.
func (m *Model) fieldAt(row int) *textField {
	switch m.screen {
	case screenSettings:
		if row == rowProfileName {
			return &m.settings.name
		}
	case screenCustom:
		if row == customRowSecret {
			return &m.custom.secret
		}
	case screenChallenge:
		if !m.challenge.creating && row == challengeRowCode {
			return &m.challenge.entry
		}
	case screenRoomJoin:
		if row == roomJoinRowCode {
			return &m.roomJoin.entry
		}
	}
	return nil
}

// pointField moves the active screen's cursor to a field's row, so that
// clicking a field selects it exactly as arrowing onto it would. It reports
// whether that moved the cursor, the same as the screens' own point methods.
func (m *Model) pointField(row int) bool {
	switch m.screen {
	case screenSettings:
		return m.settings.point(row)
	case screenCustom:
		return m.custom.point(row)
	case screenChallenge, screenRoomJoin:
		// The single-field screens have no cursor to move.
	}
	return false
}

// fieldCommitted is what a screen does when one of its fields has actually
// changed. A setting is written; a value that lives only for the next screen is
// not.
func (m *Model) fieldCommitted(row int) {
	switch m.screen {
	case screenSettings:
		// Only the name field commits here; a commit can ask for nothing back.
		m.commitSettings(row)
	}
}

// dispatch performs a clicked action. Every branch routes into the same methods
// the key handlers call, so clicking and typing cannot drift apart.
func (m *Model) dispatch(a action) tea.Cmd {
	switch a.kind {
	case actQuit:
		return m.quit()

	case actBack:
		// esc belongs to the editor while one is open: it abandons the draft
		// rather than the screen.
		if f := m.activeField(); f != nil {
			f.finish(false)
			return nil
		}
		return m.back()

	case actBackupSave, actBackupLoad:
		if m.screen != screenBackup {
			return nil
		}
		row := backupRowSave
		if a.kind == actBackupLoad {
			row = backupRowLoad
		}
		// Clicking a row also selects it, so the help bar's "enter" keeps
		// talking about the thing that was last acted on.
		m.backup.point(row)
		return m.doBackup(row)

	case actSplashDismiss:
		// The same method the key path calls; dismissSplash itself checks that
		// the splash is what is showing.
		return m.dismissSplash()

	case actMenuChoice:
		if m.screen != screenMenu || a.index >= len(m.menu.choices) {
			return nil
		}
		m.menu.point(a.index)
		return m.applyChoice(m.menu.choices[a.index])

	case actListRow:
		if m.screen != screenList {
			return nil
		}
		m.list.point(a.index)
		return m.openSelected()

	case actDailyRow:
		if m.screen != screenDaily {
			return nil
		}
		m.daily.point(a.index)
		return m.openSelectedDaily()

	case actDailyCopy:
		// The same method the c key calls; copyTrio itself checks there is a
		// finished trio to copy.
		return m.copyTrio()

	case actDeletePuzzle:
		if m.screen != screenList {
			return nil
		}
		m.list.point(a.index)
		// Unlike actNewPuzzle, a click does not skip the confirmation. Starting
		// a puzzle is undoable by starting another; this is not, and a row in a
		// list is an easy thing to mis-click. The first click arms the prompt,
		// and the prompt's own target — a different place on screen — is what
		// carries it out.
		if !m.list.confirmDelete {
			if _, ok := m.list.selected(); ok {
				m.list.confirmDelete = true
			}
			return nil
		}
		m.list.confirmDelete = false
		return m.deleteSelected()

	case actCancelDelete:
		if m.screen != screenList {
			return nil
		}
		m.list.confirmDelete = false
		return nil

	case actListFilter:
		if m.screen != screenList {
			return nil
		}
		// The same method the m, t and s keys call.
		m.list.cycle(a.index)
		return nil

	case actListFilters:
		if m.screen != screenList {
			return nil
		}
		// The same method the f key calls.
		m.list.toggleFilters()
		return nil

	case actOpenCalendar:
		if m.screen != screenProfile {
			return nil
		}
		m.openCalendar()
		return nil

	case actCalendarDay:
		if m.screen != screenCalendar {
			return nil
		}
		m.calendar.point(a.index)
		return m.openCalendarDay()

	case actCalendarRange:
		if m.screen != screenCalendar {
			return nil
		}
		m.calendar.showRange(a.index)
		return nil

	case actOpenTrends:
		if m.screen != screenProfile {
			return nil
		}
		m.openTrends()
		return nil

	case actTrendsPrev, actTrendsNext:
		if m.screen != screenTrends {
			return nil
		}
		if a.kind == actTrendsPrev {
			m.trends.step(-1)
		} else {
			m.trends.step(1)
		}
		return nil

	case actJumpTop, actJumpBottom:
		// The ends of a scrolling list, on whichever list is showing. Both go
		// through the same methods home and end do.
		top := a.kind == actJumpTop
		switch m.screen {
		case screenList:
			if top {
				m.list.jumpTop()
			} else {
				m.list.jumpBottom()
			}
		case screenThemes:
			if top {
				m.themes.jumpTop()
			} else {
				m.themes.jumpBottom()
			}
			// Moving the cursor previews, exactly as arrowing onto a row does.
			m.themes.preview()
		}
		return nil

	case actHowToPage:
		if m.screen != screenHowTo {
			return nil
		}
		// A dot and the help bar's arrows both carry the page they turn to, so
		// they land in the same method the keys step through.
		m.howTo.show(a.index)
		return nil

	case actThemeRow:
		if m.screen != screenThemes {
			return nil
		}
		m.themes.point(a.index)
		return m.commitTheme()

	case actThemeReload:
		if m.screen != screenThemes {
			return nil
		}
		// The same method the r key calls, so the two cannot drift.
		return m.reloadThemes()

	// The four field actions route through fieldAt, so a screen gets a working
	// text editor by naming its field rather than by growing four action kinds
	// and four arms of its own.
	case actFieldEdit:
		if f := m.fieldAt(a.index); f != nil {
			m.pointField(a.index)
			f.begin()
		}
		return nil

	case actFieldDone:
		if f := m.fieldAt(a.index); f != nil {
			changed := f.finish(true)
			if m.screen == screenChallenge {
				return m.openCurrentChallenge()
			}
			if changed {
				m.fieldCommitted(a.index)
			}
		}
		return nil

	case actFieldCancel:
		if f := m.fieldAt(a.index); f != nil {
			f.finish(false)
		}
		return nil

	case actFieldBackspace:
		if f := m.fieldAt(a.index); f != nil {
			f.deleteRune()
		}
		return nil

	case actCustomNext, actCustomPrev:
		if m.screen != screenCustom || m.custom.secret.editing {
			return nil
		}
		m.custom.point(a.index)
		// The same cycle method the arrow keys call.
		if a.kind == actCustomNext {
			m.custom.cycle(1)
		} else {
			m.custom.cycle(-1)
		}
		return nil

	case actCustomStart:
		if m.screen != screenCustom {
			return nil
		}
		return m.startCustom()

	case actSocialChoice:
		// While the leave prompt is up only its own two targets answer, the
		// same rule the keys follow: a stray click must not open a row.
		if m.screen != screenSocial || m.social.confirmLeave {
			return nil
		}
		m.social.point(a.index)
		if row, ok := m.socialRow(a.index); ok {
			return m.openSocialRow(row)
		}
		return nil

	case actChallengeNext, actChallengePrev:
		if m.screen != screenChallenge || !m.challenge.creating {
			return nil
		}
		delta := 1
		if a.kind == actChallengePrev {
			delta = -1
		}
		m.challenge.length = stepLength(m.challenge.length, delta)
		if err := m.challenge.generate(); err != nil {
			m.challenge.msg = challengeError(err)
		}
		return nil

	case actChallengeGenerate:
		if m.screen == screenChallenge && m.challenge.creating {
			if err := m.challenge.generate(); err != nil {
				m.challenge.msg = challengeError(err)
			}
		}
		return nil

	case actChallengeCopy:
		return m.copyChallenge()

	case actChallengeOpen:
		return m.openCurrentChallenge()

	case actSprintNext, actSprintPrev:
		if m.screen != screenSprint {
			return nil
		}
		m.sprints.point(a.index)
		// The same cycle method the arrow keys call.
		if a.kind == actSprintNext {
			m.sprints.cycle(1)
		} else {
			m.sprints.cycle(-1)
		}
		return nil

	case actSprintStart:
		if m.screen != screenSprint {
			return nil
		}
		return m.startSprint()

	case actSprintAgain:
		if m.screen != screenSprint || m.sprints.session == nil {
			return nil
		}
		return m.startSprint()

	case actRoomMakeStart:
		if m.screen != screenRoomMake {
			return nil
		}
		return m.makeRoom()

	case actRoomReady:
		if m.screen != screenRoom || m.room == nil {
			return nil
		}
		if me, ok := m.room.me(); ok && m.room.view.Phase == "lobby" && m.room.view.Mode == "live" {
			return m.sendRoom(online.SetReady(!me.Ready))
		}
		return nil

	case actRoomStart:
		// The same method the s key calls: host only, lobby only.
		if m.screen != screenRoom {
			return nil
		}
		r := m.room
		if r != nil && r.view.Mode == "live" && r.view.Phase == "lobby" &&
			r.view.Host == r.seat && !r.view.AutoStart {
			return m.sendRoom(online.Start())
		}
		return nil

	case actRoomPlay:
		if m.screen != screenRoom {
			return nil
		}
		if r := m.room; r != nil && r.view.Mode == "async" {
			return m.sendRoom(online.Start())
		}
		return nil

	case actRoomCopy:
		if m.room != nil {
			m.roomScreen.note, m.roomScreen.noteErr = "copy requested", false
			return m.copyText(m.room.view.Code)
		}
		return nil

	case actRoomLeave:
		if m.screen != screenRoom {
			return nil
		}
		return m.leaveRoom()

	case actSocialLeave:
		if m.screen != screenSocial {
			return nil
		}
		// The help bar's copy of the key's action: arm exactly the same prompt,
		// whose own targets carry it out.
		if row, ok := m.socialRow(a.index); ok && row.kind == socialRejoin {
			m.social.cursor = a.index
			m.social.confirmLeave = true
		}
		return nil

	case actRoomReview:
		return m.reviewRoomResult()

	case actRoomRematch:
		return m.rematchRoom()

	case actRoomRefresh:
		if m.screen != screenRoomResult {
			return nil
		}
		return m.refreshRoomResult()

	case actSocialLeaveConfirm:
		if m.screen != screenSocial || !m.social.confirmLeave {
			return nil
		}
		if row, ok := m.socialRow(m.social.cursor); ok {
			return m.leaveFromSocial(row)
		}
		return nil

	case actSocialLeaveCancel:
		if m.screen != screenSocial {
			return nil
		}
		m.social.confirmLeave = false
		return nil

	case actSettingNext, actSettingPrev:
		if m.screen != screenSettings {
			return nil
		}
		if m.settings.name.editing {
			return nil
		}
		m.settings.point(a.index)
		// Same cycle methods the arrow keys call, so the two paths cannot drift.
		if a.kind == actSettingNext {
			m.settings.cycle(1)
		} else {
			m.settings.cycle(-1)
		}
		return m.commitSettings(a.index)
	case actResultReview:
		return m.reviewResult()

	case actResultNext:
		return m.nextResult()

	case actResultCopy:
		return m.copyResult()
	}

	// Everything left belongs to the board.
	if m.screen != screenGame || m.game == nil {
		return nil
	}
	switch a.kind {
	case actLetter:
		m.game.typeLetter(a.letter)
	case actBackspace:
		m.game.deleteLetter()
	case actTrim:
		m.game.trimTo(a.index)
	case actSubmit:
		return m.submitGame()
	case actNewPuzzle:
		// A click is already deliberate, so it needs no tab-then-enter confirm.
		// During a timed run there is nothing to restart into: the run deals
		// its own boards.
		if m.game.room != nil || m.game.g.Room != nil {
			// A room board is the server's deal; the recall is where the room
			// screen already carries it.
			return nil
		}
		if !m.sprinting() {
			m.game.confirmNew = false
			return m.game.startNew()
		}
	case actCancelNew:
		m.game.confirmNew = false
	}
	return nil
}

// back is what esc does: leave the board, saving on the way out, and return to
// the menu.
func (m *Model) back() tea.Cmd {
	// A restore in flight owns the screen until it lands: leaving would put a
	// list or a board on top of a store that is still being written to.
	if m.screen == screenBackup && m.backup.restoring {
		return nil
	}
	// The appearance page is a page of settings, so esc there turns back to
	// the first page rather than leaving the screen.
	if m.screen == screenSettings && m.settings.page == pageAppearance {
		m.settings.closeAppearance()
		return nil
	}
	// Whatever was animating belongs to the screen being left.
	m.anim.clear()
	m.pendingResult = false

	switch {
	case m.screen == screenResult && m.game != nil:
		if err := m.game.leave(); err != nil {
			m.result.notice = saveFailed(err)
			return nil
		}
	case m.screen == screenGame && m.game != nil:
		// On a timed run, leaving the board ends the session: the clock is the
		// whole point of it, so there is no "pause" to return to. The summary
		// is what esc raises.
		if m.sprinting() {
			m.endSprint()
			return nil
		}
		m.game.exit()
	case m.screen == screenSprint:
		// Leaving the summary retires the run with it; "again" builds a fresh
		// one instead of resurrecting this.
		m.sprint = nil
	case m.screen == screenThemes:
		// Leaving the picker without choosing puts back the saved theme, so a
		// preview is never accidentally permanent.
		m.restoreTheme()
	case m.screen == screenList:
		// An armed prompt must not be waiting when the list is next opened.
		m.list.confirmDelete = false
	}
	// A day's puzzle list belongs to the calendar, and the calendar to the
	// profile, so esc walks back the way the player came.
	if m.screen == screenList && !m.list.day.IsZero() {
		m.returnToCalendar()
		return nil
	}
	if m.screen == screenCalendar || m.screen == screenTrends {
		m.openProfile(m.settingsOf())
		m.screen = screenProfile
		return nil
	}
	if m.screen == screenChallenge || m.screen == screenCustom {
		m.openSocialScreen()
		return nil
	}
	m.openMenu()
	return nil
}

// openMenu raises the menu, deriving the status line first. What it says is
// read off the saves, so it has to be recomputed every time the menu comes up
// — a puzzle finished, a mode of the day played, a puzzle deleted since the
// last visit would all otherwise be missed. The saves themselves come from
// history, which reads the disk again only after a write.
func (m *Model) openMenu() {
	if games, err := m.history(); err == nil {
		m.menu.reload(games, m.day)
	} else {
		m.menu.reload(nil, m.day)
	}
	// The day's count is the server's, not the disk's, so reload leaves it
	// alone; it goes when the player has turned the network off since.
	if !m.dailyOnline() {
		m.menu.played = 0
	}
	m.screen = screenMenu
}

// commitTheme keeps whatever the picker is currently previewing and writes it
// to the settings file. Both enter and a click land here.
func (m *Model) commitTheme() tea.Cmd {
	e, ok := m.themes.selected()
	if !ok || e.Theme == nil {
		return nil
	}
	m.themeName = e.Name
	m.themes.saved = e.Name
	setTheme(e.Theme)

	s := m.settingsOf()
	s.Theme = e.Name
	m.saveSettings(s)

	m.openMenu()
	return nil
}

// applyThemes takes a re-read theme library. It is the single place a reload
// lands, whether the watch noticed the change or the player asked for one.
func (m *Model) applyThemes(lib *theme.Library) {
	m.themeLib = lib

	if m.screen == screenThemes {
		// Keep the player's place in the list, then re-apply what the cursor is
		// on: editing the highlighted theme is the whole point of the loop, and
		// the preview is what shows the edit.
		m.themes.refresh(lib)
		m.themes.preview()
		return
	}

	// Anywhere else the committed theme is what is on screen, so re-apply that.
	m.restoreTheme()
}

// reloadThemes re-reads the directory on demand. Synchronous, the way startup
// reads it: the player asked, so the answer belongs in this frame.
func (m *Model) reloadThemes() tea.Cmd {
	m.applyThemes(m.themeLib.Reopen())
	return nil
}

// restoreTheme puts back the committed theme after an abandoned preview, and is
// also the fallback when a reload takes the committed theme away — Resolve
// already means "this name, else Tokyo Night, else the built-in default", so a
// theme file deleted or made unreadable under us lands somewhere valid rather
// than leaving whatever was previewed on screen.
//
// m.themeName is deliberately left alone: the settings file still names that
// theme, so putting the file back brings it back.
func (m *Model) restoreTheme() {
	t, _ := m.themeLib.Resolve(m.themeName)
	setTheme(t)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// ctrl+c always exits, and must not lose an in-progress puzzle.
	if msg.String() == "ctrl+c" {
		return m, m.quit()
	}

	// The error line belongs to the last thing that went wrong, and a key is
	// the player moving on from it. See dismissErr.
	m.dismissErr()

	// A run whose clock has run out ends before any key is read: whatever this
	// keystroke was meant for, it lands on the summary instead of a board that
	// is no longer part of the session.
	if m.sprintExpired() {
		m.endSprint()
		return m, nil
	}

	// A board still finishing its last guess gives way to the first key pressed,
	// which is spent on the skip itself.
	if m.skipToResult() {
		return m, nil
	}

	switch m.screen {
	case screenSplash:
		// Any key at all, which is why this arm reads no key: the splash offers
		// exactly one thing to do. In the fixed mode it offers nothing, and the
		// keystroke is swallowed rather than reaching the board behind it.
		if m.splash.mode.dismissible() {
			return m, m.dismissSplash()
		}
		return m, nil
	case screenMenu:
		return m.updateMenu(msg)
	case screenGame:
		// Enter may finish the puzzle and raise another screen, so the root's
		// shared keyboard/mouse submit path owns it. An armed tab prompt keeps
		// Enter inside gameScreen, where it confirms the replacement.
		if msg.String() == "enter" && !m.game.confirmNew {
			return m, m.submitGame()
		}
		cmd, back := m.game.update(msg)
		if back {
			// On a timed run, esc ends the run: the summary is where the
			// player lands, and the board is banked and saved on the way.
			if m.sprinting() {
				m.endSprint()
				return m, cmd
			}
			m.openMenu()
		}
		return m, cmd
	case screenResult:
		return m.updateResult(msg)
	case screenList:
		return m.updateList(msg)
	case screenDaily:
		return m.updateDaily(msg)
	case screenThemes:
		return m.updateThemes(msg)
	case screenSettings:
		return m.updateSettings(msg)
	case screenCustom:
		return m.updateCustom(msg)
	case screenSocial:
		return m.updateSocial(msg)
	case screenChallenge:
		return m.updateChallenge(msg)
	case screenSprint:
		return m.updateSprint(msg)
	case screenRoom:
		return m.updateRoom(msg)
	case screenRoomMake:
		return m.updateRoomMake(msg)
	case screenRoomJoin:
		return m.updateRoomJoin(msg)
	case screenRoomResult:
		return m.updateRoomResult(msg)
	case screenHowTo:
		if m.howTo.update(msg) {
			m.openMenu()
		}
		return m, nil
	case screenBackup:
		return m.updateBackup(msg)
	case screenProfile:
		switch msg.String() {
		case "esc", "q":
			m.openMenu()
		case "c":
			m.openCalendar()
		case "t":
			m.openTrends()
		}
		return m, nil
	case screenCalendar:
		return m.updateCalendar(msg)
	case screenTrends:
		if m.trends.update(msg) {
			return m, m.back()
		}
		return m, nil
	// A read-only screen with no cursor, so its whole key handling is "get
	// me out of here".
	case screenAbout:
		if key := msg.String(); key == "esc" || key == "q" {
			m.openMenu()
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) updateResult(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "r":
		return m, m.reviewResult()
	case "n":
		return m, m.nextResult()
	case "c":
		return m, m.copyResult()
	case "esc", "q":
		return m, m.back()
	default:
		return m, nil
	}
}

func (m *Model) updateMenu(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	choice, chosen := m.menu.update(msg)
	if !chosen {
		return m, nil
	}
	return m, m.applyChoice(choice)
}

// applyChoice acts on a menu entry, whether it was chosen with enter or clicked.
func (m *Model) applyChoice(c choice) tea.Cmd {
	switch c.kind {
	case choiceNewGame:
		g, err := newPuzzleCached(m.store, &m.taken, c.length)
		if err != nil {
			m.err = err
			return nil
		}
		m.length = c.length
		// With "remember last" on, playing a mode is how the default is set —
		// the settings screen is then a display of what you last played.
		if s := m.settingsOf(); s.RememberLast && s.Length != c.length {
			s.Length = c.length
			m.saveSettings(s)
		}
		m.openGame(g, false)

	case choiceDaily:
		return m.openDailyScreen()

	case choiceSocial:
		m.openSocialScreen()

	case choiceSprint:
		// Opened fresh every time, for the same reason as custom: the setup
		// rows and the summary are this visit's business.
		m.sprints = newSprintScreen(m.length)
		m.screen = screenSprint

	case choiceList:
		m.openList()

	case choiceProfile:
		m.openProfile(m.settingsOf())
		m.screen = screenProfile

	case choiceThemes:
		m.themes.reload(m.themeLib, m.themeName)
		m.screen = screenThemes

	case choiceSettings:
		m.settings.reload(m.settingsOf())
		m.screen = screenSettings

	case choiceHowTo:
		// Opened at the front every time: the pages are a sequence, and picking
		// the screen up where it was last left would start a first-time reader
		// halfway through it.
		m.howTo.reset()
		m.screen = screenHowTo

	case choiceBackup:
		// Opened fresh every time: a report of what an import did an hour ago
		// says nothing about what is on the machine now — the same reason the
		// how-to screen opens on its first page.
		m.backup.reset()
		m.measureStorage()
		m.screen = screenBackup

	case choiceAbout:
		m.about.reload(m.dataDir)
		m.screen = screenAbout

	case choiceQuit:
		return m.quit()
	}
	return nil
}

func (m *Model) updateBackup(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// A restore in flight owns the screen. It is writing records one save at a
	// time, and leaving would put a list or a board on top of a store
	// that is still changing under it. ctrl+c is answered above this switch, so
	// quitting is still possible; the import is add-only and each save is
	// atomic, so a partial one is already safe.
	if m.backup.restoring {
		return m, nil
	}
	if key := msg.String(); key == "esc" || key == "q" {
		return m, m.back()
	}
	row, act := m.backup.update(msg)
	if !act {
		return m, nil
	}
	return m, m.doBackup(row)
}

// doBackup runs one of the screen's two actions. Both the key path and the
// click path land here, so a row and its button cannot drift apart.
func (m *Model) doBackup(row int) tea.Cmd {
	if m.backup.restoring {
		return nil
	}
	switch row {
	case backupRowSave:
		m.saveBackup()
		return nil
	case backupRowLoad:
		return m.loadBackup()
	}
	return nil
}

// saveBackup writes the whole install through the platform's Transfer.
//
// The themes come from the library's own directory rather than from a path this
// package worked out; an empty directory — the browser, which has none — yields
// nothing to carry, which is exactly right.
func (m *Model) saveBackup() {
	if m.transfer == nil {
		return
	}
	themes, linked, err := theme.Files(m.themeLib.Dir())
	if err != nil {
		// One unreadable theme directory is not worth losing the puzzles over;
		// the archive is still worth writing without it.
		themes = nil
	}
	b, err := backup.Build(m.store, m.settingsOf(), themes, build.Get().String(), time.Now())
	if err != nil {
		m.backup.refused(err)
		return
	}
	where, err := m.transfer.Save(b)
	if err != nil {
		m.backup.refused(err)
		return
	}
	m.backup.saved(where, linked)
}

// loadBackup asks the platform for a file. Transfer.Load may block for as long
// as a file picker is open, which is why this is a command and not a call: the
// app keeps drawing, and the screen says what it is waiting for.
func (m *Model) loadBackup() tea.Cmd {
	// A load already out owns the answer: a second press would open a second
	// picker in a browser and, natively, merge the same file twice at once.
	if m.transfer == nil || m.loadOut {
		return nil
	}
	m.loadOut = true
	m.backup.waiting = true
	transfer := m.transfer
	return func() tea.Msg {
		b, from, err := transfer.Load()
		return backupFileMsg{b: b, from: from, err: err}
	}
}

// applyBackup takes a file the platform handed back and starts merging it.
//
// Everything about the merge itself belongs to internal/backup; what is here is
// only the split between what has to happen off the UI loop and what must not.
// Apply is one Store.Save per new record — at a large history that is a second
// or more, and running it inline froze the interface for all of it. So Update hands back a command, and the UI-owned half of the restore
// arrives as a backupAppliedMsg on the loop that owns the model.
//
// The command may not close over m: commands run on another goroutine. It
// captures the three immutable things Apply needs instead.
func (m *Model) applyBackup(msg backupFileMsg) tea.Cmd {
	// A merge already running owns the store until it lands. A file that
	// arrives now is dropped rather than merged beside it: two merges at once
	// write every record twice, and the first to finish would unlock the
	// screen while the second was still writing.
	if m.backup.restoring {
		return nil
	}
	switch {
	case msg.err != nil:
		m.backup.refused(msg.err)
		return nil
	case len(msg.b) == 0:
		// A picker closed without choosing. Not a failure.
		m.backup.cancelled()
		return nil
	}

	m.backup.applying()
	body, s, current := msg.b, m.store, m.settingsOf()
	return func() tea.Msg {
		res, err := backup.Apply(body, s, current)
		return backupAppliedMsg{res: res, err: err}
	}
}

// finishBackup does the UI-owned half of a restore: report a refusal, write the
// merged preferences, put the themes on disk, and apply a theme the archive
// filled in so the player sees it now rather than after a restart.
func (m *Model) finishBackup(msg backupAppliedMsg) {
	// A restore is what fills storage fastest, and one that failed part way —
	// a browser out of room is the likely reason — has still written records.
	m.measureStorage()
	if msg.err != nil {
		m.backup.refused(msg.err)
		return
	}
	res := msg.res

	if len(res.SettingsFilled) > 0 || res.PlaytimeAdded > 0 {
		m.saveSettings(res.Settings)
	}
	// A theme the archive named is applied through the picker's own path, so
	// the restore looks the way the player left it rather than the way this
	// install happened to be set up.
	if res.Settings.Theme != "" && res.Settings.Theme != m.themeName {
		m.themeName = res.Settings.Theme
		m.restoreTheme()
	}

	// Themes are written here rather than by Apply, which does no file I/O so
	// that the browser — with no theme directory at all — can use every other
	// part of it. An empty directory means there is nowhere to put them.
	added := 0
	if dir := m.themeLib.Dir(); dir != "" && len(res.Themes) > 0 {
		n, _, err := theme.WriteNew(dir, res.Themes)
		added = n
		if err != nil {
			// A refused theme name must not make a restore that moved a whole
			// history look like it failed, so it goes on the error line while
			// the report below still reports what landed.
			m.err = err
		}
	}
	m.backup.loaded(res, added)
}

func (m *Model) updateDaily(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Copying belongs to the day rather than to the highlighted mode, so it is
	// answered here rather than in the screen's own key handling — the same
	// reason the board's enter is answered by the root.
	if msg.String() == "c" {
		return m, m.copyTrio()
	}
	open, back := m.daily.update(msg)
	switch {
	case back:
		m.openMenu()
	case open:
		return m, m.openSelectedDaily()
	}
	return m, nil
}

// openDailyScreen shows the day's puzzles, re-reading what has been played of
// them. The date is resolved once at startup, so a session left open across UTC
// midnight keeps offering the day it started on until it is restarted — the
// alternative is the board changing under a player mid-puzzle.
func (m *Model) openDailyScreen() tea.Cmd {
	m.daily.reload(m.store, m.day)
	m.screen = screenDaily
	// How everyone did, for each mode this player has finished. An unfinished
	// mode asks nothing, so the screen cannot give a hint.
	var cmds []tea.Cmd
	for _, row := range m.daily.rows {
		if row.done() {
			cmds = append(cmds, m.dailyCountCmd(m.day.String(), row.length))
		}
	}
	return tea.Batch(cmds...)
}

// copyTrio puts the day's three boards on the clipboard, once all three are
// finished. It is the one guard both the key and the button pass through, so
// neither can offer a copy of a day that is not done.
func (m *Model) copyTrio() tea.Cmd {
	if m.screen != screenDaily || !m.daily.trio().complete() {
		return nil
	}
	m.daily.copyRequested = true
	return m.copyText(shareTrio(m.daily.day.String(), m.daily.rows))
}

// openSelectedDaily plays — or reviews — the highlighted mode's daily.
func (m *Model) openSelectedDaily() tea.Cmd {
	row, ok := m.daily.selected()
	if !ok {
		return nil
	}
	return m.openDaily(row.length)
}

// openDaily opens a day's puzzle for one mode.
//
// The order matters. What is already on disk is consulted first, so resuming or
// reviewing a daily never needs a seed at all — which is what will keep those
// working offline once seeds come from a network. Only a day with nothing saved
// asks the source, and because that may one day block, it does so as a command
// rather than inline.
func (m *Model) openDaily(length int) tea.Cmd {
	id := daily.ID(m.day, length)

	switch g, err := m.store.Load(id); {
	case err == nil:
		m.openGame(g, true)
		return nil
	case !errors.Is(err, store.ErrNotFound):
		m.err = err
		return nil
	}

	// Load reports a tombstone as ErrNotFound, so a deleted daily looks unplayed
	// here. Rebuilding it would save over that tombstone at the first guess and
	// destroy the record of how the day went, so it is refused instead.
	if spent, err := dailySpent(m.store, id); err != nil {
		m.err = err
		return nil
	} else if spent {
		m.err = errDailySpent
		return nil
	}

	// Nothing may close over m: commands run on another goroutine.
	src, day := m.dailySrc, m.day
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), dailyTimeout)
		defer cancel()

		g, err := daily.New(ctx, src, day, length)
		return dailyMsg{g: g, err: err}
	}
}

// dailySpent reports whether a daily was played and then deleted. It asks the
// store rather than the daily screen's rows, so the guard holds on any path
// that reaches a puzzle, not only the one that has just rendered the list.
//
// This is called only after Load has already reported ErrNotFound, which means
// the id either holds a tombstone or holds nothing at all — so the question is
// "does this id exist", and an id-only read answers it without decoding the
// player's history.
func dailySpent(s store.Store, id string) (bool, error) {
	return store.RecordExists(s, id)
}

func (m *Model) updateList(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	open, del, back := m.list.update(msg)
	switch {
	case back:
		return m, m.back()
	case open:
		return m, m.openSelected()
	case del:
		return m, m.deleteSelected()
	}
	return m, nil
}

func (m *Model) updateThemes(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	commit, back, reload := m.themes.update(msg)
	switch {
	case back:
		return m, m.back()
	case commit:
		return m, m.commitTheme()
	case reload:
		return m, m.reloadThemes()
	}
	return m, nil
}

func (m *Model) updateSettings(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	changed, back := m.settings.update(msg)
	if back {
		return m, m.back()
	}
	if changed {
		return m, m.commitSettings(m.settings.cursor)
	}
	return m, nil
}

func (m *Model) updateCustom(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	start, back := m.custom.update(msg)
	if back {
		// Leaving forgets the word: it must not be waiting here if the screen is
		// opened again by somebody else.
		m.custom.clear()
		return m, m.back()
	}
	if start {
		return m, m.startCustom()
	}
	return m, nil
}

func (m *Model) updateSocial(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	choice, act, back := m.social.update(msg)
	switch act {
	case socialLeave:
		if row, ok := m.socialRow(choice); ok {
			return m, m.leaveFromSocial(row)
		}
	case socialSelect:
		if row, ok := m.socialRow(choice); ok {
			return m, m.openSocialRow(row)
		}
	}
	if back {
		m.openMenu()
	}
	return m, nil
}

// socialRow is the screen's row at i. An index the screen does not name — a
// click on a frame that has since been redrawn — is absent, not some other
// row: a stale click falls to nothing.
func (m *Model) socialRow(i int) (socialRow, bool) {
	if i < 0 || i >= len(m.social.rows) {
		return socialRow{}, false
	}
	return m.social.rows[i], true
}

// leaveFromSocial carries the armed prompt out. A room this run is connected
// to goes through leaveRoom; one it is not connected to gets the best-effort
// leave command over a fresh dial. Either way the screen is rebuilt: the
// rows leave is what drops the room from this list.
func (m *Model) leaveFromSocial(row socialRow) tea.Cmd {
	code := row.entry.Code
	if m.room != nil && m.room.code == code {
		return m.leaveRoom()
	}
	m.dropRoom(code)
	cmd := leaveRoomCmd(m.online, code, m.roomHello(row.entry.Key))
	m.openSocialScreen()
	return cmd
}

// openSocialRow acts on whichever row was chosen, whether with enter or a
// click.
func (m *Model) openSocialRow(row socialRow) tea.Cmd {
	switch row.kind {
	case socialRejoin:
		return m.openRoomCode(row.entry.Code, row.entry.Key)
	case socialMakeRoom:
		m.roomMake = newRoomMake(m.length)
		m.screen = screenRoomMake
	case socialJoinRoom:
		m.roomJoin = newRoomJoin()
		m.screen = screenRoomJoin
	case socialNewChallenge:
		screen, err := newChallengeCreate(m.length)
		if err != nil {
			m.err = err
			return nil
		}
		m.challenge = screen
		m.screen = screenChallenge
	case socialEnterChallenge:
		m.challenge = newChallengeJoin("")
		m.screen = screenChallenge
	case socialCustom:
		m.custom = newCustomScreen(m.length)
		m.screen = screenCustom
	}
	return nil
}

func (m *Model) updateChallenge(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	open, copy, back, err := m.challenge.update(msg)
	switch {
	case err != nil:
		m.challenge.msg = challengeError(err)
	case back:
		m.openSocialScreen()
	case copy:
		return m, m.copyChallenge()
	case open:
		return m, m.openCurrentChallenge()
	}
	return m, nil
}

func (m *Model) copyChallenge() tea.Cmd {
	if m.screen != screenChallenge || !m.challenge.creating {
		return nil
	}
	m.challenge.copied = true
	return m.copyText(m.challenge.code.String())
}

func (m *Model) openCurrentChallenge() tea.Cmd {
	if m.screen != screenChallenge {
		return nil
	}
	c, err := m.challenge.parsed()
	if err != nil {
		m.challenge.msg = challengeError(err)
		if !m.challenge.creating {
			m.challenge.entry.begin()
		}
		return nil
	}
	return m.openChallenge(c)
}

var errChallengeSpent = errors.New("this challenge was deleted and cannot be played again")

// openChallenge follows the daily's deterministic lifecycle: saved state wins,
// a tombstone refuses recreation, and only a genuinely new code builds a board.
func (m *Model) openChallenge(c challenge.Code) tea.Cmd {
	id := c.ID()
	switch g, err := m.store.Load(id); {
	case err == nil:
		m.length = g.Length
		m.openGame(g, true)
		return nil
	case !errors.Is(err, store.ErrNotFound):
		m.challenge.msg = err.Error()
		return nil
	}
	if spent, err := dailySpent(m.store, id); err != nil {
		m.challenge.msg = err.Error()
		return nil
	} else if spent {
		m.challenge.msg = errChallengeSpent.Error()
		return nil
	}
	g, err := c.NewGame()
	if err != nil {
		m.challenge.msg = challengeError(err)
		return nil
	}
	m.length = g.Length
	m.openGame(g, false)
	return nil
}

// startCustom hands the terminal over: it turns the typed word into a board
// and shows it, having first forgotten the word.
//
// The order matters. The screen is cleared before openGame swaps to the board,
// so no later frame — a resize, a stale hover, coming back for a second round —
// can redraw what was typed. And because a new puzzle is transient until its
// first guess, a hand-over nobody plays leaves nothing on disk at all.
func (m *Model) startCustom() tea.Cmd {
	if msg := m.custom.check(); msg != "" {
		m.custom.msg = msg
		return nil
	}

	g, err := game.NewCustom(m.custom.secret.value, m.custom.length)
	if err != nil {
		m.err = err
		return nil
	}
	m.custom.clear()
	m.openGame(g, false)
	return nil
}

// commitSettings writes what the settings screen now holds. Cycling rows save
// immediately; the profile-name editor calls this only when its draft is kept,
// so escape can discard text without making settings generally transactional.
//
// row is what was just changed: only a change to the mode moves the length this
// run is playing, so toggling the other setting cannot quietly discard a
// -length override.
func (m *Model) commitSettings(row int) tea.Cmd {
	s := m.settingsOf()
	s.Length, s.RememberLast = m.settings.length, m.settings.rememberLast
	s.DisplayName = m.settings.name.value
	// Written out rather than left empty for the defaults: a preference someone
	// has actually visited should read back the same way it looks on screen.
	s.Splash = splashOff
	if m.settings.splash {
		s.Splash = splashOn
	}
	s.SplashArt = m.settings.splashArt
	s.SplashDismiss = m.settings.splashMode.setting()
	s.SplashMillis = int(m.settings.splashTime / time.Millisecond)
	s.Motion = m.settings.motion.setting()
	s.TileOutlines = m.settings.outlines
	s.Network = m.settings.network
	m.saveSettings(s)

	// Applied at once, to the board that is open as well as to the next one.
	m.outlines = m.settings.outlines
	if m.game != nil {
		m.game.outlines = m.outlines
	}

	if row == rowLength {
		// Take effect now rather than at the next launch.
		m.length = m.settings.length
	}
	if row == rowMotion {
		// Likewise immediate — and turning motion off settles whatever was
		// running, so the choice is visible in the frame that follows it rather
		// than after the current effect finishes.
		m.anim.motion = m.settings.motion
		if m.anim.motion == motionOff {
			m.anim.clear()
		}
	}

	// Turning network on is the moment to learn what the server offers.
	// Turning it off is the moment any room this run is in stops: the rooms
	// half is consent's tenant, and the store is right to outlive the socket.
	if row == rowNetwork {
		if !m.settings.network {
			m.closeRoom()
			return nil
		}
		// Ask for the menu's count again as soon as it is next shown: the
		// freshness window is about a consent that has not moved, and this one
		// has.
		m.menuCountAt = time.Time{}
		return m.statusCmd()
	}
	return nil
}

// openSelected resumes — or reviews — the highlighted puzzle.
func (m *Model) openSelected() tea.Cmd {
	summary, ok := m.list.selected()
	if !ok {
		return nil
	}
	g, err := m.store.Load(summary.ID)
	if err != nil {
		m.err = err
		return nil
	}
	m.openGame(g, true)
	return nil
}

// deleteSelected removes the highlighted puzzle and re-reads the list. It is
// the one destructive thing in the app, so both the key path and the click path
// arm a confirmation before reaching here.
//
// Nothing else has to be reconciled: a puzzle's code comes from its own id, so
// no other puzzle is disturbed, and the profile recomputes from what is left
// the next time it is opened. What is left of a *finished* puzzle is its
// tombstone (store.Delete, game.Tombstone) — the streak walk still sees that a
// win or a loss happened at that moment, so deleting a loss cannot merge the
// win runs either side of it and raise the longest streak.
func (m *Model) deleteSelected() tea.Cmd {
	summary, ok := m.list.selected()
	if !ok {
		return nil
	}
	if err := m.store.Delete(summary.ID); err != nil {
		m.err = err
		return nil
	}
	m.list.removed(summary.ID)
	// The shared history still holds the deleted puzzle (and the tombstone the
	// store keeps for a finished one); make the next reader reload it rather
	// than make this delete pay for a decode nothing on screen needs.
	m.histOK = false
	// A deleted puzzle's code stays reserved (a finished one keeps its
	// tombstone on disk), so the code cache only has to move its write mark.
	m.taken.wrote(m.store)
	return nil
}

// quit saves any open puzzle before exiting, so quitting mid-game is a pause
// rather than a loss.
func (m *Model) quit() tea.Cmd {
	m.Shutdown()
	return tea.Quit
}

// Shutdown is quit's work without the quit: it banks the open board's time,
// saves it and closes any room connection. The program calls it after the
// loop ends, because a signal (the terminal closing, a kill) ends the loop
// without passing through Update. It runs once; a second call does nothing.
func (m *Model) Shutdown() {
	if m.quitting {
		return
	}
	m.quitting = true
	// A room connection dies with the program; the room itself keeps running
	// for whoever is left in it, and this run shows up disconnected.
	m.closeRoom()
	if (m.screen == screenGame || m.screen == screenResult) && m.game != nil {
		if err := m.game.leave(); err != nil {
			m.err = err
		}
	}
}

// View composes the frame. It is called for every message the framework
// processes, so it is where a provably unchanged frame is worth not building:
// see the reuse handshake below and handleMotion.
func (m *Model) View() tea.View {
	// A one-shot request from the motion branch: the last Update proved nothing
	// the frame is made of changed, so the bytes already on the terminal are the
	// frame. Consumed here — the request belongs to the View that follows its
	// Update, and a later direct View call must compose rather than serve bytes
	// from an unknown moment. The hit map is deliberately left as it is: it
	// describes exactly this frame, which is what a click on it must resolve
	// through.
	if m.reuse && m.haveView {
		m.reuse = false
		return m.lastView
	}
	m.reuse = false

	v := m.compose()
	m.lastView, m.haveView = v, true
	return v
}

// compose builds the whole frame from the current state. It is split out of
// View so the reuse path above can hand back the previous frame without
// reaching it.
func (m *Model) compose() tea.View {
	var v tea.View
	v.AltScreen = true
	// Read from the active style set every frame, so switching theme in the
	// picker recolours the terminal itself and not just the panel.
	v.BackgroundColor = st.bg
	v.ForegroundColor = st.fg
	v.WindowTitle = brand.Name
	// Clicking is a first-class input here: every keybind has an on-screen
	// target. All-motion mode is what makes hover highlighting possible, since
	// it reports the pointer with no button held.
	v.MouseMode = tea.MouseModeAllMotion

	if m.quitting {
		return v
	}

	// Bubble Tea can deliver its colour profile before the first window size.
	// Painting the splash before it has a terminal to place it in would put an
	// unplaced panel at the top-left for one frame, then move the whole thing
	// when the size arrives. An empty unmeasured frame is the honest answer:
	// the first real frame is already in its final place.
	if m.screen == screenSplash && (m.width <= 0 || m.height <= 0) {
		return v
	}

	// Clickable regions are collected fresh each frame; only the hover carries
	// over from the last one.
	h := &hitMap{hover: m.hover}

	// Composition finished, so the markers left by mark() now sit at their
	// final coordinates: record them and strip them back out. The panel is
	// placed first: a marker's position is a terminal cell, and the panel's own
	// coordinates are relative to it.
	panel, pw, ph := m.framePanel(h)
	placed := panel
	if m.width > 0 && m.height > 0 {
		placed = placeCentreKnown(m.width, m.height, panel, pw, ph)
	}
	v.Content = h.scan(placed)
	// A frame taller than the terminal is not shown from the top, so the
	// coordinates just recorded are not the ones clicks arrive in. See clip.
	// An unmeasured height counts as unbounded, as it does everywhere else.
	if m.height > 0 {
		h.clip(lipgloss.Height(v.Content)-m.height, m.height)
	}
	m.hits = h
	return v
}

// How the win accent rises and falls: the number of colours it is mixed from,
// and the fractions of the moment spent arriving and leaving. The rest is spent
// at full accent, which is where the effect reads.
const (
	winSteps   = 24
	winRampIn  = 0.25
	winRampOut = 0.35
)

// frame composes the whole screen, placed in the terminal. It is separate from
// View so a test can compose the same screen with no hit map and prove that
// marking changes not one cell of the result (TestMarkersDoNotAffectLayout).
func (m *Model) frame(h *hitMap) string {
	panel, width, height := m.framePanel(h)
	if m.width > 0 && m.height > 0 {
		return placeCentreKnown(m.width, m.height, panel, width, height)
	}
	return panel
}

// framePanel composes the panel itself and reports the size it came out at, so
// the caller can place it without measuring it again: every line of a panel is
// the same width by construction (drawPanel draws a rule as wide as the longest
// content line and a side glyph either side of each line).
func (m *Model) framePanel(h *hitMap) (panel string, width, height int) {
	body, help := m.activeScreen(h)
	if m.err != nil {
		// Centred, and the body squared off first: joined left, an error wider
		// than the screen it is reporting on dragged that screen to the left.
		body = joinVerticalCentre(
			block(body), "", st.err.Render(safeText(fmt.Sprintf("error: %v", m.err))))
	} else if m.note != "" {
		// A note is the softer line — the server's status message, or why an
		// online part stopped — and is dismissed like an error. An error wins
		// over a note.
		body = joinVerticalCentre(
			block(body), "", st.muted.Render(safeText(m.note)))
	}

	// Squared and centred at the panel's width once, then handed to the panel
	// as lines: see frameContent for why the measurement does not repeat there.
	lines, contentWidth := frameContent(body, help, bodyWidth(m.width))

	// Box the content in a rounded, titled panel (btop-style) and centre that
	// panel in the terminal. The border hugs the content, not the terminal
	// edges. Before the first WindowSizeMsg the dimensions are zero, so the
	// panel is emitted on its own.
	//
	// A solved board accents the whole frame for a moment: the same runes at the
	// same width, in the colour the theme already uses for emphasis. The accent
	// rises and falls across that moment rather than switching on and off, so
	// the frame answers a win the way the tiles do — by turning, not by
	// blinking — and it lands back on the border colour it started from, which
	// is the settled frame. On a terminal that cannot blend, the run is flat in
	// the accent and this is the hard swap it always was.
	//
	// That per-frame colour is why the two draws are separate functions: the
	// ordinary frame is the same material every time and is cached, and only the
	// accent pays to render its rule afresh.
	title, status, corner := m.screenTitle(), m.screenStatus(), m.closeBox(h)
	if p, winning := m.anim.winning(timeNow()); winning {
		lit := blend(winSteps, st.border.GetForeground(), st.accent.GetForeground())
		strength := min(p/winRampIn, (1-p)/winRampOut, 1)
		border := st.border.Foreground(colorAt(lit, int(max(strength, 0)*float64(winSteps-1))))
		panel = renderPanelLitLines(title, status, corner, lines, contentWidth, border)
	} else {
		panel = renderPanelLines(title, status, corner, lines, contentWidth)
	}
	// drawPanel's rule and every content line are contentWidth+2*padX cells
	// between the two side glyphs; the panel's vertical padding adds a row
	// above and below the content and the two rules add a border row each.
	return panel, contentWidth + 2 + 2*st.metric.PanelPadX, len(lines) + 2*st.metric.PanelPadY + 2
}

// placeCentreKnown centres a block whose size the caller already knows in a
// width×height cell. Every line of the block must be blockWidth cells wide;
// the panel guarantees that by construction.
//
// It is lipgloss.Place(w, h, Center, Center, s) without that function's parse
// of every line. Place measures the block once to find its widest line and then
// measures every line again to pad it; the panel is the largest block the app
// draws and this runs once per message, so both passes are worth not paying.
//
// The odd gaps follow lipgloss's own rule and are easy to get backwards: Place
// puts the extra **right** column and the extra **bottom** row, unlike
// Align(Center) (extra right) and JoinVertical's Centre (extra left). The
// fallback exists so content this UI does not write — a tab or a CRLF in some
// future string — is still placed by the library rather than by a near miss.
func placeCentreKnown(width, height int, s string, blockWidth, blockHeight int) string {
	if width <= blockWidth && height <= blockHeight {
		return s
	}
	if strings.IndexByte(s, '\t') >= 0 || strings.Contains(s, "\r\n") {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, s)
	}

	lines := strings.Split(s, "\n")
	blankWidth := blockWidth
	if width > blankWidth {
		blankWidth = width
	}
	if width > blockWidth {
		gap := width - blockWidth
		left := gap / 2
		right := gap - left
		l, r := strings.Repeat(" ", left), strings.Repeat(" ", right)
		for i := range lines {
			lines[i] = l + lines[i] + r
		}
	}
	if height > len(lines) {
		gap := height - len(lines)
		top := gap / 2
		bottom := gap - top
		blank := strings.Repeat(" ", blankWidth)
		out := make([]string, 0, height)
		for range top {
			out = append(out, blank)
		}
		out = append(out, lines...)
		for range bottom {
			out = append(out, blank)
		}
		lines = out
	}
	return strings.Join(lines, "\n")
}

// closeBox is the × inlaid at the right end of the panel's top border. Quitting
// has to be reachable with the mouse from every screen, not just the menu.
func (m *Model) closeBox(h *hitMap) string {
	quit := action{kind: actQuit}
	style := st.muted
	if h.hovered(quit) {
		style = st.hover(st.err)
	}
	return " " + h.mark(quit, style.Render(st.glyph.Close)) + " "
}

// screenTitle is the label shown in the panel's top border.
func (m *Model) screenTitle() string {
	switch m.screen {
	case screenGame:
		return m.boardTitle()
	case screenResult:
		return "result"
	case screenList:
		return "puzzles"
	case screenDaily:
		return "daily"
	case screenProfile:
		return "profile"
	case screenThemes:
		return "themes"
	case screenSettings:
		if m.settings.page == pageAppearance {
			return "appearance"
		}
		return "settings"
	case screenCustom:
		return "custom"
	case screenSocial:
		return "social play"
	case screenChallenge:
		return "challenge"
	case screenSprint:
		return "sprint"
	case screenRoomMake:
		return "new room"
	case screenRoomJoin:
		return "join room"
	case screenRoom:
		return "room"
	case screenRoomResult:
		return "result"
	case screenHowTo:
		return "how to play"
	case screenAbout:
		return "about"
	case screenBackup:
		return "backup"
	case screenCalendar:
		return "calendar"
	case screenTrends:
		return "trends"
	default:
		return brand.Name
	}
}

// boardTitle names the kind of board being played. The board's header already
// carries the product name with the puzzle's code — that pair is the puzzle's
// name, the same one the result screen and the shared text use — so a title of
// the product name as well said it twice and left the kind of board to the
// status inlay. The inlay now leaves the kind to this.
func (m *Model) boardTitle() string {
	if m.game == nil {
		return brand.Name
	}
	g := m.game.g
	if m.game.room != nil || g.Room != nil {
		// The board is a room's: the kind is the room, in its title and in
		// this one place the panel's rule says it.
		return "room"
	}
	switch {
	case m.sprint != nil:
		return "sprint"
	case g.Daily != "":
		return "daily"
	case g.Custom:
		return "custom"
	case g.Challenge != nil:
		return "challenge"
	}
	return "puzzle"
}

// screenStatus is what the panel's top rule carries at its right end: the one
// fact about the screen that is worth reading without looking away from what
// you are doing. It is a label, never a control, and the panel drops it rather
// than crowd the rule on a narrow terminal.
//
// Nothing here may repeat what the screen already says in its own body — the
// board's mode and score live here *instead* of in its header.
func (m *Model) screenStatus() string {
	switch m.screen {
	case screenGame:
		if m.game == nil {
			return ""
		}
		// The kind of board is the title (boardTitle); the date is not, and
		// it is what tells one daily from another.
		g := m.game.g
		what := fmt.Sprintf("%d letters", g.Length)
		if g.Daily != "" {
			what = fmt.Sprintf("%s · %s", g.Daily, what)
		}
		return fmt.Sprintf("%s · %d/%d", what, g.Attempts(), g.MaxAttempts)

	case screenList:
		if m.list.filtered() {
			return fmt.Sprintf("%d of %d", len(m.list.items), len(m.list.all))
		}
		if n := len(m.list.all); n > 0 {
			return fmt.Sprintf("%d saved", n)
		}

	case screenDaily:
		// The day's progress, which is the question this screen exists to
		// answer; the trio line under the rows carries the rest of it.
		if t := m.daily.trio(); t.done > 0 {
			return fmt.Sprintf("%d/%d done", t.done, t.of)
		}

	case screenProfile:
		// Whose profile it is. This was the body's heading until the body
		// stopped repeating the rule; the name is the one part that did not.
		return safeText(m.profile.displayName)
	}
	return ""
}

func (m *Model) activeScreen(h *hitMap) (body, help string) {
	switch m.screen {
	case screenSplash:
		return m.splash.view(h), m.splash.help(h)
	case screenGame:
		return m.game.view(h), m.game.help(h)
	case screenResult:
		return m.result.view(h), m.result.help(h)
	case screenList:
		return m.list.view(h), m.list.help(h)
	case screenDaily:
		return m.daily.view(h), m.daily.help(h)
	case screenProfile:
		return m.profile.view(h), m.profile.help(h)
	case screenThemes:
		return m.themes.view(h), m.themes.help(h)
	case screenSettings:
		return m.settings.view(h), m.settings.help(h)
	case screenCustom:
		return m.custom.view(h), m.custom.help(h)
	case screenSocial:
		return m.social.view(h), m.social.help(h)
	case screenChallenge:
		return m.challenge.view(h), m.challenge.help(h)
	case screenSprint:
		return m.sprints.view(h), m.sprints.help(h)
	case screenRoomMake:
		return m.roomMake.view(h), m.roomMake.help(h)
	case screenRoomJoin:
		return m.roomJoin.view(h), m.roomJoin.help(h)
	case screenRoom:
		return m.roomScreen.view(h, m.room), m.roomScreen.help(h, m.room)
	case screenRoomResult:
		// The consent here is the one read when the screen was opened: asking
		// the store again would open settings.json on every frame, and this is
		// a button, not a permission check. The action itself asks live — see
		// refreshRoomResult — so a stale answer here can only hide or show a
		// hint, never authorise a call.
		return m.roomResult.view(h), m.roomResult.help(h, m.room, m.roomResult.consent)
	case screenHowTo:
		return m.howTo.view(h), m.howTo.help(h)
	case screenAbout:
		return m.about.view(h), m.about.help(h)
	case screenBackup:
		return m.backup.view(h), m.backup.help(h)
	case screenCalendar:
		return m.calendar.view(h), m.calendar.help(h)
	case screenTrends:
		return m.trends.view(h), m.trends.help(h)
	default:
		return m.menu.view(h), m.menu.help(h)
	}
}

// --- menu ---

type choiceKind int

const (
	choiceNewGame choiceKind = iota
	choiceDaily
	choiceSocial
	choiceSprint
	choiceList
	choiceProfile
	choiceThemes
	choiceSettings
	choiceBackup
	choiceHowTo
	choiceAbout
	choiceQuit
)

type choice struct {
	kind   choiceKind
	label  string
	length int // for choiceNewGame
}

type menuScreen struct {
	choices []choice
	cursor  int

	// labelWidth is the widest choice label, measured once when the menu is
	// built. Labels never change, and the screen centres every row inside this
	// column on every frame.
	labelWidth int

	// What the status line under the title is made of: how many of the day's
	// modes are finished, and the player's current win streak. Derived by
	// reload from the saved games every time the menu is raised — never
	// stored, never carried over from the last visit.
	modesDone int
	modesOf   int
	streak    int

	// played is how many daily boards everyone has finished today, all modes
	// summed, from the server. Zero shows nothing. Unlike the two above it is
	// not derived from disk, so reload does not touch it; see menuCountCmd.
	played int
}

// reload derives the status line from what is on disk. One pass over the saves
// feeds both halves, the same bargain the daily screen's trio makes; a read
// error leaves it empty rather than half-said.
func (m *menuScreen) reload(games []*game.Game, day daily.Day) {
	m.modesDone, m.modesOf, m.streak = 0, len(words.Lengths), 0
	if games == nil {
		return
	}
	// The day's three ids, then one pass over the history: a map of every
	// saved id would allocate for the whole library to answer about three.
	want := make(map[string]bool, len(words.Lengths))
	for _, n := range words.Lengths {
		want[daily.ID(day, n)] = true
	}
	for _, g := range games {
		if want[g.ID] && !g.Deleted && g.Status.Done() {
			m.modesDone++
		}
	}
	m.streak = stats.CurrentStreak(games)
}

// status is the line itself, or "" when there is nothing to say: no mode of
// the day finished and no streak running renders the menu exactly as it was
// before the line existed.
func (m *menuScreen) status() string {
	var parts []string
	if m.modesDone > 0 {
		parts = append(parts, fmt.Sprintf("daily %d/%d", m.modesDone, m.modesOf))
	}
	if m.streak > 0 {
		parts = append(parts, fmt.Sprintf("streak %d", m.streak))
	}
	switch {
	case m.played == 1:
		parts = append(parts, "1 daily today")
	case m.played > 1:
		parts = append(parts, formatCount(m.played)+" dailies today")
	}
	return strings.Join(parts, " · ")
}

// newMenuScreen builds the menu. transfers says whether this build can move a
// backup file; a build that cannot is offered no backup row at all.
func newMenuScreen(transfers bool) menuScreen {
	// Word lengths lead the menu; they are the game's difficulty modes.
	choices := make([]choice, 0, len(words.Lengths)+10)
	for _, n := range words.Lengths {
		choices = append(choices, choice{
			kind:   choiceNewGame,
			label:  fmt.Sprintf("%d letters", n),
			length: n,
		})
	}
	choices = append(choices,
		// The daily sits under the modes rather than among them: it is not a
		// fourth difficulty, it is those same modes on a shared board.
		choice{kind: choiceDaily, label: "daily"},
		// Under the daily for the same reason: another way to get a board,
		// rather than another difficulty.
		choice{kind: choiceSocial, label: "social play"},
		// Sprint is the last of the ways to get a board: a timed run of them.
		choice{kind: choiceSprint, label: "sprint"},
		choice{kind: choiceList, label: "puzzles"},
		choice{kind: choiceProfile, label: "profile"},
		choice{kind: choiceThemes, label: "themes"},
		choice{kind: choiceSettings, label: "settings"},
	)
	// Under settings, above the reference screens: it acts on the whole install
	// rather than on a puzzle, which is what the rows around it do.
	if transfers {
		choices = append(choices, choice{kind: choiceBackup, label: "backup"})
	}
	choices = append(choices,
		// The two reference screens sit at the foot, together: one explains the
		// game, the other explains the build.
		choice{kind: choiceHowTo, label: "how to play"},
		choice{kind: choiceAbout, label: "about"},
		choice{kind: choiceQuit, label: "quit"},
	)
	m := menuScreen{choices: choices}
	for _, c := range choices {
		if w := lipgloss.Width(c.label); w > m.labelWidth {
			m.labelWidth = w
		}
	}
	return m
}

func (m *menuScreen) update(msg tea.KeyPressMsg) (choice, bool) {
	switch msg.String() {
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.choices)-1)
	case "q":
		return choice{kind: choiceQuit}, true
	case "enter", " ":
		return m.choices[m.cursor], true
	}
	return choice{}, false
}

// point selects a row, for the pointer to move the cursor with. It reports
// whether that changed anything: a pointer already on the selected row has
// nothing to redraw, and the root uses the answer to skip composing a frame.
func (m *menuScreen) point(i int) bool {
	if i < 0 || i >= len(m.choices) || m.cursor == i {
		return false
	}
	m.cursor = i
	return true
}

func (m *menuScreen) view(h *hitMap) string {
	// The tagline sits under the title rather than beside it. On one line it was
	// the widest thing on the screen, and centring the list against it put the
	// choices well to the right of the word they belong under.
	//
	// Once there is something to say, the day's progress says it instead: a
	// returning player reads their status where a new one reads the tagline.
	// The two swap places rather than stack, so the menu never grows a row —
	// it has no height budget, and a short terminal loses its top.
	under := tagline
	if s := m.status(); s != "" {
		under = s
	}
	// The panel's rule carries the name, so the line under it leads the body.
	heading := st.muted.Render(under)

	// Labels are centred inside a column as wide as the longest, with the
	// selection markers held in fixed-width gutters either side. The gutters are
	// what this screen got wrong before: it centred marker-plus-label as one
	// unit, so selecting a row shifted its label sideways. Kept out of the
	// centring, the markers appear beside a label that has not moved.
	labelWidth := m.labelWidth
	if labelWidth == 0 {
		// A menu built by a literal rather than newMenuScreen: measure it here
		// rather than centring every label in a zero-width column.
		for _, c := range m.choices {
			if w := lipgloss.Width(c.label); w > labelWidth {
				labelWidth = w
			}
		}
	}
	// Padding goes on before styling: padding an already-styled string counts
	// its escape codes as characters. An odd gap cannot be halved, so the odd
	// column goes right, as lipgloss's own Align(Center) does — consistently, so
	// the rows lean the same way rather than alternating.
	pad := func(label string) string {
		gap := labelWidth - lipgloss.Width(label)
		return strings.Repeat(" ", gap/2) + label + strings.Repeat(" ", gap-gap/2)
	}
	blank := strings.Repeat(" ", lipgloss.Width(st.glyph.Cursor))
	trail := strings.Repeat(" ", lipgloss.Width(st.glyph.CursorRight))

	rows := make([]string, len(m.choices))
	for i, c := range m.choices {
		var row string
		if i == m.cursor {
			row = st.cursor.Render(st.glyph.Cursor) +
				st.menuPick.Render(pad(c.label)) +
				st.cursor.Render(st.glyph.CursorRight)
		} else {
			// Two weights, not one: the ways to get a board read brighter than
			// the ways to get somewhere else. It is the cheapest hierarchy there
			// is — no rule, no blank row, nothing that costs a line on a
			// terminal that has none to spare.
			row = blank + m.weight(c).Render(pad(c.label)) + trail
		}
		// Every row is the same width now, so the whole row is the click target
		// and aiming at it is forgiving. Hovering it moves the cursor, which is
		// highlight enough.
		rows[i] = h.mark(action{kind: actMenuChoice, index: i}, row)
	}

	// block, not JoinVertical, holds the list together: the rows are already the
	// same width, and squaring them off is what makes the outer join slide the
	// whole list under the heading rather than re-centring each row.
	list := block(strings.Join(rows, "\n"))
	return joinVerticalCentre(heading, "", list)
}

// weight is how an unselected row is drawn. Playing is what the menu is for, so
// the modes, the daily and a custom board carry the text colour; everything
// below them is navigation and stays muted.
func (m *menuScreen) weight(c choice) lipgloss.Style {
	switch c.kind {
	case choiceNewGame, choiceDaily, choiceSocial, choiceSprint:
		return st.text
	default:
		return st.muted
	}
}

func (m *menuScreen) help(h *hitMap) string {
	return renderHelp(h,
		helpItem{keys: "↑/↓", label: "move"},
		helpItem{keys: "enter", label: "select", act: action{kind: actMenuChoice, index: m.cursor}},
		helpItem{keys: "q", label: "quit", act: action{kind: actQuit}},
	)
}

// compile-time check that the root model satisfies the framework contract.
var _ tea.Model = (*Model)(nil)
