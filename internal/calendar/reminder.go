package calendar

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
)

// Reminders kept as events.
//
// Proton has no tasks, so one calendar can be set aside for them. A client is
// served its events as to-dos, and what it saves becomes an event again:
//
//	[ ] [!!] [Shop] Buy milk     the title: open or [x] done, a priority, a list
//
//	Oat, not cow                 the description: the notes
//
//	---                          and what an event has no place for
//	- Due: none (added 2026-12-26)
//	- Alert: 15 minutes before
//	- Done: 2026-12-26 14:05 UTC
//	- Link: https://example.com
//
// It is all text someone can read and change in Proton's own apps: putting an x
// in the box there ticks the reminder off. What is usual is left out, so most
// reminders have no list at all.

// reminderLength is how long the event of a reminder with a time takes.
const reminderLength = 15 * time.Minute

// ErrNoReminder refuses something other than a to-do in the reminders calendar.
var ErrNoReminder = errors.New("this calendar holds reminders only")

// notTodo are the properties of an event that a to-do has other ones for, or
// that make no sense in one.
var notTodo = []string{"SUMMARY", "DESCRIPTION", "DTSTART", "DTEND", "DURATION", "STATUS", "TRANSP", "COLOR", "ORGANIZER", "ATTENDEE"}

// notEvent are the same the other way around. Nobody is ever invited to a
// reminder, so a guest list goes no further than this.
var notEvent = []string{"SUMMARY", "DESCRIPTION", "DTSTART", "DTEND", "DURATION", "DUE", "STATUS", "COMPLETED", "PERCENT-COMPLETE", "PRIORITY", "URL", "ORGANIZER", "ATTENDEE"}

// ToReminders turns a calendar object holding an event into one holding a
// to-do. Of a series only the series itself is kept: clients have no notion of
// a to-do of which one occurrence differs.
//
// known tells whether something in brackets before the title names a list,
// which then is not part of the title.
func ToReminders(cal *ical.Calendar, known func(string) bool) *ical.Calendar {
	out := ical.NewCalendar()
	out.Props = cal.Props

	var kept *ical.Component

	for _, child := range cal.Children {
		switch {
		case child.Name == ical.CompTimezone:
			out.Children = append(out.Children, child)
		case child.Name == ical.CompEvent && (kept == nil || child.Props.Get("RECURRENCE-ID") == nil):
			kept = child
		}
	}

	if kept != nil {
		out.Children = append(out.Children, toTodo(&ical.Event{Component: kept}, known))
	}

	return out
}

// FromReminders turns a calendar object holding to-dos into one holding events,
// in the list of the given name. The main list has none.
func FromReminders(cal *ical.Calendar, list string) (*ical.Calendar, error) {
	out := ical.NewCalendar()
	out.Props = cal.Props

	found := false

	for _, child := range cal.Children {
		switch child.Name {
		case ical.CompTimezone:
			out.Children = append(out.Children, child)
		case ical.CompToDo:
			found = true

			event, err := fromTodo(child, list)
			if err != nil {
				return nil, err
			}

			out.Children = append(out.Children, event)
		default:
			return nil, ErrNoReminder
		}
	}

	if !found {
		return nil, ErrNoReminder
	}

	return out, nil
}

// ReminderList returns the name of the list that events sharing a UID are in,
// which is empty for the main one.
func ReminderList(events []Event, known func(string) bool) string {
	title := ""

	for _, e := range events {
		if title != "" && e.RecurrenceID != 0 {
			continue
		}

		for _, line := range e.Properties {
			if name(line) == "SUMMARY" {
				_, title, _ = strings.Cut(line, ":")
			}
		}
	}

	return readTitle(strings.TrimSpace(unescaped.Replace(title)), known).list
}

func toTodo(event *ical.Event, known func(string) bool) *ical.Component {
	todo := ical.NewComponent(ical.CompToDo)
	todo.Props = without(event.Props, notTodo)

	head := readTitle(textOf(event, "SUMMARY"), known)
	notes, extra := readNotes(textOf(event, "DESCRIPTION"))

	todo.Props.SetText("SUMMARY", head.title)

	if notes != "" {
		todo.Props.SetText("DESCRIPTION", notes)
	}

	if head.priority > 0 {
		todo.Props.Set(&ical.Prop{Name: "PRIORITY", Value: strconv.Itoa(head.priority)})
	}

	if extra.link != "" {
		todo.Props.Set(&ical.Prop{Name: "URL", Value: extra.link})
	}

	todo.Props.Set(&ical.Prop{Name: "STATUS", Value: "NEEDS-ACTION"})

	if head.done {
		when := extra.done
		for _, name := range []string{"LAST-MODIFIED", "DTSTAMP"} {
			if prop := event.Props.Get(name); prop != nil && when.IsZero() {
				when, _ = absoluteTime(prop)
			}
		}

		todo.Props.Set(&ical.Prop{Name: "STATUS", Value: "COMPLETED"})
		todo.Props.Set(&ical.Prop{Name: "PERCENT-COMPLETE", Value: "100"})
		todo.Props.Set(&ical.Prop{Name: "COMPLETED", Value: utc(when)})
	}

	start := event.Props.Get("DTSTART")

	// Moving the event to another day in Proton is how a reminder without a
	// date is given one there.
	if start != nil && !(isDate(start) && extra.undated && start.Value == extra.added.Format(dateOnly)) {
		todo.Props.Set(&ical.Prop{Name: "DUE", Value: start.Value, Params: start.Params})

		// A rule counts from here.
		if todo.Props.Get("RRULE") != nil {
			todo.Props.Set(&ical.Prop{Name: "DTSTART", Value: start.Value, Params: start.Params})
		}

		if from, ok := absoluteTime(start); ok && !isDate(start) {
			for _, before := range extra.before {
				extra.at = append(extra.at, from.Add(-before))
			}

			// Without a word on it, a reminder with a time reminds at that time.
			if !extra.silent && len(extra.at) == 0 {
				extra.at = append(extra.at, from)
			}
		}
	}

	for _, at := range extra.at {
		alarm := ical.NewComponent(ical.CompAlarm)
		alarm.Props.SetText("ACTION", "DISPLAY")
		alarm.Props.SetText("DESCRIPTION", "Reminder")
		alarm.Props.Set(&ical.Prop{Name: "TRIGGER", Value: utc(at), Params: ical.Params{"VALUE": {"DATE-TIME"}}})

		todo.Children = append(todo.Children, alarm)
	}

	return todo
}

func fromTodo(todo *ical.Component, list string) (*ical.Component, error) {
	event := ical.NewEvent()
	event.Props = without(todo.Props, notEvent)

	source := &ical.Event{Component: todo}

	var extra extras

	start := todo.Props.Get("DUE")
	if start == nil {
		start = todo.Props.Get("DTSTART")
	}

	// An event has to be somewhere. The day it was added does not move, which
	// anything counted from now would do on every save.
	if start == nil {
		extra.undated, extra.added = true, time.Now().UTC()

		if prop := todo.Props.Get("CREATED"); prop != nil {
			if when, ok := absoluteTime(prop); ok {
				extra.added = when.UTC()
			}
		}

		start = &ical.Prop{Value: extra.added.Format(dateOnly), Params: ical.Params{"VALUE": {"DATE"}}}
	}

	end, err := endOf(start)
	if err != nil {
		return nil, err
	}

	event.Props.Set(&ical.Prop{Name: "DTSTART", Value: start.Value, Params: start.Params})
	event.Props.Set(&ical.Prop{Name: "DTEND", Value: end, Params: start.Params})

	// Reminders do not make anyone busy.
	event.Props.Set(&ical.Prop{Name: "TRANSP", Value: "TRANSPARENT"})

	head := titled{list: list, title: textOf(source, "SUMMARY")}

	if prop := todo.Props.Get("STATUS"); prop != nil {
		head.done = strings.EqualFold(strings.TrimSpace(prop.Value), "COMPLETED")
	}

	if prop := todo.Props.Get("COMPLETED"); prop != nil {
		head.done = true
		extra.done, _ = absoluteTime(prop)
	}

	if prop := todo.Props.Get("URL"); prop != nil {
		extra.link = strings.TrimSpace(prop.Value)
	}

	if prop := todo.Props.Get("PRIORITY"); prop != nil {
		head.priority, _ = strconv.Atoi(strings.TrimSpace(prop.Value))
	}

	extra.alarms(todo, start)

	event.Props.SetText("SUMMARY", writeTitle(head))

	if text := writeNotes(textOf(source, "DESCRIPTION"), extra); text != "" {
		event.Props.SetText("DESCRIPTION", text)
	}

	return event.Component, nil
}

const dateOnly = "20060102"

func isDate(prop *ical.Prop) bool { return len(prop.Value) == len(dateOnly) }

// endOf is when the event of a reminder ends, written the way its start is.
func endOf(start *ical.Prop) (string, error) {
	layout, length := "20060102T150405", reminderLength
	if isDate(start) {
		layout, length = dateOnly, 24*time.Hour
	}

	value, zulu := strings.CutSuffix(start.Value, "Z")

	when, err := time.Parse(layout, value)
	if err != nil {
		return "", fmt.Errorf("the reminder is due at %q, which is no time: %w", start.Value, err)
	}

	end := when.Add(length).Format(layout)
	if zulu {
		end += "Z"
	}

	return end, nil
}

func without(props ical.Props, names []string) ical.Props {
	out := maps.Clone(props)
	for _, name := range names {
		delete(out, name)
	}

	return out
}

// titled is a title with what stands in brackets before it.
type titled struct {
	done     bool
	priority int
	list     string
	title    string
}

var tag = regexp.MustCompile(`^\[([^\[\]]*)\]\s*`)

// readTitle takes the tags off a title. Each kind counts once, and anything
// else in brackets begins the title.
func readTitle(text string, known func(string) bool) titled {
	out := titled{title: text}
	box := false

	for {
		match := tag.FindStringSubmatch(out.title)
		if match == nil {
			return out
		}

		switch inside := strings.TrimSpace(match[1]); {
		case !box && (inside == "" || strings.EqualFold(inside, "x")):
			box, out.done = true, inside != ""
		case out.priority == 0 && (inside == "!" || inside == "!!" || inside == "!!!"):
			out.priority = []int{9, 5, 1}[len(inside)-1]
		case out.list == "" && known != nil && known(inside):
			out.list = inside
		default:
			return out
		}

		out.title = out.title[len(match[0]):]
	}
}

func writeTitle(t titled) string {
	out := "[ ]"
	if t.done {
		out = "[x]"
	}

	switch {
	case t.priority >= 6:
		out += " [!]"
	case t.priority == 5:
		out += " [!!]"
	case t.priority >= 1:
		out += " [!!!]"
	}

	if t.list != "" {
		out += " [" + t.list + "]"
	}

	return strings.TrimSpace(out + " " + t.title)
}

// extras are what a reminder has and an event has no place for.
type extras struct {
	undated bool
	added   time.Time
	done    time.Time
	link    string

	// silent is a reminder with a time that does not alert. Otherwise it does
	// so ahead of its time by each of before, and at each of at.
	silent bool
	before []time.Duration
	at     []time.Time
}

// alarms reads when a to-do alerts.
func (e *extras) alarms(todo *ical.Component, start *ical.Prop) {
	from, ok := absoluteTime(start)
	timed := ok && !isDate(start) && !e.undated

	// alarmsOf turns every trigger into an offset from the start, which is
	// what it is for a reminder with a time.
	source := ical.NewEvent()
	source.Props.Set(&ical.Prop{Name: "DTSTART", Value: start.Value, Params: start.Params})
	source.Children = todo.Children

	for _, alarm := range alarmsOf(source) {
		offset, err := (&ical.Prop{Name: "TRIGGER", Value: alarm.Trigger, Params: ical.Params{}}).Duration()
		if err != nil || !ok {
			continue
		}

		if timed {
			e.before = append(e.before, -offset)
		} else {
			e.at = append(e.at, from.Add(offset))
		}
	}

	slices.Sort(e.before)
	e.before = slices.Compact(e.before)
	e.silent = timed && len(e.before) == 0
}

const (
	dayText    = "2006-01-02"
	momentText = "2006-01-02 15:04 MST"
)

var (
	extraLine  = regexp.MustCompile(`^[-*] (Due|Alert|Done|Link): (.+)$`)
	undatedAs  = regexp.MustCompile(`^none \(added (\d{4}-\d{2}-\d{2})\)$`)
	beforeTime = regexp.MustCompile(`^(\d+) minutes? (before|after)$`)
)

// readNotes splits a description into what someone wrote and the list below
// it. A line that is not in the list as carbonate writes it makes all of it
// notes, so that nothing anyone typed disappears.
func readNotes(text string) (string, extras) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	rule := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			rule = i
		}
	}

	if rule < 0 {
		return strings.TrimSpace(text), extras{}
	}

	var e extras

	for _, line := range lines[rule+1:] {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}

		match := extraLine.FindStringSubmatch(line)
		if match == nil || !e.read(match[1], strings.TrimSpace(match[2])) {
			return strings.TrimSpace(text), extras{}
		}
	}

	return strings.TrimSpace(strings.Join(lines[:rule], "\n")), e
}

func (e *extras) read(name, value string) bool {
	var err error

	switch name {
	case "Due":
		match := undatedAs.FindStringSubmatch(value)
		if match == nil {
			return false
		}

		e.undated = true
		e.added, err = time.Parse(dayText, match[1])
	case "Done":
		e.done, err = time.Parse(momentText, value)
	case "Link":
		e.link = value
	case "Alert":
		if value == "none" {
			e.silent = true

			return true
		}

		if value == "on time" {
			e.before = append(e.before, 0)

			return true
		}

		if match := beforeTime.FindStringSubmatch(value); match != nil {
			minutes, _ := strconv.Atoi(match[1])
			if match[2] == "after" {
				minutes = -minutes
			}

			e.before = append(e.before, time.Duration(minutes)*time.Minute)

			return true
		}

		var at time.Time
		if at, err = time.Parse(momentText, value); err == nil {
			e.at = append(e.at, at)
		}
	}

	return err == nil
}

func writeNotes(notes string, e extras) string {
	var list []string

	add := func(name, value string) { list = append(list, "- "+name+": "+value) }

	if e.undated {
		add("Due", "none (added "+e.added.Format(dayText)+")")
	}

	if e.silent {
		add("Alert", "none")
	}

	if !slices.Equal(e.before, []time.Duration{0}) {
		for _, before := range e.before {
			minutes := int(before.Minutes())

			switch {
			case minutes == 0:
				add("Alert", "on time")
			case minutes == 1 || minutes == -1:
				add("Alert", "1 minute "+side(minutes))
			default:
				add("Alert", fmt.Sprintf("%d minutes %s", max(minutes, -minutes), side(minutes)))
			}
		}
	}

	for _, at := range e.at {
		add("Alert", at.UTC().Format(momentText))
	}

	if !e.done.IsZero() {
		add("Done", e.done.UTC().Format(momentText))
	}

	if e.link != "" {
		add("Link", e.link)
	}

	if len(list) == 0 {
		return notes
	}

	return strings.TrimSpace(notes + "\n\n---\n" + strings.Join(list, "\n"))
}

func side(minutes int) string {
	if minutes < 0 {
		return "after"
	}

	return "before"
}
