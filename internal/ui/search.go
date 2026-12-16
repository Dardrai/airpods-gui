package ui

import (
	"image/color"
	"slices"
	"strings"
	"time"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Dardrai/airpods-gui/internal/i18n"
)

const (
	searchWidth  float32 = 460
	searchHeight float32 = 520
	// searchLimit is how many results are listed; more words narrow them down.
	searchLimit = 30
	// searchMarkTime is how long the row that was found stays marked.
	searchMarkTime = 1800 * time.Millisecond
	// searchMargin is the room left above the row that was found.
	searchMargin float32 = 60
	// searchPage is how many results Page Up and Page Down move by.
	searchPage = 8
)

// searchEntry is one place on the page or in the ... panel.
type searchEntry struct {
	title string
	// where names the sections around it, words is all that is searched, in lower case.
	where, words string
	// path holds every object from the root down to the row itself.
	path []fyne.CanvasObject
	// folds are the sections to open on the way.
	folds  []*section
	inMenu bool
	// locked is set for what only the experimental switch puts on the page.
	locked bool
}

// searchIndex collects what the window offers right now, in the current language. It is built
// from the page itself, so a new row is found without being listed anywhere.
type searchIndex struct {
	w       *Window
	entries []searchEntry
	rows    map[fyne.CanvasObject]*settingRow
	gated   map[fyne.CanvasObject]bool
}

func (w *Window) searchEntries() []searchEntry {
	index := &searchIndex{w: w, rows: map[fyne.CanvasObject]*settingRow{}, gated: map[fyne.CanvasObject]bool{}}
	for _, row := range w.settings.rows {
		index.rows[row.body] = row
	}
	if !w.Experimental() && w.state.Present {
		index.gated[w.settings.experiments] = true
		for _, entry := range w.sections {
			if entry != w.healthRow {
				index.gated[entry.object] = true
			}
		}
	}
	index.walk(w.page, searchEntry{})
	index.walk(w.menu.content, searchEntry{where: i18n.T("search.menu"), inMenu: true})
	return index.entries
}

func (x *searchIndex) add(at searchEntry, title string, words ...string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	at.title = title
	at.words = strings.ToLower(strings.Join(append([]string{title, at.where}, words...), " "))
	for _, entry := range x.entries {
		if entry.title == at.title && entry.where == at.where {
			return
		}
	}
	x.entries = append(x.entries, at)
}

func under(where, title string) string {
	if where == "" {
		return title
	}
	return where + " · " + title
}

// walk adds what is in object, and returns the caption it found, which names what follows it.
func (x *searchIndex) walk(object fyne.CanvasObject, at searchEntry) (caption string) {
	if !object.Visible() {
		if !x.gated[object] {
			return ""
		}
		at.locked = true
	}
	at.path = append(slices.Clone(at.path), object)
	if row, ok := x.rows[object]; ok {
		words := []string{strings.ReplaceAll(row.setting.Name, "-", " ")}
		if row.help != nil {
			words = append(words, row.help.Text)
		}
		for _, value := range row.setting.Values {
			words = append(words, wordLabel(value.Word))
		}
		words = append(words, choiceWords(row.control)...)
		x.add(at, row.label.Text, words...)
		return ""
	}
	switch item := object.(type) {
	case *fyne.Container:
		if _, isValue := item.Layout.(valueLayout); isValue {
			if label, ok := item.Objects[0].(*widget.Label); ok {
				x.add(at, label.Text)
			}
			return ""
		}
		content := 0
		for _, child := range item.Objects {
			inside := at
			if caption != "" {
				inside.where = under(at.where, caption)
			}
			if found := x.walk(child, inside); found != "" {
				caption = found
			}
		}
		// A caption inside its own padding names what follows; one that had its card with it
		// is used up.
		for _, child := range item.Objects {
			if _, space := child.(*canvas.Rectangle); !space {
				content++
			}
		}
		if content > 1 {
			return ""
		}
		return caption
	case *text:
		if item.Bold && (item.TextSize == 12 || item.TextSize == 13 || item.TextSize == healthHeading || item.TextSize == healthTitle) {
			return item.Text // Not a result itself: what it names is found by it.
		}
	case *section:
		at.folds = append(slices.Clone(at.folds), item)
		x.add(at, item.Title.Text, item.Subtitle.Text)
		at.where = under(at.where, item.Title.Text)
		// The body is looked at directly, since a closed section hides what holds it.
		at.path = append(at.path, item.shell, item.content, item.well)
		x.walk(item.body, at)
	case *surface:
		x.walk(item.content, at)
	case *stack:
		x.walk(item.Container, at)
	case *optionRow:
		x.add(at, item.Title.Text, append(choiceWords(item.Control), item.Hint.Text)...)
	case *sliderRow:
		x.add(at, item.Title.Text, item.Hint.Text)
	case *menuItem:
		x.add(at, item.Label)
	case *widget.Button:
		x.add(at, item.Text)
	}
	return ""
}

// choiceWords are the options of the dropdowns in a row's control.
func choiceWords(control fyne.CanvasObject) (words []string) {
	switch item := control.(type) {
	case *widget.Select:
		words = item.Options
	case *container.ThemeOverride:
		return choiceWords(item.Content)
	case *fyne.Container:
		for _, child := range item.Objects {
			words = append(words, choiceWords(child)...)
		}
	}
	return words
}

// startsWord reports whether a word in words begins with part.
func startsWord(words, part string) bool {
	return slices.ContainsFunc(strings.FieldsFunc(words, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }),
		func(word string) bool { return strings.HasPrefix(word, part) })
}

// findEntries returns the entries that hold every word of the query, titles first.
func findEntries(entries []searchEntry, query string) []searchEntry {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	rank := func(entry searchEntry) int {
		title := strings.ToLower(entry.title)
		switch {
		case strings.HasPrefix(title, query):
			return 0
		case strings.Contains(title, query):
			return 1
		}
		return 2
	}
	matching := func(has func(words, word string) bool) (found []searchEntry) {
		for _, entry := range entries {
			if !slices.ContainsFunc(strings.Fields(query), func(word string) bool { return !has(entry.words, word) }) {
				found = append(found, entry)
			}
		}
		return found
	}
	found := matching(startsWord)
	if len(found) == 0 {
		found = matching(strings.Contains) // The middle of a word, as in German compounds.
	}
	slices.SortStableFunc(found, func(a, b searchEntry) int { return rank(a) - rank(b) })
	return found[:min(len(found), searchLimit)]
}

// searchField is the query, with Escape to leave and the arrows to pick a result.
type searchField struct {
	widget.Entry
	escape func()
	move   func(by int, wrap bool)
}

// TypedKey closes the search on Escape and moves through the results, so the query keeps the
// focus all along.
func (f *searchField) TypedKey(key *fyne.KeyEvent) {
	switch key.Name {
	case fyne.KeyEscape:
		f.escape()
	case fyne.KeyUp:
		f.move(-1, true)
	case fyne.KeyDown:
		f.move(1, true)
	case fyne.KeyPageUp:
		f.move(-searchPage, false)
	case fyne.KeyPageDown:
		f.move(searchPage, false)
	default:
		f.Entry.TypedKey(key)
	}
}

// searchPanel finds settings by name and goes to them.
type searchPanel struct {
	w       *Window
	field   *searchField
	results *fyne.Container
	scroll  *container.Scroll
	pop     *widget.PopUp
	entries []searchEntry
	found   []searchEntry
	// chosen is the result Enter goes to, backs are what shows it, one per result.
	chosen int
	backs  []*canvas.Rectangle
	// mark lies over the page and shows which row was found.
	mark      *canvas.Rectangle
	markLayer *fyne.Container
	marks     int
}

func newSearchPanel(w *Window) *searchPanel {
	p := &searchPanel{w: w, field: &searchField{}}
	p.field.ExtendBaseWidget(p.field)
	p.field.escape = p.close
	p.field.move = p.move
	p.field.OnChanged = func(string) { p.update() }
	p.field.OnSubmitted = func(string) {
		if len(p.found) > 0 {
			p.goTo(p.found[p.chosen])
		}
	}
	w.bind(func() { p.field.SetPlaceHolder(i18n.T("search.placeholder")) })
	p.results = container.New(tightLayout{})
	p.scroll = container.NewVScroll(p.results)
	p.pop = widget.NewPopUp(sheetInset(container.NewBorder(container.NewVBox(p.field, gap(8)), nil, nil, nil, p.scroll)), w.win.Canvas())
	p.pop.Hide()
	p.mark = canvas.NewRectangle(nil)
	p.mark.Hide()
	p.markLayer = container.NewWithoutLayout(p.mark)
	w.win.Canvas().AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyF, Modifier: fyne.KeyModifierShortcutDefault}, func(fyne.Shortcut) { p.open() })
	return p
}

func (p *searchPanel) open() {
	p.w.menu.close()
	p.entries = p.w.searchEntries()
	p.field.SetText("")
	p.update()
	size := p.w.win.Canvas().Size()
	width := min(searchWidth, size.Width-2*overflowMargin)
	p.pop.Resize(fyne.NewSize(width, min(searchHeight, size.Height-2*overflowMargin)))
	p.pop.ShowAtPosition(fyne.NewPos((size.Width-width)/2, overflowMargin))
	p.w.win.Canvas().Focus(p.field)
}

func (p *searchPanel) close() { p.pop.Hide() }

func (p *searchPanel) update() {
	p.found = findEntries(p.entries, p.field.Text)
	p.results.Objects, p.backs, p.chosen = nil, nil, 0
	if len(p.found) == 0 {
		hint := i18n.T("search.hint")
		if strings.TrimSpace(p.field.Text) != "" {
			hint = i18n.T("search.none")
		}
		p.results.Add(tight(smallLabel(hint)))
	}
	for _, entry := range p.found {
		where := entry.where
		if entry.locked {
			where = under(i18n.T("search.locked"), where)
		}
		lines := container.New(tightLayout{gap: 2}, newText(entry.title, textBody, false, theme.ColorNameForeground, fyne.TextAlignLeading))
		if where != "" && !strings.EqualFold(where, entry.title) {
			lines.Add(newText(where, textStatus, false, colorSecondary, fyne.TextAlignLeading))
		}
		back := canvas.NewRectangle(color.Transparent)
		back.CornerRadius = 8
		p.backs = append(p.backs, back)
		row := container.NewStack(back, container.New(insetLayout{left: 8, top: 7, right: 8, bottom: 7}, lines))
		p.results.Add(newTappable(row, func() { p.goTo(entry) }))
	}
	p.choose(0)
	p.results.Refresh()
	p.scroll.Refresh()
	p.scroll.ScrollToTop()
}

// choose makes a result the one Enter goes to.
func (p *searchPanel) choose(index int) {
	if len(p.backs) == 0 {
		return
	}
	p.backs[p.chosen].FillColor = color.Transparent
	p.backs[p.chosen].Refresh()
	p.chosen = index
	p.backs[index].FillColor = look(colorThumb)
	p.backs[index].Refresh()
}

// move goes up or down the results and keeps the chosen one in view. A single step wraps
// around at the ends, a page stops there.
func (p *searchPanel) move(by int, wrap bool) {
	count := len(p.found)
	if count == 0 {
		return
	}
	next := p.chosen + by
	if wrap {
		next = (next + count) % count
	}
	p.choose(max(0, min(next, count-1)))
	row := p.results.Objects[p.chosen]
	top, bottom := row.Position().Y, row.Position().Y+row.Size().Height
	switch {
	case top < p.scroll.Offset.Y:
		p.scroll.ScrollToOffset(fyne.NewPos(0, top))
	case bottom > p.scroll.Offset.Y+p.scroll.Size().Height:
		p.scroll.ScrollToOffset(fyne.NewPos(0, bottom-p.scroll.Size().Height))
	}
}

// goTo opens what hides the entry and scrolls to it. For a row that the experimental switch
// hides, that is the switch: turning it on stays the user's choice.
func (p *searchPanel) goTo(entry searchEntry) {
	p.close()
	if entry.locked {
		title := i18n.T("app.experimental")
		for _, other := range p.entries {
			if other.inMenu && other.title == title {
				p.goTo(other)
				return
			}
		}
		p.w.menu.open()
		return
	}
	for _, fold := range entry.folds {
		if !fold.Open() {
			fold.Toggle()
		}
	}
	scroll := p.w.scroll
	if entry.inMenu {
		p.w.menu.open()
		scroll = p.w.menu.scroll
	} else {
		p.w.relayout()
	}
	var top float32
	for _, object := range entry.path {
		top += object.Position().Y
	}
	scroll.ScrollToOffset(fyne.NewPos(0, max(0, top-searchMargin)))
	if !entry.inMenu {
		p.show(entry, top-scroll.Offset.Y)
	}
}

// markReach is how far the card around a row goes on above and below it, where that is no more
// than padding, and -1 where something else of the card is there.
func markReach(path []fyne.CanvasObject) (above, below float32) {
	row := path[len(path)-1]
	for i := len(path) - 1; i >= 0; i-- {
		if card, ok := path[i].(*surface); ok && card.fill == colorCard {
			below = card.Size().Height - above - row.Size().Height
			break
		}
		if i == 0 {
			return 0, 0 // Not in a card: the row is one itself.
		}
		above += path[i].Position().Y
	}
	const padding = 8.5
	if above > padding {
		above = -1
	}
	if below > padding {
		below = -1
	}
	return max(above, -1), max(below, -1)
}

// show marks the row for a moment.
func (p *searchPanel) show(entry searchEntry, top float32) {
	row := entry.path[len(entry.path)-1]
	p.marks++
	mine := p.marks
	p.mark.FillColor = fade(look(theme.ColorNameForeground), 0.14)
	width := min(pageMaxWidth, p.markLayer.Size().Width-2*pageMargin)
	above, below := markReach(entry.path)
	// Where the mark ends with the card it takes the card's corners, elsewhere it is a band.
	corner := func(reach float32) float32 {
		if reach < 0 {
			return 0
		}
		return cardRadius
	}
	p.mark.TopLeftCornerRadius, p.mark.TopRightCornerRadius = corner(above), corner(above)
	p.mark.BottomLeftCornerRadius, p.mark.BottomRightCornerRadius = corner(below), corner(below)
	p.mark.Resize(fyne.NewSize(width, row.Size().Height+max(0, above)+max(0, below)))
	p.mark.Move(fyne.NewPos((p.markLayer.Size().Width-width)/2, top-max(0, above)))
	p.mark.Show()
	p.mark.Refresh()
	p.w.scroll.OnScrolled = func(fyne.Position) { p.mark.Hide() }
	time.AfterFunc(searchMarkTime, func() {
		p.w.do(func() {
			if mine == p.marks && !p.w.closed {
				p.mark.Hide()
			}
		})
	})
}
