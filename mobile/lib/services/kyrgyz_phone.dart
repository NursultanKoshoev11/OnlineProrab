/// Login codes arrive by SMS, so only a Kyrgyz mobile number can be used to
/// sign in or to invite a teammate. The national plan gives landline and
/// mobile numbers the same nine digits after +996, so nothing but the
/// three-digit operator block tells the two apart.
///
/// The authoritative list of mobile blocks lives on the server, in
/// backend/internal/phone. It belongs there because the regulator allocates a
/// new block once or twice a year and it has to work the day it is allocated,
/// while an app release takes days to reach every phone. The app checks only
/// what cannot drift — the country code, the length, and the geographic 3xx
/// range — and lets the server answer for the block itself.
library;

/// The format shown to the person filling in the field.
const kyrgyzPhoneHint = '+996 700 000 000';

/// How many digits a Kyrgyz subscriber number has after the country code.
const _nsnLength = 9;

const _countryCode = '996';

/// Turns what a person typed into the canonical `+996XXXXXXXXX`, the same form
/// the server stores. Spaces, dashes, dots and brackets are dropped, the
/// national `0700 123 456` and the international `00996...` forms both become
/// `+996700123456`, so one person always lands on one account.
String normalizeKyrgyzPhone(String value) {
  final cleaned = value.replaceAll(RegExp(r'[\s\-.() ]'), '').trim();
  var digits = cleaned.startsWith('+') ? cleaned.substring(1) : cleaned;
  if (digits.isEmpty || !RegExp(r'^[0-9]+$').hasMatch(digits)) {
    return cleaned;
  }
  if (digits.startsWith('00') && digits.length > 2) {
    digits = digits.substring(2);
  } else if (digits.length == 10 && digits.startsWith('0')) {
    digits = '$_countryCode${digits.substring(1)}';
  }
  return '+$digits';
}

/// Returns the message to show the person, or null when the number has the
/// shape of a Kyrgyz mobile number. Each message names the one thing that is
/// wrong: "неверный номер" leaves them guessing which part to fix.
String? kyrgyzPhoneError(String value) {
  final number = normalizeKyrgyzPhone(value);
  if (!number.startsWith('+$_countryCode')) {
    return 'Только номера Кыргызстана: $kyrgyzPhoneHint';
  }
  final nsn = number.substring(1 + _countryCode.length);
  if (nsn.length != _nsnLength || !RegExp(r'^[0-9]+$').hasMatch(nsn)) {
    return 'После +996 нужно девять цифр';
  }
  // Every geographic code in the plan starts with 3 (312 Bishkek, 3222 Osh and
  // the district codes), and no mobile block does. The rest of the blocks are
  // the server's call.
  if (nsn.startsWith('3')) {
    return 'Это городской номер, нужен мобильный';
  }
  return null;
}
