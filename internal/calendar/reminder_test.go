package calendar

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-ical"
)

func object(t *testing.T, component string, lines ...string) *ical.Calendar {
	t.Helper()

	all := append([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//t//EN", "BEGIN:" + component, "UID:one", "DTSTAMP:20261226T120000Z"}, lines...)
	all = append(all, "END:"+component, "END:VCALENDAR", "")

	cal, err := ical.NewDecoder(strings.NewReader(strings.Join(all, "\r\n"))).Decode()
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	return cal
}

func rendered(t *testing.T, cal *ical.Calendar) string {
	t.Helper()

	var out strings.Builder
	if err := ical.NewEncoder(&out).Encode(cal); err != nil {
		t.Fatalf("Encode: %v", err)
	}

	return strings.ReplaceAll(strings.ReplaceAll(out.String(), "\r\n ", ""), "\r\n", "\n")
}

// What a client saves is what it is served again, and what is in between can
// be read in Proton's apps.
func TestReminderIsKeptAsAnEvent(t *testing.T) {
	const (
		due     = "DUE;TZID=Europe/Copenhagen:20261230T140000"
		created = "CREATED:20261220T230000Z"
	)

	alarm := func(at string) string {
		return "BEGIN:VALARM\nACTION:DISPLAY\nDESCRIPTION:Reminder\nTRIGGER;VALUE=DATE-TIME:" + at + "\nEND:VALARM"
	}

	for name, test := range map[string]struct {
		todo  []string
		event []string
	}{
		"with a time": {
			[]string{"SUMMARY:Buy milk", "STATUS:NEEDS-ACTION", due, alarm("20261230T130000Z")},
			[]string{"SUMMARY:[ ] Buy milk", "DTSTART;TZID=Europe/Copenhagen:20261230T140000", "DTEND;TZID=Europe/Copenhagen:20261230T141500", "TRANSP:TRANSPARENT"},
		},
		"with a day": {
			[]string{"SUMMARY:Buy milk", "STATUS:NEEDS-ACTION", "DUE;VALUE=DATE:20261231"},
			[]string{"SUMMARY:[ ] Buy milk", "DTSTART;VALUE=DATE:20261231", "DTEND;VALUE=DATE:20270101"},
		},
		"without a date": {
			[]string{"SUMMARY:Buy milk", "STATUS:NEEDS-ACTION", created},
			[]string{"DTSTART;VALUE=DATE:20261220", `DESCRIPTION:---\n- Due: none (added 2026-12-20)`},
		},
		"everything": {
			[]string{
				`SUMMARY:Milk\, eggs`, `DESCRIPTION:Oat\, not cow\n\nTwo`, "STATUS:COMPLETED", "PERCENT-COMPLETE:100", "COMPLETED:20261229T101200Z",
				"PRIORITY:5", "URL:https://example.com/a?b=c", due, "X-APPLE-SORT-ORDER:123", alarm("20261230T124500Z"), alarm("20261230T130000Z"),
			},
			[]string{
				`SUMMARY:[x] [!!] Milk\, eggs`, "X-APPLE-SORT-ORDER:123",
				`DESCRIPTION:Oat\, not cow\n\nTwo\n\n---\n- Alert: on time\n- Alert: 15 minutes before\n- Done: 2026-12-29 10:12 UTC\n- Link: https://example.com/a?b=c`,
			},
		},
		"without an alert": {
			[]string{"SUMMARY:Buy milk", "STATUS:NEEDS-ACTION", due},
			[]string{`DESCRIPTION:---\n- Alert: none`},
		},
		"a day with an alert": {
			[]string{"SUMMARY:Buy milk", "STATUS:NEEDS-ACTION", "DUE;VALUE=DATE:20261231", alarm("20261231T080000Z")},
			[]string{`DESCRIPTION:---\n- Alert: 2026-12-31 08:00 UTC`},
		},
		"every week": {
			[]string{"SUMMARY:Bins", "STATUS:NEEDS-ACTION", "DTSTART;TZID=Europe/Copenhagen:20261230T140000", due, "RRULE:FREQ=WEEKLY", alarm("20261230T130000Z")},
			[]string{"RRULE:FREQ=WEEKLY", "DTSTART;TZID=Europe/Copenhagen:20261230T140000"},
		},
		"a title with brackets": {
			[]string{"SUMMARY:[x] is a letter", "STATUS:NEEDS-ACTION", "DUE;VALUE=DATE:20261231"},
			[]string{"SUMMARY:[ ] [x] is a letter"},
		},
	} {
		sent := object(t, "VTODO", strings.Split(strings.Join(test.todo, "\n"), "\n")...)

		stored, err := FromReminders(sent, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		event := rendered(t, stored)
		for _, want := range test.event {
			if !strings.Contains(event, want+"\n") {
				t.Errorf("%s: the event lacks %s:\n%s", name, want, event)
			}
		}

		if strings.Contains(event, "VALARM") {
			t.Errorf("%s: Proton would alert as well:\n%s", name, event)
		}

		lines := func(cal *ical.Calendar) []string {
			out := strings.Split(rendered(t, cal), "\n")
			slices.Sort(out)

			return out
		}

		if got, want := lines(ToReminders(stored, nil)), lines(sent); !slices.Equal(got, want) {
			t.Errorf("%s: served\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// Someone can write a reminder, tick it off and give it a day in Proton's own
// apps, which know nothing of any of this.
func TestReminderWrittenInProton(t *testing.T) {
	for name, test := range map[string]struct {
		event []string
		want  []string
		not   []string
	}{
		"an ordinary event": {
			[]string{"SUMMARY:Call the bank", "DTSTART:20261230T130000Z", "DTEND:20261230T133000Z"},
			[]string{"SUMMARY:Call the bank", "STATUS:NEEDS-ACTION", "DUE:20261230T130000Z", "TRIGGER;VALUE=DATE-TIME:20261230T130000Z"},
			[]string{"DTEND", "PRIORITY"},
		},
		"ticked off": {
			[]string{"SUMMARY:[X] [!!!]Call the bank", "DTSTART;VALUE=DATE:20261230", "LAST-MODIFIED:20261229T090000Z"},
			[]string{"SUMMARY:Call the bank", "STATUS:COMPLETED", "COMPLETED:20261229T090000Z", "PRIORITY:1"},
			nil,
		},
		"ticked off and opened again": {
			[]string{"SUMMARY:[] Call the bank", "DTSTART;VALUE=DATE:20261230", `DESCRIPTION:---\n- Done: 2026-12-29 10:12 UTC`},
			[]string{"STATUS:NEEDS-ACTION"},
			[]string{"COMPLETED", "DESCRIPTION"},
		},
		"given a day": {
			[]string{"SUMMARY:[ ] Call the bank", "DTSTART;VALUE=DATE:20261230", `DESCRIPTION:Ask for Ann\n\n---\n- Due: none (added 2026-12-20)`},
			[]string{"DUE;VALUE=DATE:20261230", "DESCRIPTION:Ask for Ann"},
			nil,
		},
		"a list of their own": {
			[]string{"SUMMARY:Shop", "DTSTART;VALUE=DATE:20261230", `DESCRIPTION:Food\n---\n- Link: none\n- Milk`},
			[]string{`DESCRIPTION:Food\n---\n- Link: none\n- Milk`},
			[]string{"URL"},
		},
	} {
		got := rendered(t, ToReminders(object(t, "VEVENT", test.event...), nil))

		for _, want := range test.want {
			if !strings.Contains(got, want+"\n") {
				t.Errorf("%s: lacks %s:\n%s", name, want, got)
			}
		}

		for _, not := range test.not {
			if strings.Contains(got, "\n"+not) {
				t.Errorf("%s: has %s:\n%s", name, not, got)
			}
		}
	}
}

func TestOnlyRemindersAreTaken(t *testing.T) {
	if _, err := FromReminders(object(t, "VEVENT", "SUMMARY:Lunch", "DTSTART:20261230T130000Z"), ""); !errors.Is(err, ErrNoReminder) {
		t.Errorf("an event among the reminders: %v", err)
	}

	// Whoever is on a shared list must not be mailed about it.
	shared, err := FromReminders(object(t, "VTODO", "SUMMARY:Milk", "ORGANIZER:mailto:me@example.com", "ATTENDEE:mailto:guest@example.com"), "")
	if err != nil {
		t.Fatal(err)
	}

	if got := rendered(t, shared); strings.Contains(got, "guest@example.com") {
		t.Errorf("the event has guests:\n%s", got)
	}
}

// Only the name of a list is one. Everything else in brackets is what someone
// called the reminder.
func TestListIsTakenFromTheTitle(t *testing.T) {
	known := func(tag string) bool { return strings.EqualFold(tag, "Groceries") }

	for title, want := range map[string]titled{
		"[ ] [!!] [Groceries] Milk": {priority: 5, list: "Groceries", title: "Milk"},
		"[groceries][x] Milk":       {done: true, list: "groceries", title: "Milk"},
		"[ ] [draft] Letter":        {title: "[draft] Letter"},
		"[ ] [Groceries] [draft] M": {list: "Groceries", title: "[draft] M"},
		"[ ] [Groceries] [x] [!] M": {list: "Groceries", priority: 0, title: "[x] [!] M"},
		"Milk [Groceries]":          {title: "Milk [Groceries]"},
	} {
		if got := readTitle(title, known); got != want {
			t.Errorf("%s: %+v, want %+v", title, got, want)
		}
	}

	if got := writeTitle(titled{done: true, priority: 9, list: "Groceries", title: "Milk"}); got != "[x] [!] [Groceries] Milk" {
		t.Errorf("written as %s", got)
	}

	series := []Event{
		{RecurrenceID: 5, Properties: []string{"SUMMARY:[ ] Changed"}},
		{Properties: []string{"SUMMARY:[ ] [Groceries] Milk"}},
	}
	if got := ReminderList(series, known); got != "Groceries" {
		t.Errorf("the series is in %q", got)
	}
}
