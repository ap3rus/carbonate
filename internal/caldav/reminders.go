package caldav

import (
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"

	"github.com/develonrails/carbonate/internal/calendar"
)

// Reminders serves the calendar with the given name as a list of reminders
// instead. How one is kept in an event is in internal/calendar/reminder.go.
//
// A client takes a calendar for a list when it says it holds to-dos, so that
// is all it is told. An empty name leaves every calendar a calendar.
func (b *Backend) Reminders(name string) {
	b.reminders = strings.TrimSpace(name)
}

func (b *Backend) namesReminders(name string) bool {
	return b.reminders != "" && strings.EqualFold(strings.TrimSpace(name), b.reminders)
}

func (b *Backend) isList(segment string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()

	return b.lists[segment]
}

// object renders the events sharing a UID as what their calendar is served as.
func (b *Backend) object(segment string, events []calendar.Event) (caldav.CalendarObject, error) {
	obj, err := group(segment, events)
	if err == nil && b.isList(segment) {
		obj.Data = calendar.ToReminders(obj.Data)
	}

	return obj, err
}

// reminderICS is object for the sync report, which is written by hand. Without
// data a client asks for the reminder by its path, and is told what is wrong.
func (b *Backend) reminderICS(segment string, events []calendar.Event) string {
	obj, err := b.object(segment, events)
	if err != nil {
		return ""
	}

	var out strings.Builder
	if err := ical.NewEncoder(&out).Encode(obj.Data); err != nil {
		return ""
	}

	return out.String()
}

// withoutRange drops the time range from a query. go-webdav can only tell for
// events whether they fall in one, and would answer that no reminder does.
func withoutRange(filter caldav.CompFilter) caldav.CompFilter {
	filter.Start, filter.End = time.Time{}, time.Time{}
	filter.Comps = slices.Clone(filter.Comps)

	for i := range filter.Comps {
		filter.Comps[i] = withoutRange(filter.Comps[i])
	}

	return filter
}
