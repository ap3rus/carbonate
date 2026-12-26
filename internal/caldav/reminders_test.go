package caldav

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/develonrails/carbonate/internal/calendar"
)

// The calendar set aside for reminders is a list of them, in every way a
// client can ask, and the other calendars are what they were.
func TestCalendarIsServedAsReminders(t *testing.T) {
	fake := newFake()
	fake.events["cal-1"][0].Properties = append(fake.events["cal-1"][0].Properties, "DTSTAMP:20260920T090000Z")
	fake.calendars = append(fake.calendars, calendar.Calendar{ID: "cal-2", Name: "My reminders"})
	fake.events["cal-2"] = []calendar.Event{{
		ID: "event-2", UID: "milk@example.com", Modified: time.Unix(1000, 0),
		Properties: []string{"UID:milk@example.com", "DTSTAMP:20260920T090000Z", "DTSTART;VALUE=DATE:20260920", "SUMMARY:[x] Milk"},
	}}

	b := New(fake, nil)

	if err := b.Reminders("My Reminders", ""); err != nil {
		t.Fatal(err)
	}

	send := func(method, target, body string) (int, string) {
		t.Helper()

		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Depth", "1")
		req.Header.Set("Content-Type", "application/xml")

		if method == http.MethodPut {
			req.Header.Set("Content-Type", "text/calendar")
		}

		rec := httptest.NewRecorder()
		b.Handler().ServeHTTP(rec, req)

		return rec.Code, rec.Body.String()
	}

	_, body := send("PROPFIND", homeSetPath, `<propfind xmlns="DAV:"><prop><supported-calendar-component-set xmlns="urn:ietf:params:xml:ns:caldav"/></prop></propfind>`)
	if strings.Count(body, `name="VEVENT"`) != 1 || strings.Count(body, `name="VTODO"`) != 1 {
		t.Errorf("want one calendar and one list:\n%s", body)
	}

	const ask = ` xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><prop><getetag/><C:calendar-data/></prop>`

	list, work := homeSetPath+token("cal-2")+"/", homeSetPath+token("cal-1")+"/"
	query := `<C:calendar-query` + ask + `<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VTODO"><C:time-range start="20260101T000000Z"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`

	for name, request := range map[string]string{
		"sync":     `<sync-collection` + ask + `<sync-token/></sync-collection>`,
		"query":    query,
		"multiget": `<C:calendar-multiget` + ask + `<href>` + list + `milk@example.com.ics</href></C:calendar-multiget>`,
	} {
		if _, body := send("REPORT", list, request); !strings.Contains(body, "BEGIN:VTODO") || !strings.Contains(body, "STATUS:COMPLETED") || strings.Contains(body, "VEVENT") {
			t.Errorf("%s:\n%s", name, body)
		}
	}

	if _, body := send("REPORT", work, query); strings.Contains(body, "BEGIN:") {
		t.Errorf("a calendar has reminders:\n%s", body)
	}

	if _, body := send(http.MethodGet, work+"meeting@example.com.ics", ""); !strings.Contains(body, "BEGIN:VEVENT") {
		t.Errorf("an event is no longer one:\n%s", body)
	}

	todo := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VTODO\r\nUID:new@example.com\r\nDTSTAMP:20260920T090000Z\r\nSUMMARY:Eggs\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"

	if code, body := send(http.MethodPut, list+"new@example.com.ics", todo); code != http.StatusCreated {
		t.Fatalf("saving a reminder: %d %s", code, body)
	}

	if got := fake.put[len(fake.put)-1]; !strings.Contains(got, "BEGIN:VEVENT") || !strings.Contains(got, "SUMMARY:[ ] Eggs") {
		t.Errorf("stored as\n%s", got)
	}

	if code, _ := send(http.MethodPut, list+"lunch.ics", strings.ReplaceAll(todo, "VTODO", "VEVENT")); code != http.StatusForbidden {
		t.Errorf("an event among the reminders: %d", code)
	}
}
