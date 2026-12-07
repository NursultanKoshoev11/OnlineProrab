package phone

import "testing"

func TestKyrgyzNSNAcceptsOnlyNineNationalDigits(t *testing.T) {
	for input, want := range map[string]string{
		"+996700000000":  "700000000",
		"+996312881234":  "312881234",
		"+99670000000":   "", // eight digits: one short
		"+9967000000000": "", // ten digits: one too many
		"+447700900123":  "", // another country
		"+996":           "",
		"996700000000":   "", // not normalized
		"+99670000000a":  "",
		"":               "",
	} {
		if got := KyrgyzNSN(input); got != want {
			t.Errorf("KyrgyzNSN(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestKyrgyzBlockReadsTheOperatorBlock(t *testing.T) {
	for input, want := range map[string]string{
		"+996702123456": "702",
		"+996312881234": "312",
		"+447700900123": "",
	} {
		if got := KyrgyzBlock(input); got != want {
			t.Errorf("KyrgyzBlock(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMobileBlocksCoverEveryAllocatedOperatorBlock(t *testing.T) {
	// One block per operator range, so a dropped line in the list fails here.
	mobile := []string{
		"220", "225", "229", "600", "770", "775", "779", // Beeline
		"500", "505", "509", "700", "702", "709", // O!
		"550", "555", "559", "755", "880", "888", "990", "995", "996", "999", // MEGA
	}
	for _, block := range mobile {
		if !IsKyrgyzMobileBlock(block) {
			t.Errorf("block %s is allocated to a mobile operator but is not in the list", block)
		}
	}

	// Landline area codes, the satellite range, freephone, and the blocks of
	// operators that have closed. An SMS to any of these is money spent on a
	// message that never arrives.
	notMobile := []string{
		"312", "315", "313", "322", "352", "372", "392", // geographic
		"609", "612", "622", "623", "624", // geographic, non-3 prefixes
		"520", "522", "529", // satellite
		"800",                      // freephone
		"510", "540", "560", "570", // Katel, Fonex, Winline, Sotel: closed
		"991", "992", "993", "994", // not allocated
		"", "7", "70", "7000",
	}
	for _, block := range notMobile {
		if IsKyrgyzMobileBlock(block) {
			t.Errorf("block %q cannot receive an SMS but is treated as mobile", block)
		}
	}
}

func TestMobileBlockCountMatchesThePublishedAllocation(t *testing.T) {
	// 21 Beeline + 20 O! + 19 MEGA, as published in September 2026. A changed
	// count is fine, but it should be a deliberate edit with a source.
	if got := KyrgyzMobileBlockCount(); got != 60 {
		t.Errorf("KyrgyzMobileBlockCount() = %d, want 60", got)
	}
}

func TestNormalizeThenBlockAcceptsWhatPeopleActuallyType(t *testing.T) {
	for _, input := range []string{
		"0700 123 456",
		"+996 700 123 456",
		"996700123456",
		"(0700) 12-34-56",
		"00996700123456",
	} {
		if block := KyrgyzBlock(Normalize(input)); block != "700" {
			t.Errorf("KyrgyzBlock(Normalize(%q)) = %q, want %q", input, block, "700")
		}
	}
}
