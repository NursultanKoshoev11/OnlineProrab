package subscriptions

import "testing"

func TestParseDuration(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{input: "30d", want: 30},
		{input: "90", want: 90},
		{input: "3m", want: 90},
		{input: "6months", want: 180},
		{input: "1y", want: 365},
	}
	for _, test := range tests {
		got, err := ParseDuration(test.input)
		if err != nil {
			t.Errorf("ParseDuration(%q) returned error: %v", test.input, err)
			continue
		}
		if got != test.want {
			t.Errorf("ParseDuration(%q) = %d, want %d", test.input, got, test.want)
		}
	}
}

func TestParseDurationRejectsInvalidValues(t *testing.T) {
	for _, input := range []string{"", "0d", "-1d", "11y", "3weeks", "1.5m"} {
		if _, err := ParseDuration(input); err == nil {
			t.Errorf("ParseDuration(%q) unexpectedly succeeded", input)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	if got := NormalizePhone(" 996 700000001 "); got != "+996700000001" {
		t.Fatalf("NormalizePhone returned %q", got)
	}
	if err := ValidatePhone("+996700000001"); err != nil {
		t.Fatalf("ValidatePhone returned error: %v", err)
	}
	for _, invalid := range []string{"+996700001", "+9967000000001", "+79991234567"} {
		if err := ValidatePhone(invalid); err == nil {
			t.Errorf("ValidatePhone(%q) unexpectedly succeeded", invalid)
		}
	}
}
