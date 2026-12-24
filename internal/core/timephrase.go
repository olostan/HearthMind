package core

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// TimeRange is a resolved phrase. Explicit is false when nothing was said.
type TimeRange struct {
	From, To time.Time
	Explicit bool
}

var lastN = regexp.MustCompile(`(?:last|past|за останні|останні|за останній)\s+(\d{1,3})\s+(hour|hours|day|days|годин|години|годину|дн|день|дні)`)
var isoDate = regexp.MustCompile(`\b(\d{4}-\d{2}-\d{2})\b`)

var weekdays = []struct {
	day   time.Weekday
	words []string
}{
	{time.Monday, []string{"monday", "понеділ"}}, {time.Tuesday, []string{"tuesday", "вівтор"}},
	{time.Wednesday, []string{"wednesday", "серед"}}, {time.Thursday, []string{"thursday", "четвер"}},
	{time.Friday, []string{"friday", "п'ятниц", "п’ятниц"}}, {time.Saturday, []string{"saturday", "субот"}},
	{time.Sunday, []string{"sunday", "неділ"}},
}

func words(q string) []string {
	return strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '’' })
}

// hasStem reports whether a word of q starts with one of the stems.
func hasStem(q string, stems ...string) bool {
	padded := " " + strings.Join(words(q), " ")
	for _, s := range stems {
		if strings.Contains(padded, " "+s) {
			return true
		}
	}
	return false
}

// ResolveTime turns an English or Ukrainian phrase into a range in the
// household time zone. Without a phrase it returns the last seven days.
// Calendar arithmetic uses dates, so DST days keep their real length.
func ResolveTime(q string, now time.Time) TimeRange {
	q = strings.ToLower(q)
	day := func(offset int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+offset, 0, 0, 0, 0, now.Location())
	}
	whole := func(offset int) TimeRange { return TimeRange{From: day(offset), To: day(offset + 1), Explicit: true} }
	if m := lastN.FindStringSubmatch(q); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := time.Hour
		if strings.HasPrefix(m[2], "d") || strings.HasPrefix(m[2], "д") {
			unit = 24 * time.Hour
		}
		return TimeRange{From: now.Add(-time.Duration(n) * unit), To: now, Explicit: true}
	}
	if hasStem(q, "last night", "минулої ночі", "вночі", "цієї ночі") {
		return TimeRange{From: day(-1).Add(21 * time.Hour), To: day(0).Add(7 * time.Hour), Explicit: true}
	}
	var r TimeRange
	switch {
	case isoDate.MatchString(q):
		d, err := time.ParseInLocation(time.DateOnly, isoDate.FindString(q), now.Location())
		if err == nil {
			r = TimeRange{From: d, To: d.AddDate(0, 0, 1), Explicit: true}
		}
	case hasStem(q, "day before yesterday", "позавчора"):
		r = whole(-2)
	case hasStem(q, "yesterday", "вчора", "учора", "вчорашн"):
		r = whole(-1)
	case hasStem(q, "today", "сьогодн", "tonight", "this morning", "this evening", "this afternoon"):
		r = whole(0)
	case hasStem(q, "this week", "цього тижня", "на цьому тижні", "за тиждень", "last week", "минулого тижня"):
		r = TimeRange{From: day(-7), To: day(1), Explicit: true}
	default:
		for _, w := range weekdays {
			if hasStem(q, w.words...) {
				back := (int(now.Weekday()) - int(w.day) + 7) % 7
				if back == 0 && hasStem(q, "last", "минул") {
					back = 7
				}
				r = whole(-back)
				break
			}
		}
	}
	part := func(from, to int) {
		base := r.From
		if !r.Explicit {
			base = day(0)
		}
		at := func(h int) time.Time {
			return time.Date(base.Year(), base.Month(), base.Day(), h, 0, 0, 0, base.Location())
		}
		r = TimeRange{From: at(from), To: at(to), Explicit: true}
	}
	switch {
	case hasStem(q, "morning", "вранці", "зранку", "ранком"):
		part(5, 12)
	case hasStem(q, "afternoon", "вдень", "після обіду", "по обіді"):
		part(12, 18)
	case hasStem(q, "evening", "tonight", "ввечері", "увечері", "вечора"):
		part(17, 24)
	}
	if !r.Explicit {
		return TimeRange{From: day(-6), To: day(1)}
	}
	return r
}
