package core

import (
	"testing"
	"time"
)

func TestParseReceipt(t *testing.T) {
	var in []ocrText
	for _, s := range []string{
		"СУПЕРМАРКЕТ", "Чек № 0001 від 14.03.2026 18:22",
		"2 x 42,90", "Молоко 2,5% 85,80 А",
		"Хліб житній 31.00", "0,450 кг x 120,00", "Сир твердий 54,00",
		"Картопля   18,50 грн", "Знижка -5,00", "СУМА 189,30", "ПДВ 31,55", "Готівка 200,00", "Решта 10,70",
		"Cardamom 3.20", "TOTAL 3.20",
	} {
		in = append(in, ocrText{s, 0.95})
	}
	items, date := parseReceipt(in, time.UTC)
	var names []string
	for _, i := range items {
		names = append(names, i.Name+"/"+i.Quantity)
	}
	want := []string{"молоко 2,5%/2", "хліб житній/", "сир твердий/0,450 кг", "картопля/", "cardamom/"}
	if len(names) != len(want) {
		t.Fatalf("%q", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("%q, want %q", names[i], want[i])
		}
	}
	if date == nil || date.Format(time.DateOnly) != "2026-03-14" {
		t.Error("date", date)
	}
	if items, date := parseReceipt([]ocrText{{"unreadable", 0.2}}, time.UTC); len(items) != 0 || date != nil {
		t.Error("nothing must be invented")
	}
}
