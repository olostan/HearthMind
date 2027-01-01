package core

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ReceiptLine is a proposed purchase read from a receipt. It is a suggestion
// for a person to check, never a fact.
type ReceiptLine struct {
	Name     string `json:"name"`
	Quantity string `json:"quantity_text,omitempty"`
	Price    string `json:"price,omitempty"`
	Raw      string `json:"raw"`
	Low      bool   `json:"low_confidence"`
}

var (
	// A line ending in a price, optionally followed by a tax-class letter.
	priceRe = regexp.MustCompile(`^(.*?)[\s.]+(-?\d{1,6}[.,]\d{2})\s*(?:[A-ZА-ЯІЇЄҐ]|грн|uah|eur|usd|gbp|£|€|\$)?\s*$`)
	// "2 x 42,90" or "0,450 кг * 120.00", alone on its line.
	qtyRe  = regexp.MustCompile(`(?i)^\s*(\d+(?:[.,]\d+)?\s*(?:шт|кг|г|л|мл|pcs|kg|g|l|ml)?)\s*[x×*х]\s*\d+[.,]\d{2}(?:\s*=?\s*\d+[.,]\d{2})?\s*$`)
	dateRe = regexp.MustCompile(`\b(\d{2})[./-](\d{2})[./-](20\d{2})\b|\b(20\d{2})-(\d{2})-(\d{2})\b`)
)

// Lines that carry an amount but are not goods.
var notGoods = []string{"сума", "разом", "всього", "підсумок", "пдв", "готівка", "картка", "карта", "решта", "знижка", "заокруглення",
	"total", "subtotal", "vat", "tax", "cash", "card", "change", "discount", "balance", "visa", "mastercard", "payment", "rounding", "до сплати", "оплата"}

func parseReceipt(lines []ocrText, loc *time.Location) (items []ReceiptLine, date *time.Time) {
	items = []ReceiptLine{}
	quantity := ""
	for _, l := range lines {
		text := strings.TrimSpace(l.text)
		if date == nil {
			if m := dateRe.FindStringSubmatch(text); m != nil {
				y, mo, d := m[3], m[2], m[1]
				if m[4] != "" {
					y, mo, d = m[4], m[5], m[6]
				}
				if t, err := time.ParseInLocation("2006-01-02", y+"-"+mo+"-"+d, loc); err == nil {
					date = &t
				}
			}
		}
		if m := qtyRe.FindStringSubmatch(text); m != nil {
			quantity = strings.TrimSpace(m[1])
			continue
		}
		m := priceRe.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		name := strings.TrimSpace(strings.Trim(m[1], " .:*-"))
		lower := strings.ToLower(name)
		skip := letters(name) < 2 || strings.HasPrefix(m[2], "-")
		for _, w := range notGoods {
			if containsWord(lower, w) {
				skip = true
			}
		}
		if !skip && len(items) < 200 && len([]rune(name)) <= 80 {
			price := m[2]
			if _, err := strconv.ParseFloat(strings.Replace(price, ",", ".", 1), 64); err != nil {
				price = ""
			}
			items = append(items, ReceiptLine{Name: lower, Quantity: quantity, Price: price, Raw: text, Low: l.confidence < 0.8})
		}
		quantity = ""
	}
	return items, date
}

type ocrText struct {
	text       string
	confidence float64
}

func letters(s string) (n int) {
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// containsWord matches a whole word or phrase; regexp's \b is ASCII only.
func containsWord(s, word string) bool {
	fields := " " + strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' && r != '’' }), " ") + " "
	return strings.Contains(fields, " "+word+" ")
}
