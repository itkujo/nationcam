package handler

import "testing"

// phoneCases mirrors web-next/src/lib/phone.test.ts case for case: the
// browser and the API apply one rule, and a change to either table must be
// made in both (DAN-644).
var phoneCases = []struct {
	in    string
	valid bool
}{
	{"5551234567", true},
	{"555-123-4567", true},
	{"(555) 123-4567", true},
	{"555.123.4567", true},
	{" 555 123 4567 ", true},
	{"+1 555 123 4567", true},
	{"+44 20 7946 0958", true},
	{"+1 (555) 123-4567", true},
	{"1-555-123-4567", true},
	{"123456789012345", true},
	{"+123456789012345", true},
	{"", false},
	{"   ", false},
	{"555-1234", false},
	{"123456789", false},
	{"1234567890123456", false},
	{"+1234567890123456", false},
	{"1111111111", false},
	{"0000000000", false},
	{"+11111111111", false},
	{"555-CALL-NOW", false},
	{"555 123 4567 ext 5", false},
	{"555 123 4567x5", false},
	{"++15551234567", false},
	{"1+5551234567", false},
	{"+", false},
	{"abcdefghij", false},
	{"555/123/4567", false},
	{"555_123_4567", false},
	{"٥٥٥١٢٣٤٥٦٧", false},
}

func TestPhoneProblem(t *testing.T) {
	for _, c := range phoneCases {
		got := phoneProblem(c.in)
		if (got == "") != c.valid {
			t.Errorf("phoneProblem(%q) = %q, valid want %v", c.in, got, c.valid)
		}
	}
}
