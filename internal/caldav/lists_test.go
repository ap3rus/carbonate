package caldav

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/develonrails/carbonate/internal/calendar"
)

// listed is a client of the lists, and the Proton account behind them.
type listed struct {
	*testing.T
	fake *fakeStore
	b    *Backend
	file string
}

func newListed(t *testing.T) *listed {
	fake := newFake()
	fake.keeps = true
	fake.calendars = append(fake.calendars, calendar.Calendar{ID: "cal-2", Name: "My reminders", Color: "#111111"})

	l := &listed{T: t, fake: fake, file: filepath.Join(t.TempDir(), "lists.json")}
	l.restart()

	return l
}

func (l *listed) restart() {
	l.Helper()

	l.b = New(l.fake, nil)
	if err := l.b.Reminders("My reminders", l.file); err != nil {
		l.Fatal(err)
	}
}

func (l *listed) send(method, target, body string, header ...string) (int, string) {
	l.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml")

	if method == http.MethodPut {
		req.Header.Set("Content-Type", "text/calendar")
	}

	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}

	rec := httptest.NewRecorder()
	l.b.Handler().ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

func (l *listed) want(code int, method, target, body string, header ...string) {
	l.Helper()

	if got, answer := l.send(method, target, body, header...); got != code {
		l.Fatalf("%s %s: %d, want %d: %s", method, target, got, code, answer)
	}
}

const (
	home  = homeSetPath
	shops = homeSetPath + "SHOPS-1/"
)

func (l *listed) make(target, name string) {
	l.Helper()
	l.want(http.StatusCreated, "MKCALENDAR", target, `<C:mkcalendar xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:A="http://apple.com/ns/ical/"><set><prop>`+
		`<displayname>`+name+`</displayname><A:calendar-color>#FF0000</A:calendar-color><C:supported-calendar-component-set><C:comp name="VTODO"/></C:supported-calendar-component-set></prop></set></C:mkcalendar>`)
}

func reminder(uid, title string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VTODO\r\nUID:" + uid + "\r\nDTSTAMP:20260920T090000Z\r\nCREATED:20260920T090000Z\r\nSUMMARY:" + title + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

// titles are the reminders a client finds in a list.
func (l *listed) titles(target string) []string {
	l.Helper()

	_, body := l.send("REPORT", target, `<sync-collection xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><sync-token/><prop><getetag/><C:calendar-data/></prop></sync-collection>`)

	var out []string
	for _, match := range regexp.MustCompile(`SUMMARY:([^\r\n]*)`).FindAllStringSubmatch(body, -1) {
		out = append(out, match[1])
	}

	slices.Sort(out)

	return out
}

// stored are the titles as they are in Proton.
func (l *listed) stored() []string {
	var out []string

	for _, e := range l.fake.events["cal-2"] {
		out = append(out, e.Summary())
	}

	slices.Sort(out)

	return out
}

func (l *listed) check(what string, got []string, want ...string) {
	l.Helper()

	if !slices.Equal(got, want) {
		l.Errorf("%s: %q, want %q", what, got, want)
	}
}

func TestListsShareOneCalendar(t *testing.T) {
	l := newListed(t)
	main := home + token("cal-2") + "/"

	l.make(shops, "Groceries")

	if len(l.fake.calendars) != 2 {
		t.Fatal("a list became a calendar in Proton")
	}

	l.want(http.StatusCreated, http.MethodPut, main+"a.ics", reminder("a", "Call"))
	l.want(http.StatusCreated, http.MethodPut, shops+"b.ics", reminder("b", "Milk"))
	l.want(http.StatusCreated, http.MethodPut, shops+"c.ics", reminder("c", "[draft] Eggs"))

	l.check("in Proton", l.stored(), "[ ] Call", "[ ] [Groceries] Milk", "[ ] [Groceries] [draft] Eggs")
	l.check("main", l.titles(main), "Call")
	l.check("shops", l.titles(shops), "Milk", "[draft] Eggs")
	l.want(http.StatusNotFound, http.MethodGet, main+"b.ics", "")

	// Moved the way that could lose it: saved in the one, then deleted from
	// the other.
	l.want(http.StatusNoContent, http.MethodPut, main+"b.ics", reminder("b", "Milk"))
	l.want(http.StatusNoContent, http.MethodDelete, shops+"b.ics", "")
	l.check("main after a move", l.titles(main), "Call", "Milk")
	l.check("shops after a move", l.titles(shops), "[draft] Eggs")

	// And the other way around, and in one go.
	l.want(http.StatusNoContent, http.MethodDelete, main+"b.ics", "")
	l.want(http.StatusCreated, http.MethodPut, shops+"b.ics", reminder("b", "Milk"))
	l.want(http.StatusCreated, "MOVE", main+"a.ics", "", "Destination", "https://dav.example.com"+shops+"a.ics")
	l.check("shops after two more", l.titles(shops), "Call", "Milk", "[draft] Eggs")
	l.check("main after two more", l.titles(main))
}

func TestRenamedListKeepsItsReminders(t *testing.T) {
	l := newListed(t)
	main := home + token("cal-2") + "/"

	rename := func(target, name string) {
		t.Helper()
		l.want(http.StatusMultiStatus, "PROPPATCH", target, `<propertyupdate xmlns="DAV:"><set><prop><displayname>`+name+`</displayname></prop></set></propertyupdate>`)
	}

	l.make(shops, "Groceries")
	l.want(http.StatusCreated, http.MethodPut, shops+"b.ics", reminder("b", "Milk"))
	rename(shops, "Food [home]")
	rename(main, "Mine (Proton)")

	if got := l.fake.calendars[1].Name; got != "My reminders" {
		t.Errorf("the calendar in Proton is now called %q", got)
	}

	// Renamed in Proton too, and carbonate restarted.
	l.fake.calendars[1].Name = "Something else"
	l.restart()

	_, body := l.send("PROPFIND", home, `<propfind xmlns="DAV:"><prop><displayname/></prop></propfind>`)
	for _, want := range []string{"Mine (Proton)", "Food [home]"} {
		if !strings.Contains(body, want) {
			t.Errorf("no list called %s:\n%s", want, body)
		}
	}

	l.want(http.StatusCreated, http.MethodPut, shops+"c.ics", reminder("c", "Eggs"))
	l.check("in Proton", l.stored(), "[ ] [Food (home)] Eggs", "[ ] [Groceries] Milk")
	l.check("shops", l.titles(shops), "Eggs", "Milk")

	// The old name belongs to it still, so another list has to do without.
	other := home + "OTHER-1/"
	l.make(other, "Groceries")
	l.want(http.StatusCreated, http.MethodPut, other+"d.ics", reminder("d", "Bread"))
	l.check("in Proton", l.stored(), "[ ] [Food (home)] Eggs", "[ ] [Groceries 2] Bread", "[ ] [Groceries] Milk")
	l.check("the other list", l.titles(other), "Bread")
}

func TestDeletedListTakesOnlyItsOwn(t *testing.T) {
	l := newListed(t)
	main := home + token("cal-2") + "/"

	l.make(shops, "Groceries")
	l.want(http.StatusCreated, http.MethodPut, main+"a.ics", reminder("a", "Call"))
	l.want(http.StatusCreated, http.MethodPut, shops+"b.ics", reminder("b", "Milk"))

	l.want(http.StatusForbidden, http.MethodDelete, main, "")
	l.want(http.StatusNoContent, http.MethodDelete, shops, "")
	l.want(http.StatusNotFound, http.MethodDelete, home+token("cal-1")+"/", "")

	l.check("in Proton", l.stored(), "[ ] Call")

	if got := len(l.fake.events["cal-1"]); got != 1 {
		t.Errorf("the other calendar has %d events", got)
	}

	if _, body := l.send("PROPFIND", home, `<propfind xmlns="DAV:"><prop><displayname/></prop></propfind>`); strings.Contains(body, "Groceries") {
		t.Errorf("the list is still there:\n%s", body)
	}

	l.make(shops, "Groceries")
	l.check("a new one", l.titles(shops))
}

// A client that has a reminder which is in another list by now has to hear
// that it is gone from this one.
func TestSyncTellsWhatWentToAnotherList(t *testing.T) {
	l := newListed(t)
	main := home + token("cal-2") + "/"

	l.make(shops, "Groceries")
	l.want(http.StatusCreated, http.MethodPut, main+"a.ics", reminder("a", "Milk"))

	// Someone puts the tag on it in Proton's app.
	l.fake.events["cal-2"][0].Properties = []string{"UID:a", "DTSTAMP:20260920T090000Z", "DTSTART;VALUE=DATE:20260920", "SUMMARY:[Groceries] Milk"}
	l.fake.changes["token-1"] = []string{"id-a"}
	l.fake.token = "token-2"

	since := `<sync-collection xmlns="DAV:"><sync-token>` + syncTokenPrefix + `token-1</sync-token><prop><getetag/></prop></sync-collection>`

	if _, body := l.send("REPORT", main, since); !strings.Contains(body, "a.ics</href><status>HTTP/1.1 404") {
		t.Errorf("main:\n%s", body)
	}

	if _, body := l.send("REPORT", shops, since); !strings.Contains(body, "a.ics</href><propstat>") {
		t.Errorf("shops:\n%s", body)
	}
}
