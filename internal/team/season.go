package team

import (
	"fmt"
	"sort"
	"time"
)

// The Kenyan marketing calendar the "Made for you today" ideas read (plan item 55, owner
// 2026-12-04: "it's a holiday season and most kids are just at home, so kids courses ... should
// get a suggestion"). Dates are the public holidays and the usual school calendar; school terms
// move a little each year, so those are written as "about". The writer may name an event only
// from these notes, so no idea invents an occasion.

// seasonEvent is one day in the year.
type seasonEvent struct {
	day  time.Time
	name string
	note string
}

// schoolHoliday is a period when Kenyan pupils are usually at home.
type schoolHoliday struct {
	from, to [2]int // month, day (to may be in the next year)
	note     string
}

// A note states what is true for every business. What parents look for in the holiday belongs only
// to a business that sells learning (learningSeason): written for all, it turned the multivitamin
// Forever Kids into a "Forever Kids Course" on 2026-12-27.
var schoolHolidays = []schoolHoliday{
	{from: [2]int{4, 4}, to: [2]int{4, 27}, note: "Kenyan schools are usually on the April holiday (about the first three weeks of April): children and teens are at home."},
	{from: [2]int{8, 1}, to: [2]int{8, 25}, note: "Kenyan schools are usually on the August holiday (about the first three weeks of August): children and teens are at home."},
	{from: [2]int{11, 1}, to: [2]int{1, 5}, note: "Kenyan schools are on the long end-of-year holiday (from about November to early January): children and teens are at home for weeks."},
}

// kenyaWeather is the usual weather of each month. Without it the writer took December for winter
// ("dry winter air", 2026-12-28); Kenya lies on the equator and has rains and dry months instead.
var kenyaWeather = map[time.Month]string{
	time.January: "hot and dry", time.February: "hot and dry",
	time.March: "the long rains start", time.April: "the long rains", time.May: "the long rains end",
	time.June: "the cool, dry months start", time.July: "the coolest month, with cold mornings in Nairobi and the highlands", time.August: "cool and dry",
	time.September: "warm and dry", time.October: "the short rains start", time.November: "the short rains",
	time.December: "the short rains end and it turns warm and sunny",
}

const learningSeason = "In the school holiday parents look for holiday classes, courses and camps that keep children busy and learning, which this business sells."

// SeasonNotes are the season facts for d (in the business's time zone): the date, the periods it
// falls in and the events of the next three weeks, nearest first. sellsLearning adds what parents
// look for in a school holiday, for a business whose own offerings are classes or courses.
func SeasonNotes(d time.Time, sellsLearning bool) []string {
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	notes := []string{"Today is " + day.Format("Monday 2 January 2006") + ".",
		"Usual weather in Kenya this month: " + kenyaWeather[day.Month()] + ". Kenya has no winter, spring, summer, autumn or snow; never write those words."}
	for _, h := range schoolHolidays {
		if inPeriod(day, h.from, h.to) {
			notes = append(notes, h.note)
			if sellsLearning {
				notes = append(notes, learningSeason)
			}
		}
	}
	switch day.Month() {
	case time.December:
		notes = append(notes, "December is the festive season in Kenya: Christmas shopping, end-of-year parties, family visits and travel upcountry, and a peak month for weddings and ruracios.")
	case time.January:
		notes = append(notes, "January is back-to-school month and a tight month for many families after December spending; New Year plans (health, learning, business) are on people's minds.")
	}
	if dd := day.Day(); dd >= 25 || dd <= 3 {
		notes = append(notes, "It is around month end, when most salaried people are paid and spend more.")
	}
	var soon []seasonEvent
	for _, y := range []int{day.Year(), day.Year() + 1} {
		for _, e := range yearEvents(y) {
			if diff := int(e.day.Sub(day).Hours() / 24); diff >= 0 && diff <= 21 {
				soon = append(soon, e)
			}
		}
	}
	sort.SliceStable(soon, func(i, j int) bool { return soon[i].day.Before(soon[j].day) })
	for _, e := range soon {
		days := int(e.day.Sub(day).Hours() / 24)
		when := "today"
		switch {
		case days == 1:
			when = "tomorrow"
		case days > 1:
			when = fmt.Sprintf("in %d days (%s)", days, e.day.Format("Mon 2 Jan"))
		}
		line := e.name + " is " + when + "."
		if e.note != "" {
			line += " " + e.note
		}
		notes = append(notes, line)
	}
	return notes
}

// inPeriod reports whether day falls between from and to (month, day), across a year end.
func inPeriod(day time.Time, from, to [2]int) bool {
	md := int(day.Month())*100 + day.Day()
	f, t := from[0]*100+from[1], to[0]*100+to[1]
	if f <= t {
		return md >= f && md <= t
	}
	return md >= f || md <= t
}

// yearEvents are the year's Kenyan public holidays and buying occasions.
func yearEvents(y int) []seasonEvent {
	at := func(m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	easter := easterSunday(y)
	return []seasonEvent{
		{at(time.January, 1), "New Year's Day", "a public holiday"},
		{at(time.February, 14), "Valentine's Day", "people buy gifts and plan treats for partners and loved ones"},
		{easter.AddDate(0, 0, -2), "Good Friday", "a public holiday; the Easter long weekend starts"},
		{easter.AddDate(0, 0, 1), "Easter Monday", "a public holiday"},
		{at(time.May, 1), "Labour Day", "a public holiday"},
		{nthWeekday(y, time.May, time.Sunday, 2), "Mother's Day", "people buy gifts for mothers"},
		{at(time.June, 1), "Madaraka Day", "a public holiday"},
		{nthWeekday(y, time.June, time.Sunday, 3), "Father's Day", "people buy gifts for fathers"},
		{at(time.October, 10), "Mazingira Day", "a public holiday"},
		{at(time.October, 20), "Mashujaa Day", "a public holiday"},
		{lastWeekday(y, time.November, time.Friday), "Black Friday", "many shoppers look for deals; only mention a deal the business really runs"},
		{at(time.December, 12), "Jamhuri Day", "a public holiday"},
		{at(time.December, 25), "Christmas Day", "a public holiday; gifts, family meals and visits"},
		{at(time.December, 26), "Boxing Day", "a public holiday"},
		{at(time.December, 31), "New Year's Eve", "parties and plans for the new year"},
	}
}

// easterSunday is Easter Sunday of year y (Gregorian, anonymous algorithm).
func easterSunday(y int) time.Time {
	a := y % 19
	b, c := y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(y, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// nthWeekday is the n-th wd of month m in year y.
func nthWeekday(y int, m time.Month, wd time.Weekday, n int) time.Time {
	t := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	for t.Weekday() != wd {
		t = t.AddDate(0, 0, 1)
	}
	return t.AddDate(0, 0, 7*(n-1))
}

// lastWeekday is the last wd of month m in year y.
func lastWeekday(y int, m time.Month, wd time.Weekday) time.Time {
	t := time.Date(y, m+1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	for t.Weekday() != wd {
		t = t.AddDate(0, 0, -1)
	}
	return t
}
