package caldav

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/develonrails/carbonate/internal/calendar"
)

// Several lists of reminders in one Proton calendar.
//
// Proton does not let carbonate delete a calendar, and has only so many of
// them, so a list is not one. Its reminders carry its name in front of their
// title, "[Groceries] Milk", and those without such a tag are in the main
// list. What else a client wants a list to have is kept in a file here: its
// address, name and colour. Losing it loses no reminder. All of them are then
// in the main list, with the tag as part of the title.

// list is one list. The main one has no tag.
type list struct {
	Segment string
	Name    string
	Color   string `json:",omitempty"`

	// Tag is what its reminders carry, and Was what they did before the list
	// was renamed. They get the new one when they are next saved.
	Tag string
	Was []string `json:",omitempty"`
}

func (l list) carries(tag string) bool {
	return slices.ContainsFunc(append([]string{l.Tag}, l.Was...), func(t string) bool { return t != "" && strings.EqualFold(t, tag) })
}

// lists are all of them, and the calendar they are kept in.
type lists struct {
	mu   sync.Mutex
	name string
	file string

	// main is the address of the main list, which is that of the calendar.
	main string

	kept struct {
		// Calendar is the one found by the name For. It is held on to when
		// the calendar is renamed, and dropped when another name is set.
		For      string
		Calendar string

		Main  list
		Lists []list
	}

	// writes is held while a reminder is saved or deleted. A client moves one
	// by doing both, and each has to see what the other did.
	writes sync.Mutex
}

// Reminders serves the calendar with the given name as lists of reminders
// instead. How a reminder is kept in an event is in
// internal/calendar/reminder.go. The lists are remembered in file.
//
// A client takes a calendar for a list when it says it holds to-dos, so that
// is all it is told. An empty name leaves every calendar a calendar.
func (b *Backend) Reminders(name, file string) error {
	l := &lists{name: strings.TrimSpace(name), file: file}
	b.lists = l

	if l.name == "" || file == "" {
		return nil
	}

	if err := loadJSON(file, &l.kept); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading the lists of reminders: %w", err)
	}

	return nil
}

// storage returns the ID of the calendar reminders are kept in, if there is
// one among those given.
func (l *lists) storage(calendars []calendar.Calendar) string {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.name == "" {
		return ""
	}

	if strings.EqualFold(l.kept.For, l.name) && slices.ContainsFunc(calendars, func(c calendar.Calendar) bool { return c.ID == l.kept.Calendar }) {
		return l.kept.Calendar
	}

	for _, c := range calendars {
		if strings.EqualFold(strings.TrimSpace(c.Name), l.name) {
			l.kept.For, l.kept.Calendar = l.name, c.ID

			// Found again by its name next time if this fails.
			_ = l.save()

			return c.ID
		}
	}

	return ""
}

// in returns the lists kept in a calendar, the main one first.
func (l *lists) in(c calendar.Calendar, segment string) []list {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.main = segment

	main := l.kept.Main
	main.Segment = segment

	if main.Name == "" {
		main.Name = c.Name
	}

	if main.Color == "" {
		main.Color = c.Color
	}

	return append([]list{main}, l.kept.Lists...)
}

// at returns the list at an address.
func (l *lists) at(segment string) (list, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if segment == "" {
		return list{}, false
	}

	if segment == l.main {
		return list{Segment: segment}, true
	}

	if i := l.index(segment); i >= 0 {
		return l.kept.Lists[i], true
	}

	return list{}, false
}

func (l *lists) index(segment string) int {
	return slices.IndexFunc(l.kept.Lists, func(one list) bool { return one.Segment == segment })
}

// has reports whether a tag names a list. Only then is it one: other text in
// brackets belongs to the title.
func (l *lists) has(tag string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.ContainsFunc(l.kept.Lists, func(one list) bool { return one.carries(tag) })
}

func (l *lists) add(segment, name, color string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.kept.Lists = append(l.kept.Lists, list{Segment: segment, Name: name, Color: color, Tag: l.free(name, "")})

	return l.save()
}

func (l *lists) change(segment string, name, color *string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	one := &l.kept.Main
	if i := l.index(segment); i >= 0 {
		one = &l.kept.Lists[i]
	}

	if color != nil {
		one.Color = *color
	}

	if name != nil {
		one.Name = *name

		if one != &l.kept.Main {
			tag := l.free(*name, segment)

			one.Was = slices.DeleteFunc(append(one.Was, one.Tag), func(was string) bool { return strings.EqualFold(was, tag) })
			one.Tag = tag
		}
	}

	return l.save()
}

func (l *lists) remove(segment string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if i := l.index(segment); i >= 0 {
		l.kept.Lists = slices.Delete(l.kept.Lists, i, i+1)
	}

	return l.save()
}

// free turns the name of a list into a tag that no other list has or had. Two
// lists may well have the same name, but a reminder has to be in one of them.
func (l *lists) free(name, segment string) string {
	name = strings.Join(strings.Fields(strings.NewReplacer("[", "(", "]", ")").Replace(name)), " ")

	if runes := []rune(name); len(runes) > 60 {
		name = strings.TrimSpace(string(runes[:60]))
	}

	// These mean something else in front of a title.
	if strings.Trim(name, "!") == "" || strings.EqualFold(name, "x") {
		name = strings.TrimSpace("List " + name)
	}

	for n, tag := 2, name; ; n++ {
		if !slices.ContainsFunc(l.kept.Lists, func(one list) bool { return one.Segment != segment && one.carries(tag) }) {
			return tag
		}

		tag = name + " " + strconv.Itoa(n)
	}
}

func (l *lists) save() error {
	if l.file == "" {
		return nil
	}

	return saveJSON(l.file, l.kept)
}

func (b *Backend) isList(segment string) bool {
	_, ok := b.lists.at(segment)

	return ok
}

// belongs reports whether events sharing a UID are in what is served at an
// address. A calendar has all of its own, a list those with its tag.
func (b *Backend) belongs(segment string, events []calendar.Event) bool {
	one, ok := b.lists.at(segment)
	if !ok {
		return true
	}

	tag := calendar.ReminderList(events, b.lists.has)
	if tag == "" {
		return one.Tag == ""
	}

	return one.carries(tag)
}

// only leaves out the events that are not in what is served at an address.
func (b *Backend) only(segment string, events []calendar.Event) []calendar.Event {
	if !b.isList(segment) {
		return events
	}

	var out []calendar.Event

	order, groups := byUID(events)
	for _, uid := range order {
		if b.belongs(segment, groups[uid]) {
			out = append(out, groups[uid]...)
		}
	}

	return out
}

// createList makes a list at an address nothing lives at. The caller holds
// b.creating, and has listed the calendars.
func (b *Backend) createList(segment, name, color string) error {
	b.lists.mu.Lock()
	main := b.lists.main
	b.lists.mu.Unlock()

	b.mu.RLock()
	id := b.tokens[main]
	b.mu.RUnlock()

	if id == "" {
		return refuse(http.StatusForbidden, "there is no calendar named %q to keep reminders in", b.lists.name)
	}

	if err := b.lists.add(segment, name, color); err != nil {
		return fmt.Errorf("remembering the list: %w", err)
	}

	b.mu.Lock()
	b.tokens[segment], b.colors[segment] = id, color
	b.mu.Unlock()

	return nil
}

// serveDeleteList deletes a list with everything in it, reporting whether the
// request was for one.
func (b *Backend) serveDeleteList(w http.ResponseWriter, r *http.Request) bool {
	if !isCalendarPath(r.URL.Path) {
		return false
	}

	id, err := b.calendarID(r.Context(), r.URL.Path)
	if err != nil {
		return false
	}

	segment := calendarSegment(r.URL.Path)

	one, ok := b.lists.at(segment)
	if !ok {
		return false
	}

	if one.Tag == "" {
		http.Error(w, "the main list of reminders is the calendar itself, which can only be deleted in Proton", http.StatusForbidden)

		return true
	}

	b.lists.writes.Lock()
	defer b.lists.writes.Unlock()

	// Seen through even if the client stops waiting. The list goes last: when
	// something fails, what is left is still in it and can be deleted again.
	ctx := context.WithoutCancel(r.Context())

	events, err := b.events(ctx, id)
	if err == nil {
		order, _ := byUID(b.only(segment, events))
		for _, uid := range order {
			if err = b.delete(ctx, id, uid); err != nil {
				break
			}
		}
	}

	if err == nil {
		err = b.lists.remove(segment)
	}

	if err != nil {
		http.Error(w, "deleting the list: "+err.Error(), http.StatusBadGateway)

		return true
	}

	b.mu.Lock()
	delete(b.tokens, segment)
	delete(b.colors, segment)
	b.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)

	return true
}

// serveMove moves a reminder to another list, reporting whether it did.
func (b *Backend) serveMove(w http.ResponseWriter, r *http.Request) bool {
	from, to := calendarSegment(r.URL.Path), ""

	target, err := r.URL.Parse(r.Header.Get("Destination"))
	if err == nil {
		to = calendarSegment(target.Path)
	}

	if !b.isList(from) || !b.isList(to) || isCalendarPath(r.URL.Path) || isCalendarPath(target.Path) {
		return false
	}

	obj, err := b.GetCalendarObject(r.Context(), r.URL.Path, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)

		return true
	}

	if _, err := b.PutCalendarObject(r.Context(), target.Path, obj.Data, nil); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)

		return true
	}

	b.mu.Lock()
	delete(b.names, path.Clean(r.URL.Path))
	b.mu.Unlock()

	w.WriteHeader(http.StatusCreated)

	return true
}
