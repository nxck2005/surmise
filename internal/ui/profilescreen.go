package ui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/nxck2005/surmise/internal/daily"
	"github.com/nxck2005/surmise/internal/game"
	"github.com/nxck2005/surmise/internal/stats"
	"github.com/nxck2005/surmise/internal/words"
)

// distributionWidth is the character width of the longest histogram bar.
const distributionWidth = 24

// profileScreen shows aggregate performance, in the spirit of a typing test's
// account page.
type profileScreen struct {
	summary     stats.Summary
	err         error
	displayName string

	// playtime is the lifetime counter, supplied by the root. It is not part of
	// summary because summary answers a narrower question: it leaves out custom
	// puzzles and deleted records, and this figure leaves out nothing.
	playtime time.Duration

	// width and height are the terminal's, pushed down by the root so the
	// screen can shed what it cannot afford to draw. Zero means unmeasured,
	// which counts as unbounded.
	width, height int
}

func (m *profileScreen) resize(w, h int) { m.width, m.height = w, h }

// reload shows a history the caller has already read. Taking the games rather
// than a store is what lets one pass over the saves feed both this summary and
// the playtime floor — Model.openProfile is the caller that does it. The day
// comes from the root rather than from the clock so that -day moves the daily
// streak the same way it moves the board: the screen and the puzzle it
// describes agree on what today is. The display name and playtime likewise
// come from the root, which is where the settings live.
func (m *profileScreen) reload(games []*game.Game, today daily.Day, displayName string, playtime time.Duration) {
	m.displayName = sanitizeDisplayName(displayName)
	m.playtime = playtime
	m.err = nil
	m.summary = stats.ComputeAt(games, today)
}

func (m *profileScreen) view(h *hitMap) string {
	if m.err != nil {
		return block(st.err.Render(safeText(fmt.Sprintf("could not read puzzles: %v", m.err))))
	}

	s := m.summary
	if s.Played == 0 && s.InPlay == 0 {
		return block(st.muted.Render("no games played yet"))
	}

	// The sections stay left-joined: these are label-over-value columns and a
	// histogram, which only read if they share a left edge. block squares the
	// finished block off so the panel centres it as one.
	var sections []string
	sections = append(sections,
		renderStatRow([]stat{
			{"played", fmt.Sprint(s.Played)},
			{"won", fmt.Sprint(s.Won)},
			{"win rate", formatPercent(s.WinRate)},
		}),
		"",
	)

	timeRow := []stat{
		{"avg attempts", formatFloat(s.AvgAttempts)},
		{"avg time", formatDuration(s.AvgTime)},
		{"streak", fmt.Sprintf("%d (max %d)", s.CurrentStreak, s.MaxStreak)},
	}
	playtime := stat{"playtime", stats.FormatPlaytime(m.playtime)}

	// Playtime rides on the time row when there is room for a fourth cell, and
	// takes a row of its own when there is not. Both are committed: the figure
	// never sheds. Which way round costs something different — a fourth cell
	// needs twenty more columns, a row of its own two more lines — and a narrow
	// terminal is the one that cannot pay in width.
	if w := bodyWidth(m.width); w == 0 || w >= 4*statWidth {
		sections = append(sections, renderStatRow(append(timeRow, playtime)))
	} else {
		sections = append(sections,
			renderStatRow(timeRow), "", renderStatRow([]stat{playtime}))
	}

	if s.InPlay > 0 {
		sections = append(sections, "",
			st.muted.Render(fmt.Sprintf("%d puzzle(s) still in play", s.InPlay)))
	}

	// The rest are extras, dropped from the bottom up when the terminal cannot
	// afford them — the same bargain the board's colour legend makes. The
	// headline rows above never drop: they are what the screen is for.
	//
	// The order is the order they are given up in, reversed: the daily table
	// goes first because the daily screen shows the day's state anyway, then
	// the per-mode table, and the histogram last of the three.
	optional := []string{m.renderDistribution(), m.renderByMode(), m.renderDaily()}
	for _, extra := range m.affordable(sections, optional) {
		if extra != "" {
			sections = append(sections, "", extra)
		}
	}
	// JoinVertical(Left) squares the block itself (it pads every line to the
	// widest), so wrapping it in block only measured it again.
	return joinVerticalLeft(sections...)
}

// affordable returns the leading run of extras that fits under the terminal's
// budget, given what is already committed to.
func (m *profileScreen) affordable(committed, optional []string) []string {
	return affordableSections(committed, optional, bodyBudget(m.height))
}

type stat struct{ label, value string }

// statWidth is one label-over-value cell, in columns. The screen decides how
// many cells a row can hold from it.
const statWidth = 20

// renderStatRow lays out stats as label-over-value blocks. Every block is at
// least statWidth cells wide and squared to its own two lines, so the row is
// the concatenation of one label line and one value line — which is what
// JoinHorizontal(Top, …) would compute, without splitting and re-measuring the
// blocks to discover it.
func renderStatRow(stats []stat) string {
	labels := make([]string, len(stats))
	values := make([]string, len(stats))
	fast := true
	for i, s := range stats {
		a := st.muted.Render(s.label)
		b := st.statValue.Render(s.value)
		if lipgloss.Width(a) > statWidth || lipgloss.Width(b) > statWidth {
			fast = false
			break
		}
		labels[i], values[i] = padPair(a, b, statWidth)
	}
	if fast {
		return strings.Join(labels, "") + "\n" + strings.Join(values, "")
	}
	// A line wider than the cell cannot be padded by padPair: the old
	// Width(statWidth) box wraps it into more than one line. Fall back to that
	// path so an unusually long label or figure still lays out as it did.
	blocks := make([]string, len(stats))
	for i, s := range stats {
		blocks[i] = lipgloss.NewStyle().Width(statWidth).Render(
			lipgloss.JoinVertical(lipgloss.Left,
				st.muted.Render(s.label),
				st.statValue.Render(s.value),
			),
		)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
}

// padPair pads two lines to statWidth cells and to each other, the way a
// Width(statWidth) box around JoinVertical(Left, a, b) does: the block's width
// is the widest of the two and the fixed width, and the shorter line is padded
// to it.
func padPair(a, b string, minWidth int) (string, string) {
	wa, wb := lipgloss.Width(a), lipgloss.Width(b)
	w := max(minWidth, wa, wb)
	return a + strings.Repeat(" ", w-wa), b + strings.Repeat(" ", w-wb)
}

// renderDistribution draws the guess histogram: how often the player wins in
// each number of attempts.
func (m *profileScreen) renderDistribution() string {
	dist := m.summary.Distribution
	if len(dist) == 0 {
		return st.muted.Render("no solved puzzles yet")
	}

	attempts := make([]int, 0, len(dist))
	peak := 0
	for a, n := range dist {
		attempts = append(attempts, a)
		if n > peak {
			peak = n
		}
	}
	sort.Ints(attempts)

	var b strings.Builder
	b.WriteString(st.muted.Render("guess distribution"))
	b.WriteString("\n")
	// The ramp is the same for every bar — it spans the full width, and a short
	// bar simply stops early — so it is built once for the style set, and again
	// only if the terminal's colour depth changes. See styles.histRamp.
	for _, a := range attempts {
		n := dist[a]
		fmt.Fprintf(&b, "%s %s %s\n",
			st.muted.Render(fmt.Sprintf("%2d", a)),
			st.renderBar(n, peak),
			st.text.Render(fmt.Sprint(n)))
	}
	return strings.TrimRight(b.String(), "\n")
}

// fullBlock is the bar rune the partials below belong to, and eighths are those
// partials, narrowest first. They let a bar end part-way through a cell, which
// is what stops two counts a hair apart from drawing the same length.
//
// The comparison is against this rune rather than against the default theme's:
// what matters is that the theme is drawing the block these are fractions of.
const fullBlock = "█"

var eighths = [...]string{"▏", "▎", "▍", "▌", "▋", "▊", "▉"}

// histRamp is the gradient every bar of one histogram is drawn along: from the
// theme's bar colour dimmed, up to the colour itself. Shading within the theme's
// own bar colour rather than toward the accent is deliberate: the two are the
// same colour in the default theme, and a ramp that vanished depending on the
// palette would be worse than none.
//
// It is built once per style set and kept with the glyph already rendered in
// each colour. The profile is recomputed from the history on opening, but this
// is the part of drawing it that does not change between frames — or between
// openings with the same theme — and it used to be rebuilt, blended and
// rendered cell by cell on every one.
func (s *styles) histRamp() []color.Color {
	if s.hist.ready {
		return s.hist.ramp
	}
	full := s.bar.GetForeground()
	s.hist.ramp = blend(distributionWidth, dim(full, 0.45), full)
	cells := max(lipgloss.Width(s.glyph.Bar), 1)
	for i := range distributionWidth {
		s.hist.whole[i] = s.bar.Foreground(colorAt(s.hist.ramp, i*cells)).Render(s.glyph.Bar)
	}
	s.hist.ready = true
	return s.hist.ramp
}

// renderBar draws one histogram bar, shaded along its length from a dimmed bar
// colour up to the bar colour itself, so a long bar arrives brighter than a
// short one and the row reads as depth rather than as a block of paint.
//
// Sub-cell precision is only used when the theme kept the default bar glyph: a
// theme that chose its own rune means it, and half of somebody else's glyph is
// not a smaller version of it.
//
// A glyph wider than one cell is drawn fewer times, so the peak bar is
// distributionWidth cells whatever the theme chose, not that many glyphs.
func (s *styles) renderBar(n, peak int) string {
	if peak <= 0 {
		return ""
	}
	cells := max(lipgloss.Width(s.glyph.Bar), 1)
	whole := max(n*distributionWidth/(peak*cells), 1)
	part := ""
	if s.glyph.Bar == fullBlock {
		eighth := n * distributionWidth * 8 / peak
		whole = eighth / 8
		if rem := eighth % 8; rem > 0 {
			part = eighths[rem-1]
		}
		if whole == 0 && part == "" {
			part = eighths[0]
		}
	}

	ramp := s.histRamp()
	var b strings.Builder
	for i := range whole {
		if i < distributionWidth {
			b.WriteString(s.hist.whole[i])
			continue
		}
		// Only a peak that moved under the bar can ask for more than the ramp
		// has; render that cell the old way rather than invent a short bar.
		b.WriteString(s.bar.Foreground(colorAt(ramp, i*cells)).Render(s.glyph.Bar))
	}
	if part != "" {
		b.WriteString(s.bar.Foreground(colorAt(ramp, whole)).Render(part))
	}
	return b.String()
}

// renderByMode breaks the headline figures down per word length, so the modes
// can be compared.
func (m *profileScreen) renderByMode() string {
	var rows []string
	for _, n := range words.Lengths {
		mode, ok := m.summary.ByLength[n]
		if !ok || mode.Played == 0 {
			continue
		}
		rows = append(rows, fmt.Sprintf("%s  %s  %s  %s",
			st.text.Render(fmt.Sprintf("%d letters", n)),
			st.muted.Render(fmt.Sprintf("%-12s", fmt.Sprintf("%d played", mode.Played))),
			st.muted.Render(fmt.Sprintf("%-10s", formatPercent(mode.WinRate))),
			st.muted.Render(fmt.Sprintf("avg %s in %s",
				formatFloat(mode.AvgAttempts), formatDuration(mode.AvgTime))),
		))
	}
	if len(rows) == 0 {
		return ""
	}
	return st.muted.Render("by mode") + "\n" + strings.Join(rows, "\n")
}

// renderDaily is the by-mode table for the daily puzzles, whose streak is the
// figure the section exists for: it counts consecutive days rather than
// consecutive wins, so it is not the streak above and must not be read as it.
// The columns line up with renderByMode's on purpose.
func (m *profileScreen) renderDaily() string {
	var rows []string
	for _, n := range words.Lengths {
		mode, ok := m.summary.Daily[n]
		if !ok || mode.Played == 0 {
			continue
		}
		rows = append(rows, fmt.Sprintf("%s  %s  %s  %s",
			st.text.Render(fmt.Sprintf("%d letters", n)),
			st.muted.Render(fmt.Sprintf("%-12s", fmt.Sprintf("%d played", mode.Played))),
			st.muted.Render(fmt.Sprintf("%-10s", formatPercent(mode.WinRate))),
			st.muted.Render(fmt.Sprintf("streak %d (max %d)",
				mode.CurrentStreak, mode.MaxStreak)),
		))
	}
	if len(rows) == 0 {
		return ""
	}
	return st.muted.Render("daily") + "\n" + strings.Join(rows, "\n")
}

func (m *profileScreen) help(h *hitMap) string {
	return renderHelp(h,
		helpItem{keys: "c", label: "calendar", act: action{kind: actOpenCalendar}},
		helpItem{keys: "t", label: "trends", act: action{kind: actOpenTrends}},
		helpItem{keys: "esc", label: "menu", act: action{kind: actBack}},
	)
}
