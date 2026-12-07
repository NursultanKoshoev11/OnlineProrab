package phone

import "strings"

// KyrgyzNSNLength is how many digits a Kyrgyz subscriber number has after the
// country code. Mobile and landline numbers are both nine digits long, so the
// length never tells the two apart: only the three-digit block in front does.
const KyrgyzNSNLength = 9

// kyrgyzMobileBlocks are the three-digit blocks the Kyrgyz regulator has
// allocated to the three mobile operators, as published in September 2026.
// Login codes travel by SMS, and only a mobile number can receive one: a
// landline number silently burns provider balance, and so does a satellite or
// freephone block. Landline numbers are nine digits too, so this list is the
// only thing that separates a reachable number from an unreachable one.
//
// Blocks of operators that have closed (Katel, Fonex, Nexi, Sapatcom) are left
// out, because their numbers are disconnected. Geographic blocks (312, 315,
// the 31xx-39xx district codes, 609, 612, 622-624), the satellite 52x blocks
// and the 800 freephone block are left out for the same reason.
//
// The regulator allocates a new block once or twice a year, so this list will
// go stale. SMS_EXTRA_MOBILE_BLOCKS adds a block without a release; the server
// also logs the block of every number it turns away, so a missing one shows up
// in the logs rather than in a complaint.
var kyrgyzMobileBlocks = map[string]struct{}{
	// Beeline — ООО «Скай Мобайл», 21 blocks.
	"220": {}, "221": {}, "222": {}, "223": {}, "224": {},
	"225": {}, "226": {}, "227": {}, "228": {}, "229": {},
	"600": {},
	"770": {}, "771": {}, "772": {}, "773": {}, "774": {},
	"775": {}, "776": {}, "777": {}, "778": {}, "779": {},

	// O! — ООО «НУР Телеком», 20 blocks.
	"500": {}, "501": {}, "502": {}, "503": {}, "504": {},
	"505": {}, "506": {}, "507": {}, "508": {}, "509": {},
	"700": {}, "701": {}, "702": {}, "703": {}, "704": {},
	"705": {}, "706": {}, "707": {}, "708": {}, "709": {},

	// MEGA — ЗАО «Альфа Телеком», 19 blocks.
	"550": {}, "551": {}, "552": {}, "553": {}, "554": {},
	"555": {}, "556": {}, "557": {}, "558": {}, "559": {},
	"755": {}, "880": {}, "888": {},
	"990": {}, "995": {}, "996": {}, "997": {}, "998": {}, "999": {},
}

// KyrgyzNSN returns the nine national digits of a canonical Kyrgyz number, or
// "" when value is not "+996" followed by exactly nine digits. Pass it the
// output of Normalize.
func KyrgyzNSN(value string) string {
	digits, ok := strings.CutPrefix(value, "+"+KyrgyzCountryCode)
	if !ok || len(digits) != KyrgyzNSNLength {
		return ""
	}
	for _, ch := range digits {
		if ch < '0' || ch > '9' {
			return ""
		}
	}
	return digits
}

// KyrgyzBlock returns the three-digit operator block of a canonical Kyrgyz
// number, or "" when the number is not a Kyrgyz one.
func KyrgyzBlock(value string) string {
	nsn := KyrgyzNSN(value)
	if nsn == "" {
		return ""
	}
	return nsn[:3]
}

// IsKyrgyzMobileBlock reports whether a three-digit block is allocated to a
// mobile operator and can therefore receive an SMS.
func IsKyrgyzMobileBlock(block string) bool {
	_, ok := kyrgyzMobileBlocks[block]
	return ok
}

// KyrgyzMobileBlockCount reports how many blocks the built-in list holds. It
// exists so a test can notice an accidental edit to the list.
func KyrgyzMobileBlockCount() int {
	return len(kyrgyzMobileBlocks)
}
