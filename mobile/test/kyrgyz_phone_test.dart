import 'package:flutter_test/flutter_test.dart';
import 'package:online_prorab/services/kyrgyz_phone.dart';

void main() {
  group('normalizeKyrgyzPhone', () {
    test('every way of writing one number lands on the same account', () {
      for (final input in <String>[
        '+996700123456',
        '996700123456',
        '+996 700 123 456',
        '+996-700-123-456',
        '(0700) 12-34-56',
        '0700 123 456',
        '00996700123456',
        '  +996 700 123 456  ',
      ]) {
        expect(
          normalizeKyrgyzPhone(input),
          '+996700123456',
          reason: 'input: $input',
        );
      }
    });

    test(
      'leaves text that is not a number alone, so validation can reject it',
      () {
        expect(normalizeKyrgyzPhone(''), '');
        expect(normalizeKyrgyzPhone('не номер'), 'неномер');
        expect(normalizeKyrgyzPhone('+996 70a 123 456'), '+99670a123456');
      },
    );
  });

  group('kyrgyzPhoneError', () {
    test('accepts a mobile number from each operator', () {
      for (final input in <String>[
        '+996700123456', // O!
        '+996502123456', // O!
        '+996555123456', // MEGA
        '+996999123456', // MEGA
        '+996225123456', // Beeline
        '+996779123456', // Beeline
        '+996600123456', // Beeline
        '0700 123 456', // typed the national way
      ]) {
        expect(kyrgyzPhoneError(input), isNull, reason: 'input: $input');
      }
    });

    test('turns a foreign number away', () {
      expect(kyrgyzPhoneError('+447700900123'), contains('Кыргызстана'));
      expect(kyrgyzPhoneError('+12025550123'), contains('Кыргызстана'));
      expect(kyrgyzPhoneError('+77012345678'), contains('Кыргызстана'));
    });

    test('says so when the number is the wrong length', () {
      expect(kyrgyzPhoneError('+99670012345'), contains('девять цифр'));
      expect(kyrgyzPhoneError('+9967001234567'), contains('девять цифр'));
      expect(kyrgyzPhoneError('+996'), contains('девять цифр'));
    });

    test('names a city number for what it is', () {
      expect(kyrgyzPhoneError('+996312881234'), contains('городской'));
      expect(kyrgyzPhoneError('+996322212345'), contains('городской'));
    });
  });
}
